package panel

import (
	"net/http"
	"time"

	"github.com/nigelteosw/eggy/internal/auth/session"
)

// Safe mode is what Eggy serves when it could not start: a config.yaml that
// does not parse, a setting that fails validation, an adapter that refuses to
// wire. The daemon used to exit on any of those, which on a container
// deployment is unrecoverable -- config.yaml lives on a mounted volume that
// only the daemon can reach, and a crash-looping container has no shell to
// reach it with. So the process stays up with one job: let the owner read the
// error and repair the file that caused it.
//
// The page itself is the same web UI as always, from website/: safe mode
// serves the built bundle and answers GET /api/mode with "safe", which is how
// the app knows to render its repair screen instead of chat. The bundle is
// compiled into the binary, so it is present in exactly the situations safe
// mode is for -- a second hand-written page in Go would be a second design to
// maintain for no gain in availability.
//
// What safe mode will not do is start the agent, touch memory, or serve chat.
// The only state it can change is config.yaml, and only through a body that
// LoadConfig has already accepted.

// SafeMode is everything the safe-mode surface needs. Web carries the same
// login authorities the running panel uses -- the credential store, the
// session rows, and the accounts the broken document still declares -- or
// none of them, when even those could not be established.
type SafeMode struct {
	ConfigPath string
	// Failure is why startup failed. It is shown to the authenticated owner
	// verbatim -- it is the whole reason this surface exists.
	Failure error
	Getenv  func(string) string
	// Repaired is called after config.yaml has been replaced with a config
	// that loads. It is how safe mode hands control back: the supervisor
	// retries startup rather than waiting for someone to redeploy.
	Repaired func()
	Web      WebUIConfig
}

// NewSafeModeHandler serves the repair page and the routes behind it. Mount it
// as Routes.Web with Routes.Ready returning the same failure, so /healthz
// stays 200 -- the process is alive, and a platform that reroutes away from an
// unhealthy container would take the repair page down with it -- while
// /readyz reports the deployment as not serving.
func NewSafeModeHandler(mode SafeMode) http.Handler {
	now := mode.Web.Now
	if now == nil {
		now = time.Now
	}
	getenv := mode.Getenv
	if getenv == nil {
		getenv = func(string) string { return "" }
	}
	// The login throttle keys on client IP through the same helper the normal
	// UI uses. TrustedProxyHops comes from a config that by definition did not
	// load, so it is zero here: X-Forwarded-For is ignored and every request
	// behind a proxy shares one bucket. That is the fail-safe direction -- the
	// throttle only delays attempts by seconds, so a shared bucket slows an
	// attacker without locking the owner out of the repair page.
	throttle := session.NewLoginThrottle(now)
	mux := http.NewServeMux()
	mux.Handle("GET /", webUIHandler())
	// Safe mode reports the default theme rather than the configured one: the
	// config that would name it is the config that failed to load.
	mux.HandleFunc("GET /api/mode", writeMode(modeSafe, nil, loginKind(mode.Web)))
	// Recovery uses exactly the normal login: the same credential records
	// and sessions in the existing database, against the accounts the
	// broken config still declares. There is no fallback password. When
	// even that could not be established, nothing here can be signed into
	// and config.yaml has to be repaired on the host -- the routes below say
	// so rather than pretending a login exists.
	var guard func(http.HandlerFunc) http.Handler
	if loginAvailable(mode.Web) {
		guard = func(next http.HandlerFunc) http.Handler { return requireAccountSession(mode.Web, now, next) }
		// Repair is the owner's: roles live in the config that failed to
		// load, but the account bound to the environment credentials always
		// exists.
		signedIn := guard
		guard = func(next http.HandlerFunc) http.Handler {
			return signedIn(func(w http.ResponseWriter, r *http.Request) {
				current, ok := sessionFromContext(r.Context())
				if !ok || ownerID(mode.Web) == "" || current.account.ID != ownerID(mode.Web) {
					writeWebError(w, http.StatusForbidden, "Only the owner can repair Eggy in safe mode.")
					return
				}
				next(w, r)
			})
		}
		mux.HandleFunc("POST /api/login", handlePasswordLogin("", mode.Web, throttle, newVerifyLimiter(), dummyPasswordHash(), now))
		mux.Handle("POST /api/logout", signedIn(handleAccountLogout(mode.Web)))
		mux.Handle("GET /api/session", signedIn(handleAccountSession(mode.Web.Accounts, nil, nil)))
	} else {
		unrecoverable := func(w http.ResponseWriter, _ *http.Request) {
			writeWebError(w, http.StatusUnauthorized, "Eggy is in safe mode and cannot identify anyone: repair config.yaml on the host")
		}
		guard = func(http.HandlerFunc) http.Handler { return http.HandlerFunc(unrecoverable) }
		mux.HandleFunc("POST /api/login", unrecoverable)
		mux.HandleFunc("POST /api/logout", unrecoverable)
		mux.HandleFunc("GET /api/session", unrecoverable)
	}
	mux.Handle("GET /api/safemode", guard(func(w http.ResponseWriter, _ *http.Request) {
		writeWebResult(w, webResult{
			State: webError, Title: "Eggy did not start.", Detail: failureText(mode.Failure),
			Fields: []webField{{Label: "config", Value: mode.ConfigPath}},
			Next:   []string{"Fix the config below and save. Eggy retries startup as soon as it loads."},
		})
	}))
	// The same two handlers the running panel's Advanced page uses. Safe mode
	// differs only in passing Repaired: a save here hands control back to the
	// supervisor, because there is a startup to retry.
	repaired := mode.Repaired
	if repaired == nil {
		repaired = func() {}
	}
	mux.Handle("GET /api/config/raw", guard(rawConfigGetRoute(mode.ConfigPath)))
	mux.Handle("POST /api/config/raw", guard(rawConfigSetRoute(mode.ConfigPath, getenv, repaired)))
	// Every other API route belongs to the Eggy that is not running. Reporting
	// them unavailable is more honest than the 404 the asset server would
	// give, which reads as "this deployment does not have that feature".
	unavailableInSafeMode := func(w http.ResponseWriter, _ *http.Request) {
		writeWebError(w, http.StatusServiceUnavailable, "Eggy is in safe mode: config.yaml did not load")
	}
	mux.HandleFunc("GET /api/", unavailableInSafeMode)
	mux.HandleFunc("/", unavailableInSafeMode)
	return mux
}

func failureText(failure error) string {
	if failure == nil {
		return "unknown startup failure"
	}
	return failure.Error()
}

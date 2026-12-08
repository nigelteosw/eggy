package panel

import (
	"encoding/json"
	"net/http"
	"strings"
)

// access is who may use a route. Every route the panel serves declares one
// when it is mounted, so a new route cannot be added without saying so.
type access int

const (
	// public routes need no session: the page, the mode probe, signing in,
	// and provider callbacks authenticated by what they carry.
	public access = iota
	// personal routes need a signed-in account and act only on what that
	// account owns.
	personal
	// admin routes change how Eggy is set up, and need the admin role.
	admin
)

func (a access) String() string {
	switch a {
	case public:
		return "public"
	case personal:
		return "personal"
	case admin:
		return "admin"
	}
	return "unknown"
}

// mount registers one route at its declared level. It is the only way a
// route reaches the mux, and it records the level for the declaration test.
func (r webRoutes) mount(pattern string, level access, h http.HandlerFunc) {
	if _, dup := r.levels[pattern]; dup {
		panic("panel: route mounted twice: " + pattern)
	}
	r.levels[pattern] = level
	switch level {
	case public:
		r.mux.Handle(pattern, h)
	case personal:
		r.mux.Handle(pattern, r.guard(h))
	case admin:
		r.mux.Handle(pattern, r.adminGuard(h))
	default:
		panic("panel: route without an access level: " + pattern)
	}
}

// mounter is mount as a value, for the route groups that live in their own
// files.
type mounter func(pattern string, level access, h http.HandlerFunc)

// adminGuard requires a signed-in account holding the admin role. The role is
// read from the live account directory on every request, through the session
// guard, so a demotion counts at once.
func (r webRoutes) adminGuard(next http.HandlerFunc) http.Handler {
	return r.guard(func(w http.ResponseWriter, req *http.Request) {
		current, ok := sessionFromContext(req.Context())
		if !ok || !current.account.Admin {
			writeAdminOnly(w, r.web.Accounts)
			return
		}
		next(w, req)
	})
}

// writeAdminOnly is the one refusal for an admin route, naming who to ask.
func writeAdminOnly(w http.ResponseWriter, accounts AccountDirectory) {
	message := adminOnlyMessage(adminNames(accounts))
	body, _ := json.Marshal(map[string]string{"state": string(webError), "title": message, "error": message})
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(http.StatusForbidden)
	_, _ = w.Write(body)
}

// adminNames is the display names of the admins as the directory has them
// now, in its order.
func adminNames(accounts AccountDirectory) []string {
	if accounts == nil {
		return nil
	}
	var names []string
	for _, account := range accounts.Accounts() {
		if account.Admin {
			names = append(names, accountDisplayName(account))
		}
	}
	return names
}

func adminOnlyMessage(names []string) string {
	switch len(names) {
	case 0:
		return "That needs an Eggy admin."
	case 1:
		return "That needs an Eggy admin: " + names[0] + "."
	}
	return "That needs an Eggy admin: " + strings.Join(names[:len(names)-1], ", ") + " or " + names[len(names)-1] + "."
}

// personTarget is the account a per-person /api/accounts/{id}/… route acts
// on: the caller's own, or, for an admin, anyone's but the owner's. It writes
// the refusal itself when there is none.
func personTarget(w http.ResponseWriter, r *http.Request, accounts AccountDirectory, what string) (string, bool) {
	current, ok := sessionFromContext(r.Context())
	id := r.PathValue("id")
	if ok && current.account.ID == id {
		return id, true
	}
	if ok && current.account.Admin && accounts != nil {
		if _, exists := accounts.Account(id); exists && id != accounts.PasswordAccountID() {
			return id, true
		}
	}
	writeWebError(w, http.StatusForbidden, what)
	return "", false
}

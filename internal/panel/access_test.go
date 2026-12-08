package panel

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/nigelteosw/eggy/internal/commands"
)

// recordingMux is a ServeMux that remembers every pattern handed to it, so a
// route registered around mount is still seen.
type recordingMux struct {
	*http.ServeMux
	patterns []string
}

func (m *recordingMux) Handle(pattern string, handler http.Handler) {
	m.patterns = append(m.patterns, pattern)
	m.ServeMux.Handle(pattern, handler)
}

// everyFeature is a web config with every optional route group switched on,
// so the access tests see every route the panel can serve.
func everyFeature(cfg WebUIConfig) WebUIConfig {
	type finance struct{ FinanceService }
	type marketplace struct{ MarketplaceService }
	type agentRunner struct{ AgentRunnerService }
	type terminal struct{ TerminalService }
	type skills struct{ SkillsAdmin }
	type weather struct{ WeatherService }
	type traces struct{ TraceDirectory }
	type images struct{ ImageReader }
	type links struct{ IdentityLinkStore }
	type mcpLogin struct{ MCPLoginStarter }
	type googleLogin struct{ GoogleLoginStarter }
	type previewer struct{ MCPPreviewer }
	cfg.Finance = finance{}
	cfg.Marketplace = marketplace{}
	cfg.AgentRunner = agentRunner{}
	cfg.Terminal = terminal{}
	cfg.Skills = skills{}
	cfg.Weather = weather{}
	cfg.Traces = traces{}
	cfg.Images = images{}
	cfg.IdentityLinks = links{}
	cfg.TelegramBotUsername = "eggy_bot"
	cfg.DiscordLinking = true
	cfg.MCP = mcpLogin{}
	cfg.GoogleLogin = googleLogin{}
	cfg.MCPPreview = previewer{}
	cfg.SlashCommands = func(context.Context) []commands.Suggestion { return nil }
	return cfg
}

func TestEveryRouteDeclaresAnAccessLevel(t *testing.T) {
	cfg, _, _ := accountWebConfig(t, time.Now())
	mux := &recordingMux{ServeMux: http.NewServeMux()}
	routes := mountWebRoutes("", everyFeature(cfg), mux)
	if len(mux.patterns) == 0 {
		t.Fatal("no routes recorded")
	}
	for _, pattern := range mux.patterns {
		if _, ok := routes.levels[pattern]; !ok {
			t.Errorf("%s is mounted without an access level", pattern)
		}
	}
	if len(routes.levels) != len(mux.patterns) {
		t.Errorf("levels=%d patterns=%d", len(routes.levels), len(mux.patterns))
	}
	// Spot checks on the boundary itself.
	want := map[string]access{
		"GET /":                               public,
		"POST /api/login":                     public,
		"GET /api/session":                    personal,
		"GET /api/me/sessions":                personal,
		"GET /api/skills":                     personal,
		"POST /api/marketplace/installs":      personal,
		"POST /api/restart":                   admin,
		"POST /api/context/soul":              admin,
		"GET /api/context/soul":               personal,
		"GET /api/config/raw":                 admin,
		"POST /api/config/mcp":                admin,
		"GET /auth/mcp/{server}":              admin,
		"GET " + googleLoginPath:              admin,
		"GET /api/terminal/spaces":            admin,
		"GET /api/agent-runner/runs":          admin,
		"PUT /api/config/marketplace/sources": admin,
		"DELETE /api/accounts/{id}/telegram":  personal,
	}
	for pattern, level := range want {
		if got, ok := routes.levels[pattern]; !ok || got != level {
			t.Errorf("%s = %v (mounted %v), want %v", pattern, got, ok, level)
		}
	}
}

var pathParam = regexp.MustCompile(`\{[^}]*\}`)

func TestAUserIsRefusedEveryAdminRoute(t *testing.T) {
	now := time.Date(2026, 12, 8, 10, 0, 0, 0, time.UTC)
	cfg, database, accounts := accountWebConfig(t, now)
	record := accounts.list["nigel"]
	record.Name = "Nigel"
	accounts.list["nigel"] = record
	cfg = everyFeature(cfg)
	routes := mountWebRoutes("", cfg, http.NewServeMux())
	handler := NewWebHandler("", cfg)
	cookie, csrf := signIn(t, handler, database, "partner", now)

	checked := 0
	for pattern, level := range routes.levels {
		if level != admin {
			continue
		}
		method, path, _ := strings.Cut(pattern, " ")
		path = pathParam.ReplaceAllString(path, "x")
		request := httptest.NewRequest(method, "https://eggy.example"+path, strings.NewReader("{}"))
		request.Header.Set("Content-Type", "application/json")
		request.AddCookie(cookie)
		request.Header.Set(csrfHeader, csrf)
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, request)
		if response.Code != http.StatusForbidden {
			t.Errorf("%s: status=%d body=%s", pattern, response.Code, response.Body.String())
			continue
		}
		var body struct {
			Error string `json:"error"`
		}
		_ = json.Unmarshal(response.Body.Bytes(), &body)
		if body.Error != "That needs an Eggy admin: Nigel." {
			t.Errorf("%s: error=%q", pattern, body.Error)
		}
		checked++
	}
	if checked < 40 {
		t.Fatalf("only %d admin routes checked", checked)
	}

	// The admin gets through the same guard.
	adminCookie, adminCSRF := signIn(t, handler, database, "nigel", now)
	request := httptest.NewRequest(http.MethodGet, "https://eggy.example/api/config/raw", nil)
	request.AddCookie(adminCookie)
	request.Header.Set(csrfHeader, adminCSRF)
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code == http.StatusForbidden || response.Code == http.StatusUnauthorized {
		t.Fatalf("admin refused: %d %s", response.Code, response.Body.String())
	}
}

func TestAdminOnlyMessageNamesEveryAdmin(t *testing.T) {
	for names, want := range map[string]string{
		"":             "That needs an Eggy admin.",
		"Nigel":        "That needs an Eggy admin: Nigel.",
		"Nigel,Lauren": "That needs an Eggy admin: Nigel or Lauren.",
		"A,B,C":        "That needs an Eggy admin: A, B or C.",
	} {
		var list []string
		if names != "" {
			list = strings.Split(names, ",")
		}
		if got := adminOnlyMessage(list); got != want {
			t.Errorf("%q: %q, want %q", names, got, want)
		}
	}
}

func TestSignInByUsernameEmailOrAlias(t *testing.T) {
	now := time.Date(2026, 12, 8, 10, 0, 0, 0, time.UTC)
	cfg, database, accounts := accountWebConfig(t, now)
	accounts.list["partner"] = AccountRecord{ID: "partner", Username: "lauren", Email: "lauren@example.com"}
	localPassword(t, database, "partner", "partner-password-long")
	handler := NewWebHandler("", cfg)
	login := func(username, password string) int {
		body, _ := json.Marshal(map[string]string{"username": username, "password": password})
		request := httptest.NewRequest(http.MethodPost, "/api/login", strings.NewReader(string(body)))
		request.Header.Set("Content-Type", "application/json")
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, request)
		return response.Code
	}
	for _, name := range []string{"lauren", "LAUREN", "Lauren@Example.com", " lauren "} {
		if code := login(name, "partner-password-long"); code != http.StatusOK {
			t.Errorf("%q: status=%d", name, code)
		}
	}
	if code := login("Owner@Example.com", "hunter2"); code != http.StatusOK {
		t.Errorf("alias: status=%d", code)
	}
	// The ID, now that it is not the username, and an old username after a
	// rename sign nobody in, with the ordinary refusal.
	if code := login("partner", "partner-password-long"); code != http.StatusUnauthorized {
		t.Errorf("old username: status=%d", code)
	}
	accounts.list["partner"] = AccountRecord{ID: "partner", Username: "lauren2"}
	if code := login("lauren", "partner-password-long"); code != http.StatusUnauthorized {
		t.Errorf("renamed username: status=%d", code)
	}
	if code := login("lauren@example.com", "partner-password-long"); code != http.StatusUnauthorized {
		t.Errorf("removed email: status=%d", code)
	}
}

func TestSessionReportsRoleAndProfile(t *testing.T) {
	now := time.Date(2026, 12, 8, 10, 0, 0, 0, time.UTC)
	cfg, database, accounts := accountWebConfig(t, now)
	accounts.list["nigel"] = AccountRecord{ID: "nigel", Name: "Nigel", Username: "nigel", Email: "owner@example.com", Admin: true, TelegramUserID: 42}
	accounts.list["partner"] = AccountRecord{ID: "partner", Username: "lauren", Email: "lauren@example.com"}
	handler := NewWebHandler("", cfg)
	read := func(id string) map[string]any {
		cookie, _ := signIn(t, handler, database, id, now)
		request := httptest.NewRequest(http.MethodGet, "/api/session", nil)
		request.AddCookie(cookie)
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, request)
		var body map[string]any
		if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil {
			t.Fatal(err)
		}
		return body
	}
	owner := read("nigel")
	if owner["admin"] != true || owner["owner"] != true {
		t.Fatalf("owner session=%v", owner)
	}
	user := read("partner")
	account := user["account"].(map[string]any)
	if user["admin"] != false || user["owner"] != false || account["username"] != "lauren" || account["email"] != "lauren@example.com" {
		t.Fatalf("user session=%v", user)
	}
}

func TestPerPersonRoutesAllowSelfOrAnAdminForSomeoneElse(t *testing.T) {
	now := time.Date(2026, 12, 8, 10, 0, 0, 0, time.UTC)
	cfg, database, accounts := accountWebConfig(t, now)
	accounts.list["third"] = AccountRecord{ID: "third"}
	if err := database.RegisterAccountAuth(context.Background(), "third"); err != nil {
		t.Fatal(err)
	}
	handler := NewWebHandler(writeConfigFile(t, validConfig()), cfg)
	send := func(as, target string) int {
		cookie, csrf := signIn(t, handler, database, as, now)
		request := httptest.NewRequest(http.MethodDelete, "https://eggy.example/api/accounts/"+target+"/telegram", nil)
		request.AddCookie(cookie)
		request.Header.Set(csrfHeader, csrf)
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, request)
		return response.Code
	}
	if code := send("partner", "third"); code != http.StatusForbidden {
		t.Errorf("user for someone else: %d", code)
	}
	if code := send("partner", "nigel"); code != http.StatusForbidden {
		t.Errorf("user for the owner: %d", code)
	}
	// An admin who is not the owner cannot act on the owner.
	record := accounts.list["partner"]
	record.Admin = true
	accounts.list["partner"] = record
	if code := send("partner", "nigel"); code != http.StatusForbidden {
		t.Errorf("admin for the owner: %d", code)
	}
	// Past the access check the unlink runs against the test config; what
	// matters is that it was not a 403.
	if code := send("partner", "third"); code == http.StatusForbidden {
		t.Errorf("admin for someone else refused")
	}
	if code := send("third", "third"); code == http.StatusForbidden {
		t.Errorf("self refused")
	}
}

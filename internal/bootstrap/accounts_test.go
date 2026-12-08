package bootstrap

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/nigelteosw/eggy/internal/config"
	"github.com/nigelteosw/eggy/internal/ports"
)

// accountTestConfig is appTestConfig converted to accounts: two people, one
// of them the historical owner and bound to the environment login.
func accountTestConfig(dataDir string) config.Config {
	cfg := appTestConfig(dataDir)
	cfg.Owner = config.OwnerConfig{}
	cfg.Telegram = config.TelegramConfig{}
	cfg.Accounts = []config.AccountConfig{
		{ID: "nigel", TelegramUserID: 42, Role: config.RoleAdmin},
		{ID: "partner", Role: config.RoleUser},
	}
	cfg.Web.PasswordAccountID = "nigel"
	cfg.MigrationOwnerID = "nigel"
	return cfg
}

func accountTestSecrets() config.Secrets {
	secrets := appTestSecrets("provider-secret")
	secrets.UIUserEmail = "owner@example.com"
	secrets.UIPassword = "operator-password"
	secrets.EncryptionKey = "MDEyMzQ1Njc4OWFiY2RlZjAxMjM0NTY3ODlhYmNkZWY="
	return secrets
}

// Both shapes mount the same login: the accounts list and the legacy
// owner each answer the password route, and neither has a Google route.
func TestBothConfigShapesMountTheSameLogin(t *testing.T) {
	probe := func(t *testing.T, cfg config.Config, secrets config.Secrets, path string) int {
		t.Helper()
		app, err := NewApp(cfg, secrets, AppOptions{})
		if err != nil {
			t.Fatal(err)
		}
		defer app.database.Close()
		response := httptest.NewRecorder()
		app.Handler().ServeHTTP(response, httptest.NewRequest(http.MethodPost, path, strings.NewReader(`{"username":"owner@example.com","password":"operator-password"}`)))
		return response.Code
	}
	legacySecrets := appTestSecrets("provider-secret")
	legacySecrets.UIUserEmail, legacySecrets.UIPassword = "owner@example.com", "operator-password"
	for name, tc := range map[string]struct {
		cfg     config.Config
		secrets config.Secrets
	}{"accounts": {accountTestConfig(t.TempDir()), accountTestSecrets()}, "legacy": {appTestConfig(t.TempDir()), legacySecrets}} {
		if code := probe(t, tc.cfg, tc.secrets, "/api/login"); code != http.StatusOK {
			t.Fatalf("%s login status=%d", name, code)
		}
		if code := probe(t, tc.cfg, tc.secrets, "/auth/google/start"); code != http.StatusNotFound && code != http.StatusMethodNotAllowed {
			t.Fatalf("%s google start status=%d", name, code)
		}
	}
}

// A schedule whose account was removed before it fired does not run, and is
// switched off rather than retried every minute for someone who is gone.
func TestScheduleForARemovedAccountIsDisabledNotRun(t *testing.T) {
	cfg := accountTestConfig(t.TempDir())
	app, err := NewApp(cfg, accountTestSecrets(), AppOptions{FakeAdapters: true})
	if err != nil {
		t.Fatal(err)
	}
	defer app.database.Close()
	now := time.Date(2026, 9, 12, 10, 0, 0, 0, time.UTC)
	partner := ports.WithPrincipal(context.Background(), ports.Principal{AccountID: "partner"})
	if err := app.scheduler.Add(partner, ports.Schedule{ID: "later", Kind: ports.ScheduleExact, Execution: ports.ScheduleExecutionMessage, Instruction: "remember", NextRun: now.Add(-time.Minute), Enabled: true}); err != nil {
		t.Fatal(err)
	}
	// The account disappears from config before the tick.
	app.config.Accounts = app.config.Accounts[:1]
	if err := app.onScheduleTick(context.Background(), now); err != nil {
		t.Fatal(err)
	}
	app.workers.Wait()
	schedules, err := app.database.Schedules().List(partner)
	if err != nil || len(schedules) != 1 {
		t.Fatalf("partner schedules: %+v, %v", schedules, err)
	}
	schedule := schedules[0]
	if schedule.Enabled || !schedule.PendingRun.IsZero() {
		t.Fatalf("schedule after tick: %+v", schedule)
	}
	// Nothing was delivered anywhere, and nothing was written as partner.
	if recent, _ := app.database.RecentMessages(partner, "telegram", 10); len(recent) != 0 {
		t.Fatalf("removed account's schedule produced history: %+v", recent)
	}
}

// /mode and /model are each person's own: one account's choice is not the
// other's default.
func TestApprovalModeAndModelPreferencesArePerAccount(t *testing.T) {
	app, err := NewApp(accountTestConfig(t.TempDir()), accountTestSecrets(), AppOptions{FakeAdapters: true})
	if err != nil {
		t.Fatal(err)
	}
	defer app.database.Close()
	nigel := ports.WithPrincipal(context.Background(), ports.Principal{AccountID: "nigel"})
	partner := ports.WithPrincipal(context.Background(), ports.Principal{AccountID: "partner"})
	if err := app.approvals.SetMode(nigel, ports.ModeStrict); err != nil {
		t.Fatal(err)
	}
	if mode, _ := app.approvals.Mode(partner); mode != ports.ModeNormal {
		t.Fatalf("partner's mode = %q after nigel chose strict", mode)
	}
	if mode, _ := app.approvals.Mode(nigel); mode != ports.ModeStrict {
		t.Fatalf("nigel's mode = %q", mode)
	}
	if _, _, err := app.ExecuteCommand(partner, "/mode auto"); err != nil {
		t.Fatal(err)
	}
	if mode, _ := app.approvals.Mode(nigel); mode != ports.ModeStrict {
		t.Fatalf("nigel's mode = %q after partner chose auto", mode)
	}
}

// Personal runtime settings belong to the account, not to the session: they
// survive a password reset and a fresh sign-in, a newly created person
// starts from the deployment defaults, and none of it touches the shared
// provider configuration.
func TestPersonalSettingsFollowTheAccountAndLeaveSharedConfigAlone(t *testing.T) {
	app, err := NewApp(accountTestConfig(t.TempDir()), accountTestSecrets(), AppOptions{FakeAdapters: true})
	if err != nil {
		t.Fatal(err)
	}
	defer app.database.Close()
	ctx := context.Background()
	nigel := ports.WithPrincipal(ctx, ports.Principal{AccountID: "nigel"})
	partner := ports.WithPrincipal(ctx, ports.Principal{AccountID: "partner"})
	before := app.config.Providers

	if err := app.runtime.SetShowThinking(nigel, false); err != nil {
		t.Fatal(err)
	}
	if err := app.approvals.SetMode(nigel, ports.ModeAuto); err != nil {
		t.Fatal(err)
	}
	if show, _ := app.runtime.ShowThinking(partner); !show {
		t.Fatal("partner lost thinking because nigel hid theirs")
	}
	if mode, _ := app.approvals.Mode(partner); mode != ports.ModeNormal {
		t.Fatalf("partner's mode=%q after nigel chose auto", mode)
	}
	// A password reset and revocation change credentials and sessions,
	// not preferences.
	record, err := app.database.AccountAuth(ctx, "nigel")
	if err != nil {
		t.Fatal(err)
	}
	if err := app.database.SetAccountPassword(ctx, "nigel", "encoded", record.Generation); err != nil {
		t.Fatal(err)
	}
	if err := app.database.RevokeAccountAuth(ctx, "nigel"); err != nil {
		t.Fatal(err)
	}
	if show, _ := app.runtime.ShowThinking(nigel); show {
		t.Fatal("nigel's thinking preference was lost by a credential change")
	}
	if mode, _ := app.approvals.Mode(nigel); mode != ports.ModeAuto {
		t.Fatalf("nigel's mode=%q after a credential change", mode)
	}
	// A new person inherits nothing.
	third := ports.WithPrincipal(ctx, ports.Principal{AccountID: "third"})
	if err := initializeAccountState(app.database.State(), nil, "third"); err != nil {
		t.Fatal(err)
	}
	if show, _ := app.runtime.ShowThinking(third); !show {
		t.Fatal("a new account inherited hidden thinking")
	}
	if mode, _ := app.approvals.Mode(third); mode != ports.ModeNormal {
		t.Fatalf("a new account inherited mode %q", mode)
	}
	if fmt.Sprint(app.config.Providers) != fmt.Sprint(before) {
		t.Fatal("personal settings changed the shared provider configuration")
	}
}

func TestChatAndWebSharePersonalModelSettings(t *testing.T) {
	cfg := accountTestConfig(t.TempDir())
	model := cfg.ModelAliases["deepseek-pro"]
	model.ReasoningEfforts = []string{"low", "high"}
	cfg.ModelAliases["deepseek-pro"] = model
	app, err := NewApp(cfg, accountTestSecrets(), AppOptions{FakeAdapters: true})
	if err != nil {
		t.Fatal(err)
	}
	defer app.database.Close()
	ctx := ports.WithPrincipal(t.Context(), ports.Principal{AccountID: "nigel"})
	for _, command := range []string{"/model effort high", "/model thinking off"} {
		if _, handled, err := app.ExecuteCommand(ctx, command); err != nil || !handled {
			t.Fatalf("%s: %v", command, err)
		}
	}
	cookie := loginThrough(t, app, "owner@example.com", "operator-password")
	if cookie == nil {
		t.Fatal("login failed")
	}
	_, csrf := sessionOf(t, app, cookie)
	response := apiCall(t, app, cookie, "", http.MethodGet, "/api/agent", "")
	if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), `"effort":"high"`) || !strings.Contains(response.Body.String(), `"show_thinking":false`) {
		t.Fatalf("web did not see chat settings: %d %s", response.Code, response.Body.String())
	}
	request := httptest.NewRequest(http.MethodPost, "/api/agent/effort", strings.NewReader("effort=low"))
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	request.Header.Set("X-Eggy-CSRF", csrf)
	request.AddCookie(cookie)
	response = httptest.NewRecorder()
	app.Handler().ServeHTTP(response, request)
	if response.Code != http.StatusOK {
		t.Fatalf("web effort: %d %s", response.Code, response.Body.String())
	}
	output, _, err := app.ExecuteCommand(ctx, "/model effort")
	if err != nil || !strings.Contains(output, "deepseek-pro: low.") {
		t.Fatalf("chat did not see web effort: %s %v", output, err)
	}
	response = apiCall(t, app, cookie, csrf, http.MethodPost, "/api/agent/thinking", `{"show":true}`)
	if response.Code != http.StatusOK {
		t.Fatalf("web thinking: %d %s", response.Code, response.Body.String())
	}
	output, _, err = app.ExecuteCommand(ctx, "/model thinking")
	if err != nil || !strings.Contains(output, "visibility: on") {
		t.Fatalf("chat did not see web thinking: %s %v", output, err)
	}
	partner := ports.WithPrincipal(t.Context(), ports.Principal{AccountID: "partner"})
	if effort, err := app.runtime.ReasoningEffort(partner); err != nil || effort != "" {
		t.Fatalf("partner effort changed: %s %v", effort, err)
	}
}

// Unprompted output goes only where the account can be reached. A reminder
// for an account with no proactive channel is skipped and completed: it
// used to be stamped for Telegram regardless and fail, or vanish into the
// no-op Telegram a web-only deployment has.
func TestReminderForAnAccountWithNoProactiveChannelIsSkipped(t *testing.T) {
	app, err := NewApp(accountTestConfig(t.TempDir()), accountTestSecrets(), AppOptions{FakeAdapters: true})
	if err != nil {
		t.Fatal(err)
	}
	defer app.database.Close()
	now := time.Date(2026, 9, 12, 10, 0, 0, 0, time.UTC)
	nigel := ports.WithPrincipal(context.Background(), ports.Principal{AccountID: "nigel"})
	partner := ports.WithPrincipal(context.Background(), ports.Principal{AccountID: "partner"})
	for id, owner := range map[string]context.Context{"nigel-due": nigel, "partner-due": partner} {
		if err := app.scheduler.Add(owner, ports.Schedule{ID: id, Kind: ports.ScheduleExact, Execution: ports.ScheduleExecutionMessage, Instruction: "remember", NextRun: now.Add(-time.Minute), Enabled: true}); err != nil {
			t.Fatal(err)
		}
	}
	if _, ok := app.proactiveDestination("partner"); ok {
		t.Fatal("partner has no Telegram link but has a proactive destination")
	}
	if err := app.onScheduleTick(context.Background(), now); err != nil {
		t.Fatal(err)
	}
	app.workers.Wait()
	if recent, _ := app.database.RecentMessages(nigel, "telegram", 10); len(recent) != 1 {
		t.Fatalf("nigel's reminder history: %+v, want the delivered reminder", recent)
	}
	if recent, _ := app.database.RecentMessages(partner, "telegram", 10); len(recent) != 0 {
		t.Fatalf("partner's undeliverable reminder was recorded: %+v", recent)
	}
	// Completed rather than failed: a failed run is due again next minute,
	// which would retry -- and warn -- every minute until someone linked.
	if schedules, err := app.database.Schedules().List(partner); err != nil || len(schedules) != 0 {
		t.Fatalf("partner schedules after the skip: %+v, %v", schedules, err)
	}
}

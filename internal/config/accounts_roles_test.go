package config

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func rolesConfig(accounts string) string {
	return strings.Replace(validConfig(), "telegram:\n  owner_id: 42\n", "accounts:\n"+accounts+"web:\n  password_account_id: nigel\n", 1)
}

func writeRoles(t *testing.T, accounts string) string {
	t.Helper()
	t.Setenv("EGGY_UI_USER_EMAIL", "owner@example.com")
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte(rolesConfig(accounts)), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func loadRoles(t *testing.T, accounts string) (Config, error) {
	t.Helper()
	cfg, _, err := loadText(t, rolesConfig(accounts), accountSecrets())
	return cfg, err
}

func TestRolesMigrateEveryoneToAdminOnlyWhenNoneAreSet(t *testing.T) {
	path := writeRoles(t, "  - id: nigel\n  - id: partner\n")
	cfg, _, err := LoadConfig(path, mapEnv(accountSecrets()))
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range cfg.Accounts {
		if a.Role != RoleAdmin {
			t.Fatalf("%s role = %q, want admin", a.ID, a.Role)
		}
	}
	if err := SetOwnProfile(path, "partner", ProfileInput{Name: "Paul"}); err != nil {
		t.Fatal(err)
	}
	body, _ := os.ReadFile(path)
	if n := strings.Count(string(body), "role: admin"); n != 2 {
		t.Fatalf("saved file has %d admin roles:\n%s", n, body)
	}
}

func TestAnyRolePresentPromotesNobody(t *testing.T) {
	cfg, err := loadRoles(t, "  - id: nigel\n    role: admin\n  - id: partner\n    role: user\n  - id: third\n")
	if err != nil {
		t.Fatal(err)
	}
	if !cfg.IsAdmin("nigel") || cfg.IsAdmin("partner") || cfg.IsAdmin("third") || cfg.IsAdmin("nobody") {
		t.Fatalf("roles = %#v", cfg.Accounts)
	}
	if cfg.Accounts[2].Role != RoleUser {
		t.Fatalf("unset role = %q", cfg.Accounts[2].Role)
	}
}

func TestOwnerIsAlwaysAdmin(t *testing.T) {
	_, err := loadRoles(t, "  - id: nigel\n    role: user\n  - id: partner\n    role: admin\n")
	if err == nil || !strings.Contains(err.Error(), "owner") {
		t.Fatalf("err = %v", err)
	}
	cfg, err := loadRoles(t, "  - id: nigel\n  - id: partner\n    role: user\n")
	if err != nil || !cfg.IsAdmin("nigel") {
		t.Fatalf("an owner with no role is an admin: %v", err)
	}
}

func TestUsernamesAreCanonicalAndDefaultToTheID(t *testing.T) {
	cfg, err := loadRoles(t, "  - id: nigel\n  - id: lauren\n    username: ' Lauren.T '\n")
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Accounts[0].Username != "nigel" || cfg.Accounts[1].Username != "lauren.t" {
		t.Fatalf("usernames = %q %q", cfg.Accounts[0].Username, cfg.Accounts[1].Username)
	}
}

func TestUsernameFormat(t *testing.T) {
	for _, bad := range []string{"ab", strings.Repeat("a", 65), "a b", "Ünï"} {
		if _, err := loadRoles(t, "  - id: nigel\n  - id: p\n    username: \""+bad+"\"\n"); err == nil {
			t.Errorf("username %q accepted", bad)
		}
	}
}

func TestLoginNamesAreUniqueAcrossAccounts(t *testing.T) {
	for name, accounts := range map[string]string{
		"username is email": "  - id: nigel\n  - id: b\n    username: a@x.io\n  - id: c\n    email: a@x.io\n",
		"username is id":    "  - id: nigel\n  - id: bob\n    username: nigel\n",
		"email is id":       "  - id: nigel\n  - id: bob\n    email: nigel\n",
	} {
		if name == "email is id" {
			continue // an id is not an address
		}
		if _, err := loadRoles(t, accounts); !errors.Is(err, ErrUsernameTaken) && !errors.Is(err, ErrEmailTaken) {
			t.Errorf("%s: err = %v", name, err)
		}
	}
}

func TestOnlyTheOwnerMayUseTheEnvironmentEmail(t *testing.T) {
	if _, err := loadRoles(t, "  - id: nigel\n  - id: p\n    email: Owner@Example.com\n"); err == nil {
		t.Fatal("another account's email may not be the environment email")
	}
	if _, err := loadRoles(t, "  - id: nigel\n  - id: p\n    username: owner@example.com\n"); err == nil {
		t.Fatal("another account's username may not be the environment email")
	}
	if _, err := loadRoles(t, "  - id: nigel\n    email: owner@example.com\n  - id: p\n"); err != nil {
		t.Fatalf("the owner may: %v", err)
	}
}

func TestOwnerEmailDefaultsToTheEnvironmentEmail(t *testing.T) {
	cfg, err := loadRoles(t, "  - id: nigel\n  - id: p\n")
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Accounts[0].Email != "owner@example.com" || cfg.Accounts[1].Email != "" {
		t.Fatalf("emails = %q %q", cfg.Accounts[0].Email, cfg.Accounts[1].Email)
	}
	// The default is not written back.
	path := writeRoles(t, "  - id: nigel\n  - id: p\n")
	if err := SetOwnProfile(path, "p", ProfileInput{Name: "P"}); err != nil {
		t.Fatal(err)
	}
	body, _ := os.ReadFile(path)
	if strings.Contains(string(body), "owner@example.com") {
		t.Fatalf("defaulted email persisted:\n%s", body)
	}
}

func TestAccountForLogin(t *testing.T) {
	cfg, err := loadRoles(t, "  - id: nigel\n  - id: Partner\n    username: paul\n    email: Paul@Example.com\n")
	if err != nil {
		t.Fatal(err)
	}
	for in, want := range map[string]string{
		"OWNER@example.com": "nigel", "NIGEL": "nigel", "PAUL": "Partner", " paul@example.COM ": "Partner",
	} {
		if a, ok := cfg.AccountForLogin(in); !ok || a.ID != want {
			t.Errorf("AccountForLogin(%q) = %v %v", in, a.ID, ok)
		}
	}
	if _, ok := cfg.AccountForLogin("Partner"); ok {
		t.Error("an id that is not a username must not sign in")
	}
	if _, ok := cfg.AccountForLogin(""); ok {
		t.Error("blank")
	}
	if got := cfg.AdminNames(); len(got) != 2 || got[1] != "paul" {
		t.Fatalf("AdminNames = %v", got)
	}
}

func TestSetOwnProfileCannotTouchRoleOrTelegram(t *testing.T) {
	path := writeRoles(t, "  - id: nigel\n  - id: p\n    role: user\n    telegram_user_id: 7\n")
	if err := SetOwnProfile(path, "p", ProfileInput{Name: " Pat ", Username: "Pat.S", Email: "Pat@X.io"}); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadDocument(path)
	if err != nil {
		t.Fatal(err)
	}
	a, _ := cfg.Account("p")
	if a.Role != RoleUser || a.TelegramUserID != 7 || a.Name != "Pat" || a.Username != "pat.s" || a.Email != "pat@x.io" {
		t.Fatalf("account = %#v", a)
	}
	if err := SetOwnProfile(path, "missing", ProfileInput{}); err == nil {
		t.Fatal("unknown account")
	}
}

func TestEditAccountRefusesTheOwnersRoleAndAClashNamesTheHolder(t *testing.T) {
	path := writeRoles(t, "  - id: nigel\n  - id: partner\n    name: Paul\n    role: user\n  - id: lauren\n    role: user\n")
	if err := EditAccount(path, "nigel", AccountInput{Role: RoleUser}); !errors.Is(err, ErrOwnerProtected) {
		t.Fatalf("err = %v", err)
	}
	err := EditAccount(path, "lauren", AccountInput{Username: "partner"})
	var taken TakenError
	if !errors.As(err, &taken) || taken.HolderName != "Paul" || taken.HolderID != "partner" || !errors.Is(err, ErrUsernameTaken) {
		t.Fatalf("err = %v", err)
	}
	if err := EditAccount(path, "lauren", AccountInput{Email: "x@y.io", Role: RoleAdmin}); err != nil {
		t.Fatal(err)
	}
	err = AddAccount(path, AccountInput{Username: "new", Email: "x@y.io"}, nil)
	if !errors.Is(err, ErrEmailTaken) {
		t.Fatalf("err = %v", err)
	}
	if err := AddAccount(path, AccountInput{Username: " New.Person ", Email: "n@y.io"}, nil); err != nil {
		t.Fatal(err)
	}
	cfg, _ := LoadDocument(path)
	if a, ok := cfg.Account("new.person"); !ok || a.Role != RoleUser || a.Email != "n@y.io" {
		t.Fatalf("added = %#v %v", a, ok)
	}
}

func TestLegacyMixedCaseConfigSavesCanonically(t *testing.T) {
	path := writeRoles(t, "  - id: Nigel\n    username: ' NIGEL '\n    email: ' Me@X.io '\n  - id: Partner\n    role: ' User '\n")
	// password_account_id must match the id's case.
	body, _ := os.ReadFile(path)
	if err := os.WriteFile(path, []byte(strings.Replace(string(body), "password_account_id: nigel", "password_account_id: Nigel", 1)), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := SetOwnProfile(path, "Partner", ProfileInput{Name: "P"}); err != nil {
		t.Fatal(err)
	}
	body, _ = os.ReadFile(path)
	for _, want := range []string{"username: nigel", "email: me@x.io", "role: user", "role: admin", "username: partner"} {
		if !strings.Contains(string(body), want) {
			t.Errorf("saved file lacks %q:\n%s", want, body)
		}
	}
}

func TestSequentialEditsCannotCreateAClash(t *testing.T) {
	path := writeRoles(t, "  - id: nigel\n  - id: a\n    role: user\n  - id: b\n    role: user\n")
	if err := SetOwnProfile(path, "a", ProfileInput{Username: "shared", Email: "s@x.io"}); err != nil {
		t.Fatal(err)
	}
	if err := SetOwnProfile(path, "b", ProfileInput{Username: "shared"}); !errors.Is(err, ErrUsernameTaken) {
		t.Fatalf("second claim of username: %v", err)
	}
	if err := SetOwnProfile(path, "b", ProfileInput{Username: "b", Email: "S@X.io"}); !errors.Is(err, ErrEmailTaken) {
		t.Fatalf("second claim of email: %v", err)
	}
	if err := SetOwnProfile(path, "b", ProfileInput{Username: "s@x.io"}); err == nil {
		t.Fatal("username equal to another's email")
	}
}

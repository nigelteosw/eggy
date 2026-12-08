package config

import (
	"strings"
	"testing"
)

func ptr(s string) *string { return &s }

func TestPinMustNameAConfiguredAliasAndNotAnAdmin(t *testing.T) {
	path := writeRoles(t, "  - id: nigel\n  - id: partner\n    role: user\n  - id: boss\n    role: admin\n")
	if err := EditAccount(path, "partner", AccountInput{Model: ptr("nope")}); err == nil || !strings.Contains(err.Error(), "nope") {
		t.Fatalf("unknown alias: %v", err)
	}
	if err := EditAccount(path, "boss", AccountInput{Model: ptr("deepseek-pro")}); err == nil {
		t.Fatal("an admin must not be pinned")
	}
	if err := EditAccount(path, "nigel", AccountInput{Model: ptr("deepseek-pro")}); err == nil {
		t.Fatal("the owner must not be pinned")
	}
	if err := EditAccount(path, "partner", AccountInput{Model: ptr("deepseek-pro")}); err != nil {
		t.Fatal(err)
	}
	// Omitting the model keeps the pin; an explicit empty one clears it.
	if err := EditAccount(path, "partner", AccountInput{Name: "P"}); err != nil {
		t.Fatal(err)
	}
	if got := storedModel(t, path); got != "deepseek-pro" {
		t.Fatalf("pin = %q, want kept", got)
	}
	if err := EditAccount(path, "partner", AccountInput{Model: ptr("")}); err != nil {
		t.Fatal(err)
	}
	if got := storedModel(t, path); got != "" {
		t.Fatalf("pin = %q, want cleared", got)
	}
}

func TestRemovingAPinnedAliasIsRefusedWithTheirName(t *testing.T) {
	path := writeRoles(t, "  - id: nigel\n  - id: partner\n    name: Paul\n    role: user\n    model: deepseek-pro\n")
	err := RemoveModelAlias(path, "deepseek-pro")
	if err == nil || !strings.Contains(err.Error(), "Paul") {
		t.Fatalf("err = %v", err)
	}
}

func storedModel(t *testing.T, path string) string {
	t.Helper()
	cfg, err := LoadDocument(path)
	if err != nil {
		t.Fatal(err)
	}
	a, _ := cfg.Account("partner")
	return a.Model
}

func TestPromotingAPinnedUserClearsTheirPin(t *testing.T) {
	path := writeRoles(t, "  - id: nigel\n  - id: partner\n    role: user\n    model: deepseek-pro\n")
	if err := EditAccount(path, "partner", AccountInput{Role: RoleAdmin}); err != nil {
		t.Fatal(err)
	}
	if got := storedModel(t, path); got != "" {
		t.Fatalf("pin = %q, want cleared", got)
	}
}

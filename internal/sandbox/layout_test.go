package sandbox

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestWorkspaceNamesAreKeyedAndStable(t *testing.T) {
	if _, err := NewWorkspace("/data", ""); err == nil {
		t.Fatal("named directories without a key")
	}
	one, err := NewWorkspace("/data", "key-one")
	if err != nil {
		t.Fatal(err)
	}
	two, _ := NewWorkspace("/data", "key-two")
	alice := one.Name("alice")
	if alice != one.Name("alice") {
		t.Fatal("the name changed between calls")
	}
	if alice == one.Name("bob") {
		t.Fatal("two accounts share a directory")
	}
	if alice == two.Name("alice") {
		t.Fatal("the name does not depend on the key")
	}
	if strings.Contains(alice, "alice") || len(alice) != 32 || strings.ContainsAny(alice, "/.") {
		t.Fatalf("name %q reveals the account or is not a plain directory name", alice)
	}
	// The label predates the shared workspace: existing directories keep
	// their names.
	if alice != "2a53c5abee295bbf900cd413204db046" {
		t.Fatalf("name %q changed: every existing account directory would be lost", alice)
	}
}

// The paths the extensions use are the ones the sandbox confines by: a run
// built with RunDir is recognised by AccountOf, and both an account and its
// runs read the mirrors Mirrors names.
func TestWorkspacePathsAgreeWithTheConfinement(t *testing.T) {
	w, err := NewWorkspace("/data", "k")
	if err != nil {
		t.Fatal(err)
	}
	if w.Root() != filepath.Join("/data", WorkspaceDir) || w.Mirrors() != filepath.Join("/data", MirrorsDir) {
		t.Fatalf("root %q, mirrors %q", w.Root(), w.Mirrors())
	}
	account := w.Account("alice")
	if filepath.Dir(account) != w.Root() {
		t.Fatalf("account %q is not under %q", account, w.Root())
	}
	run := RunDir(account, strings.Repeat("a", 32))
	if got, ok := AccountOf(run); !ok || got != account {
		t.Fatalf("AccountOf(%q) = %q, %v", run, got, ok)
	}
	if RunCheckout(account, strings.Repeat("a", 32)) != filepath.Join(run, "ws") {
		t.Fatal("a run's checkout is not its ws")
	}
	if SpaceDir(account, "app") != filepath.Join(account, "ws", "app") {
		t.Fatal("a space is not under the account's ws")
	}
	for _, dir := range []string{account, run} {
		if got, ok := mirrorsFor(dir); !ok || got != w.Mirrors() {
			t.Fatalf("mirrorsFor(%q) = %q, %v", dir, got, ok)
		}
	}
}

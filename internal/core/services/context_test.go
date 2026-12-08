package services

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"

	contextmarkdown "github.com/nigelteosw/eggy/internal/context/markdown"
	"github.com/nigelteosw/eggy/internal/ports"
)

func TestSecretGuardRejectsCredentials(t *testing.T) {
	guard := NewSecretGuard([]string{"exact-active-secret"})
	for _, input := range []struct{ section, content string }{
		{"Credentials", "ordinary"}, {"Notes", "github_pat_abcdefghijklmnopqrstuvwxyz"}, {"Notes", "Bearer abcdef"},
		{"Notes", "password=hunter2"}, {"Notes", "-----BEGIN PRIVATE KEY-----"}, {"Notes", "exact-active-secret"},
	} {
		if err := guard.Validate(input.section, input.content); err == nil || !strings.Contains(err.Error(), "secret") {
			t.Fatalf("section=%q content=%q error=%v", input.section, input.content, err)
		}
	}
	if err := guard.Validate("Preferences", "Use repository eggy by default"); err != nil {
		t.Fatal(err)
	}
}

func memoryToolFor(t *testing.T, secrets []string) (ports.Tool, ports.ContextStore) {
	t.Helper()
	dir := t.TempDir()
	store := contextmarkdown.Open(contextmarkdown.Paths{
		Soul:     filepath.Join(dir, "SOUL.md"),
		Memories: func(string) (string, error) { return dir, nil },
	}, contextmarkdown.DefaultUserMaxBytes, contextmarkdown.DefaultMemoryMaxBytes, 0)
	tools := NewContextTools(store, NewSecretGuard(secrets), func() []string { return []string{"Nigel"} })
	if len(tools) != 1 || tools[0].Definition().Name != "memory" {
		t.Fatalf("expected a single memory tool, got %d", len(tools))
	}
	return tools[0], store
}

func TestMemoryToolCuratesUserAndMemory(t *testing.T) {
	tool, store := memoryToolFor(t, []string{"secret-value"})
	ctx := ports.WithPrincipal(context.Background(), ports.Principal{AccountID: "42"})

	result, err := tool.Execute(ctx, json.RawMessage(`{"action":"add","file":"user","text":"Prefers concise answers"}`))
	if err != nil || string(result) != `{"updated":true}` {
		t.Fatalf("result=%s err=%v", result, err)
	}
	if _, err := tool.Execute(ctx, json.RawMessage(`{"action":"add","file":"memory","text":"Eggy is trusted"}`)); err != nil {
		t.Fatal(err)
	}
	if _, err := tool.Execute(ctx, json.RawMessage(`{"action":"replace","file":"memory","old_text":"trusted","text":"Eggy is trusted for eggy"}`)); err != nil {
		t.Fatal(err)
	}
	if _, err := tool.Execute(ctx, json.RawMessage(`{"action":"remove","file":"user","old_text":"concise"}`)); err != nil {
		t.Fatal(err)
	}

	loaded, err := store.Load(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(loaded.User, "concise") {
		t.Fatalf("user=%q", loaded.User)
	}
	if !strings.Contains(loaded.Memory, "- Eggy is trusted for eggy") {
		t.Fatalf("memory=%q", loaded.Memory)
	}
}

// TestMemoryToolRejectsSecretsAndUnwritableFiles proves the guard still runs
// on the unified surface, and that SOUL.md has no route through it now that
// it is owner-editable only.
func TestMemoryToolRejectsSecretsAndUnwritableFiles(t *testing.T) {
	tool, store := memoryToolFor(t, []string{"secret-value"})
	ctx := ports.WithPrincipal(context.Background(), ports.Principal{AccountID: "42"})

	if _, err := tool.Execute(ctx, json.RawMessage(`{"action":"add","file":"memory","text":"token: secret-value"}`)); err == nil {
		t.Fatal("expected secret rejection")
	}
	for _, file := range []string{"heartbeat", "nonsense"} {
		raw := json.RawMessage(`{"action":"add","file":"` + file + `","text":"identity"}`)
		if _, err := tool.Execute(ctx, raw); err == nil || !strings.Contains(err.Error(), "file must be") {
			t.Fatalf("file=%q err=%v", file, err)
		}
	}
	loaded, err := store.Load(ctx)
	if err != nil || strings.Contains(loaded.Memory, "secret-value") || strings.Contains(loaded.Soul, "identity") {
		t.Fatalf("context=%#v err=%v", loaded, err)
	}
}

func TestMemoryToolValidatesArguments(t *testing.T) {
	tool, _ := memoryToolFor(t, nil)
	ctx := ports.WithPrincipal(context.Background(), ports.Principal{AccountID: "42"})
	for name, raw := range map[string]string{
		"missing text on add":         `{"action":"add","file":"memory"}`,
		"missing old_text on remove":  `{"action":"remove","file":"memory"}`,
		"missing old_text on replace": `{"action":"replace","file":"memory","text":"new"}`,
		"unknown action":              `{"action":"merge","file":"memory","text":"new"}`,
		"unknown field":               `{"action":"add","file":"memory","text":"new","section":"Notes"}`,
	} {
		if _, err := tool.Execute(ctx, json.RawMessage(raw)); err == nil {
			t.Fatalf("%s: expected error", name)
		}
	}
	// A miss is reported rather than silently succeeding.
	if _, err := tool.Execute(ctx, json.RawMessage(`{"action":"remove","file":"memory","old_text":"never stored"}`)); err == nil {
		t.Fatal("expected error removing an entry that does not exist")
	}
}

// TestMemoryWritesAreSilentInNormalModeAndStillGatedByStrict is the whole
// argument for ports.InternalTool in one test. Remembering a fact used to cost
// the owner an approval tap and a "{"updated":true}" message for every entry,
// which is the training-to-tap-approve failure the gate exists to avoid -- for
// a write that lands in a file they already read in the prompt. Strict is what
// keeps this from being a bypass: an owner who wants to see every call still
// does.
func TestMemoryWritesAreSilentInNormalModeAndStillGatedByStrict(t *testing.T) {
	tool, store := memoryToolFor(t, nil)
	service := NewApprovalService(newFakeStateStore(), time.Now, 30*time.Minute, ports.ModeNormal)
	gated := NewApprovalGatedToolIf(tool, service, service, RuleFor(tool.Definition()))
	ctx := ports.WithPrincipal(context.Background(), ports.Principal{AccountID: "42"})

	if _, err := gated.Execute(ctx, json.RawMessage(`{"action":"add","file":"memory","text":"Runs Future Lawyers"}`)); err != nil {
		t.Fatal(err)
	}
	loaded, err := store.Load(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(loaded.Memory, "Runs Future Lawyers") {
		t.Fatalf("a memory write did not land in normal mode: %q", loaded.Memory)
	}
	if pending, _ := service.Pending(ctx); len(pending) != 0 {
		t.Fatalf("a memory write asked the owner: %+v", pending)
	}
	// No gate, so no notice: the description must not tell the model to expect
	// an approval that never comes.
	if strings.Contains(gated.Definition().Description, "approval") {
		t.Fatalf("description=%q", gated.Definition().Description)
	}

	if err := service.SetMode(ctx, ports.ModeStrict); err != nil {
		t.Fatal(err)
	}
	if _, err := gated.Execute(ctx, json.RawMessage(`{"action":"add","file":"memory","text":"Mentors two students"}`)); err != nil {
		t.Fatal(err)
	}
	loaded, err = store.Load(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(loaded.Memory, "Mentors two students") {
		t.Fatalf("strict mode let a memory write through: %q", loaded.Memory)
	}
	if pending, _ := service.Pending(ctx); len(pending) != 1 {
		t.Fatalf("strict mode recorded no approval: %+v", pending)
	}
}

func TestMemoryToolWritesTheWatchList(t *testing.T) {
	tool, store := memoryToolFor(t, nil)
	ctx := ports.WithPrincipal(context.Background(), ports.Principal{AccountID: "42"})

	if _, err := tool.Execute(ctx, json.RawMessage(`{"action":"add","file":"watch","text":"deploy on Railway — check it settles"}`)); err != nil {
		t.Fatalf("Execute: %v", err)
	}
	loaded, err := store.Load(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(loaded.Watch, "check it settles") {
		t.Fatalf("watch=%q", loaded.Watch)
	}
	// The watch list is its own document: a write there must not land in the
	// documents the owner keeps facts in.
	if strings.Contains(loaded.Memory, "check it settles") || strings.Contains(loaded.User, "check it settles") {
		t.Fatalf("watch entry leaked: memory=%q user=%q", loaded.Memory, loaded.User)
	}
}

// SOUL.md is prose: the agent rewrites it whole, with replace and no
// old_text, and never edits it by entry.
func TestMemoryToolRewritesSoulWhole(t *testing.T) {
	tool, store := memoryToolFor(t, []string{"secret-value"})
	ctx := ports.WithPrincipal(context.Background(), ports.Principal{AccountID: "42", Admin: true})

	soul := "# Eggy Soul\n\n## Voice\n\nTerse. No exclamation marks."
	raw, _ := json.Marshal(map[string]string{"action": "replace", "file": "soul", "text": soul})
	if _, err := tool.Execute(ctx, raw); err != nil {
		t.Fatalf("Execute: %v", err)
	}
	loaded, err := store.Load(ctx)
	if err != nil || loaded.Soul != soul+"\n" {
		t.Fatalf("soul=%q err=%v", loaded.Soul, err)
	}
	for _, call := range []string{
		`{"action":"add","file":"soul","text":"be terse"}`,
		`{"action":"remove","file":"soul","old_text":"Terse"}`,
		`{"action":"replace","file":"soul","old_text":"Terse","text":"Chatty"}`,
		`{"action":"replace","file":"soul","text":"token: secret-value"}`,
	} {
		if _, err := tool.Execute(ctx, json.RawMessage(call)); err == nil {
			t.Fatalf("%s succeeded", call)
		}
	}
	if loaded, _ := store.Load(ctx); loaded.Soul != soul+"\n" {
		t.Fatalf("a refused call changed soul: %q", loaded.Soul)
	}
}

// SOUL.md is shared, so rewriting it is an admin's: a user's call refuses
// with the admin refusal, before any approval could be raised, and their own
// documents stay theirs to curate.
func TestMemoryToolSoulIsAdminOnly(t *testing.T) {
	tool, store := memoryToolFor(t, nil)
	ctx := ports.WithPrincipal(context.Background(), ports.Principal{AccountID: "7"})
	call := json.RawMessage(`{"action":"replace","file":"soul","text":"# Chatty"}`)
	guard, ok := tool.(ports.CallGuard)
	if !ok {
		t.Fatal("memory does not refuse calls before the gate")
	}
	if err := guard.RefuseCall(ctx, call); err == nil || err.Error() != "That needs an Eggy admin: Nigel." {
		t.Fatalf("RefuseCall = %v", err)
	}
	if _, err := tool.Execute(ctx, call); err == nil || err.Error() != "That needs an Eggy admin: Nigel." {
		t.Fatalf("Execute = %v", err)
	}
	if loaded, _ := store.Load(ctx); strings.Contains(loaded.Soul, "Chatty") {
		t.Fatal("a user rewrote the soul")
	}
	for _, call := range []string{
		`{"action":"add","file":"user","text":"Likes tea"}`,
		`{"action":"add","file":"memory","text":"Repo is eggy"}`,
		`{"action":"add","file":"watch","text":"The parcel"}`,
		`{"action":"replace","file":"user","old_text":"tea","text":"Likes green tea"}`,
	} {
		if err := guard.RefuseCall(ctx, json.RawMessage(call)); err != nil {
			t.Fatalf("%s refused: %v", call, err)
		}
		if _, err := tool.Execute(ctx, json.RawMessage(call)); err != nil {
			t.Fatalf("%s: %v", call, err)
		}
	}
	if effect := tool.Definition().Effect; !effect.Internal || effect.ReadOnly || len(effect.Mutations) != 0 {
		t.Fatal("memory's effect changed")
	}
}

// TestSecretGuardRedactsAContainingSecretWhole pins the order: a secret that
// contains another must be masked whole, or its tail survives into memory or
// a trace once the shorter one is replaced first.
func TestSecretGuardRedactsAContainingSecretWhole(t *testing.T) {
	guard := NewSecretGuard([]string{"abc123", "abc123-long-tail"})
	got := guard.Redact("key abc123-long-tail end")
	if got != "key [redacted] end" {
		t.Fatalf("Redact=%q, want the longer secret masked whole", got)
	}
}

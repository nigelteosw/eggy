package sqlite

import (
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/nigelteosw/eggy/internal/core/approvals"
	"github.com/nigelteosw/eggy/internal/ports"
)

// A fresh home has no state row at all, and must read as the zero state
// rather than as an error: first boot is the common case.
func TestStateStoreStartsEmptyAndRoundTripsEveryField(t *testing.T) {
	state := newTestStore(t, 0).State()
	ctx := as("owner")
	initial, err := state.Load(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if initial.Version != 0 || len(initial.Approvals) != 0 || len(initial.ProcessedEvents) != 0 {
		t.Fatalf("initial=%#v", initial)
	}
	seen := time.Date(2026, 9, 6, 10, 0, 0, 0, time.FixedZone("SGT", 8*3600))
	updated, err := state.Update(ctx, func(next *ports.State) error {
		next.ApprovalMode = ports.ModeStrict
		next.Approvals = map[string]approvals.Approval{"a1": {ID: "a1", Action: "tool_call", Status: approvals.Pending, CreatedAt: seen, ExpiresAt: seen.Add(30 * time.Minute)}}
		next.ProcessedEvents = map[string]time.Time{"telegram:1": seen}
		next.ProactiveMessages = []time.Time{seen, seen.Add(time.Hour)}
		next.Agent = ports.AgentRuntimeState{SelectedModel: "deepseek-pro", ReasoningEffort: "high", HideThinking: true}
		next.Repositories = map[string]ports.Repository{"eggy": {Name: "eggy", CloneURL: "https://example/eggy.git"}}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if updated.Version != 1 || updated.SchemaVersion != MachineStateVersion {
		t.Fatalf("updated=%#v", updated)
	}
	reloaded, err := state.Load(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if reloaded.ApprovalMode != ports.ModeStrict || reloaded.Agent.SelectedModel != "deepseek-pro" || !reloaded.Agent.HideThinking {
		t.Fatalf("reloaded=%#v", reloaded)
	}
	if got := reloaded.Approvals["a1"]; got.Action != "tool_call" || !got.CreatedAt.Equal(seen) {
		t.Fatalf("approval=%#v", got)
	}
	if got := reloaded.ProcessedEvents["telegram:1"]; !got.Equal(seen) {
		t.Fatalf("processed=%v", got)
	}
	if len(reloaded.ProactiveMessages) != 2 || !reloaded.ProactiveMessages[0].Equal(seen) {
		t.Fatalf("proactive=%v", reloaded.ProactiveMessages)
	}
	if reloaded.Repositories["eggy"].CloneURL != "https://example/eggy.git" {
		t.Fatalf("repositories=%#v", reloaded.Repositories)
	}
}

// Writers to one account's state never lose each other's change: each
// mutation runs on what the one before it committed. An expected-version check
// here once refused the second of two coinciding writes, which surfaced as an
// approve tap failing with "state version conflict".
func TestStateStoreConcurrentUpdatesAllLand(t *testing.T) {
	state := newTestStore(t, 0).State()
	ctx := as("owner")
	const writers = 16
	var group sync.WaitGroup
	errs := make(chan error, writers)
	for i := range writers {
		group.Add(1)
		go func() {
			defer group.Done()
			id := fmt.Sprintf("a%d", i)
			_, err := state.Update(ctx, func(next *ports.State) error {
				next.Approvals[id] = approvals.Approval{ID: id}
				return nil
			})
			errs <- err
		}()
	}
	group.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	current, err := state.Load(ctx)
	if err != nil || len(current.Approvals) != writers || current.Version != writers {
		t.Fatalf("approvals=%d version=%d err=%v, want %d of each", len(current.Approvals), current.Version, err, writers)
	}
}

// A mutation that fails partway leaves the previous state: the read and the
// write are one transaction, so there is no half-applied update to recover.
func TestStateStoreRollsBackAFailedMutation(t *testing.T) {
	state := newTestStore(t, 0).State()
	ctx := as("owner")
	if _, err := state.Update(ctx, func(next *ports.State) error {
		next.Approvals["keep"] = approvals.Approval{ID: "keep"}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	failure := errors.New("mutation failed")
	if _, err := state.Update(ctx, func(next *ports.State) error {
		next.Approvals["gone"] = approvals.Approval{ID: "gone"}
		delete(next.Approvals, "keep")
		return failure
	}); !errors.Is(err, failure) {
		t.Fatalf("err=%v", err)
	}
	current, err := state.Load(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := current.Approvals["keep"]; !ok || len(current.Approvals) != 1 || current.Version != 1 {
		t.Fatalf("current=%#v", current)
	}
}

// The retired auto-mode boolean has to survive a round trip until the
// approval service clears it, or an owner's existing bypass would silently
// come back on at the first write.
func TestStateStoreCarriesTheRetiredAutoModeBoolean(t *testing.T) {
	state := newTestStore(t, 0).State()
	ctx := as("owner")
	if _, err := state.Update(ctx, func(next *ports.State) error {
		next.ApprovalAutoMode = true
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	loaded, err := state.Load(ctx)
	if err != nil || !loaded.ApprovalAutoMode {
		t.Fatalf("loaded=%#v err=%v", loaded, err)
	}
	if _, err := state.Update(ctx, func(next *ports.State) error {
		next.ApprovalMode = ports.ModeAuto
		next.ApprovalAutoMode = false
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	cleared, err := state.Load(ctx)
	if err != nil || cleared.ApprovalAutoMode || cleared.ApprovalMode != ports.ModeAuto {
		t.Fatalf("cleared=%#v err=%v", cleared, err)
	}
}

func TestScheduleStoreCreateIsUniqueAndTimesKeepTheirOffset(t *testing.T) {
	schedules := newTestStore(t, 0).Schedules()
	singapore := time.FixedZone("SGT", 8*3600)
	next := time.Date(2026, 9, 7, 9, 0, 0, 0, singapore)
	job := ports.Schedule{ID: "morning", Kind: ports.ScheduleRecurring, Execution: ports.ScheduleExecutionAgent,
		Instruction: "status", Expression: "0 9 * * *", NextRun: next, Enabled: true}
	if err := schedules.Create(as("owner"), job); err != nil {
		t.Fatal(err)
	}
	if err := schedules.Create(as("owner"), job); err == nil {
		t.Fatal("a second schedule took an id that was already taken")
	}
	listed, err := schedules.List(as("owner"))
	if err != nil || len(listed) != 1 {
		t.Fatalf("listed=%+v err=%v", listed, err)
	}
	stored := listed[0]
	// A "09:00 daily" job computed in the owner's location must come back
	// with that location's offset, not normalized to UTC.
	if _, offset := stored.NextRun.Zone(); offset != 8*3600 {
		t.Fatalf("offset=%d next=%v", offset, stored.NextRun)
	}
	if !stored.NextRun.Equal(next) || stored.Execution != ports.ScheduleExecutionAgent || !stored.Enabled {
		t.Fatalf("stored=%#v", stored)
	}
}

func TestScheduleStoreReportsMissingJobsAndDeletesIdempotently(t *testing.T) {
	schedules := newTestStore(t, 0).Schedules()
	if err := schedules.Update(as("owner"), "absent", func(*ports.Schedule) error { return nil }); !errors.Is(err, ports.ErrScheduleNotFound) {
		t.Fatalf("err=%v", err)
	}
	// Cancelling a job that is already gone is what the owner asked for.
	if err := schedules.Delete(as("owner"), "absent"); err != nil {
		t.Fatal(err)
	}
	if err := schedules.Create(as("owner"), ports.Schedule{ID: "../escape", Kind: ports.ScheduleExact, Instruction: "no"}); err == nil {
		t.Fatal("an unusable schedule id was accepted")
	}
}

func TestAuthRecordsRoundTripAndDelete(t *testing.T) {
	records := newTestStore(t, 0).Auth()
	if _, err := records.Read("google", "workspace"); err == nil {
		t.Fatal("an absent record loaded")
	}
	if err := records.Write("google", "workspace", []byte(`{"ciphertext":"abc"}`)); err != nil {
		t.Fatal(err)
	}
	stored, err := records.Read("google", "workspace")
	if err != nil || string(stored) != `{"ciphertext":"abc"}` {
		t.Fatalf("stored=%s err=%v", stored, err)
	}
	if err := records.Update("google", "workspace", func(current json.RawMessage) (json.RawMessage, error) {
		if string(current) != `{"ciphertext":"abc"}` {
			t.Fatalf("update saw %s", current)
		}
		return json.RawMessage(`{"ciphertext":"def"}`), nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := records.Delete("google", "workspace"); err != nil {
		t.Fatal(err)
	}
	if _, err := records.Read("google", "workspace"); err == nil {
		t.Fatal("a deleted record still loads")
	}
	if err := records.Write("bad name", "workspace", []byte(`{}`)); err == nil {
		t.Fatal("an unusable section name was accepted")
	}
}

// A database written by a newer build must be refused rather than read with
// the wrong shape: the alternative is a silent downgrade that drops fields
// the newer binary was keeping.
func TestOpenRefusesANewerMachineStateVersion(t *testing.T) {
	path := filepath.Join(t.TempDir(), "eggy.db")
	store, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.db.Exec(`UPDATE schema_meta SET value = ? WHERE key = ?`, MachineStateVersion+1, machineStateVersionKey); err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(path); err == nil {
		t.Fatal("a home from a newer Eggy opened anyway")
	}
}

package sqlite

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/nigelteosw/eggy/internal/ports"
)

var _ ports.EggyFlowStore = (*Store)(nil)

func flowRecording(id, account, status string, at time.Time) ports.EggyFlowRecording {
	return ports.EggyFlowRecording{
		ID: id, Title: "Lecture " + id, Context: "ctx", Template: "lecture", Language: "en", Provider: "openrouter", Model: "m",
		Status: status, AudioMIME: "audio/webm", HeartbeatAt: at, CreatedAt: at, UpdatedAt: at,
	}
}

func TestEggyFlowRecordingLifecycleAndAccountIsolation(t *testing.T) {
	db, err := Open(filepath.Join(t.TempDir(), "eggy.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	at := time.Date(2026, 12, 17, 9, 0, 0, 0, time.UTC)
	a := as("a")
	b := as("b")
	rec := flowRecording("r1", "a", ports.EggyFlowStateDraft, at)
	if err := db.CreateEggyFlowRecording(a, rec); err != nil {
		t.Fatal(err)
	}
	if got, err := db.GetEggyFlowRecording(a, "r1"); err != nil || got.Title != rec.Title || got.AccountID != "a" || got.Status != rec.Status {
		t.Fatalf("get = %+v err=%v", got, err)
	}
	if _, err := db.GetEggyFlowRecording(b, "r1"); !errors.Is(err, ports.ErrEggyFlowNotFound) {
		t.Fatalf("other account get err = %v", err)
	}
	if list, err := db.ListEggyFlowRecordings(b); err != nil || len(list) != 0 {
		t.Fatalf("other account list = %v err=%v", list, err)
	}
	if err := db.PutEggyFlowCapturePart(a, ports.EggyFlowCapturePart{RecordingID: "r1", Seq: 0, Bytes: 3, SHA256: "abc", ReceivedAt: at}); err != nil {
		t.Fatal(err)
	}
	if err := db.PutEggyFlowCapturePart(a, ports.EggyFlowCapturePart{RecordingID: "r1", Seq: 0, Bytes: 3, SHA256: "abc", ReceivedAt: at}); err != nil {
		t.Fatalf("idempotent part err = %v", err)
	}
	if err := db.PutEggyFlowCapturePart(a, ports.EggyFlowCapturePart{RecordingID: "r1", Seq: 0, Bytes: 3, SHA256: "different", ReceivedAt: at}); !errors.Is(err, ports.ErrEggyFlowConflict) {
		t.Fatalf("conflicting part err = %v", err)
	}
	if err := db.PutEggyFlowCapturePart(b, ports.EggyFlowCapturePart{RecordingID: "r1", Seq: 0, Bytes: 3, SHA256: "abc", ReceivedAt: at}); !errors.Is(err, ports.ErrEggyFlowNotFound) {
		t.Fatalf("other account upload err = %v", err)
	}
	updated, err := db.UpdateEggyFlowRecording(a, "r1", func(r *ports.EggyFlowRecording) error {
		r.Status = ports.EggyFlowStateQueued
		r.AudioBytes = 99
		return nil
	})
	if err != nil || updated.Status != ports.EggyFlowStateQueued || updated.AudioBytes != 99 || updated.AccountID != "a" {
		t.Fatalf("updated = %+v err=%v", updated, err)
	}
	// Idempotent transcript updates and worker query.
	parts := []ports.EggyFlowTranscriptionPart{{RecordingID: "r1", Index: 0, StartMS: 0, EndMS: 1000, State: ports.EggyFlowPartPending}}
	if err := db.CreateEggyFlowTranscriptionParts(a, "r1", parts); err != nil {
		t.Fatal(err)
	}
	if err := db.CreateEggyFlowTranscriptionParts(a, "r1", parts); err != nil {
		t.Fatalf("creating existing parts must be ignored: %v", err)
	}
	next, ok, err := db.NextEggyFlowRecording(context.Background())
	if err != nil || !ok || next.ID != "r1" || next.AccountID != "a" {
		t.Fatalf("next = %+v ok=%v err=%v", next, ok, err)
	}
	if err := db.TouchEggyFlowHeartbeat(b, "r1", at); !errors.Is(err, ports.ErrEggyFlowNotFound) {
		t.Fatalf("other account heartbeat err = %v", err)
	}
	deleted, err := db.DeleteEggyFlowRecording(a, "r1")
	if err != nil || deleted.ID != "r1" {
		t.Fatalf("delete = %+v err=%v", deleted, err)
	}
	if _, err := db.GetEggyFlowRecording(a, "r1"); !errors.Is(err, ports.ErrEggyFlowNotFound) {
		t.Fatalf("after delete err = %v", err)
	}
}

func TestEggyFlowStaleRecordingQuery(t *testing.T) {
	db, err := Open(filepath.Join(t.TempDir(), "eggy.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	old := time.Date(2026, 12, 17, 9, 0, 0, 0, time.UTC)
	ctx := as("a")
	if err := db.CreateEggyFlowRecording(ctx, flowRecording("old", "a", ports.EggyFlowStatusRecording, old)); err != nil {
		t.Fatal(err)
	}
	if err := db.CreateEggyFlowRecording(ctx, flowRecording("new", "a", ports.EggyFlowStatusRecording, old.Add(time.Hour))); err != nil {
		t.Fatal(err)
	}
	stale, err := db.StaleEggyFlowRecordings(context.Background(), old.Add(time.Minute))
	if err != nil || len(stale) != 1 || stale[0].ID != "old" {
		t.Fatalf("stale = %+v err=%v", stale, err)
	}
}

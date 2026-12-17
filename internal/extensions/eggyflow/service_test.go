package eggyflow

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nigelteosw/eggy/internal/ports"
	sqlitestore "github.com/nigelteosw/eggy/internal/storage/sqlite"
)

type fakeSplitter struct{ available bool }

func (f fakeSplitter) Available() bool { return f.available }
func (f fakeSplitter) Split(_ context.Context, _ string, outDir string, _ int) ([]AudioPart, error) {
	if err := os.MkdirAll(outDir, 0o700); err != nil {
		return nil, err
	}
	if err := os.WriteFile(filepath.Join(outDir, "part-0000.wav"), []byte("wav0"), 0o600); err != nil {
		return nil, err
	}
	if err := os.WriteFile(filepath.Join(outDir, "part-0001.wav"), []byte("wav1"), 0o600); err != nil {
		return nil, err
	}
	return []AudioPart{{Index: 0, StartMS: 0, EndMS: 120000}, {Index: 1, StartMS: 120000, EndMS: 240000}}, nil
}

type fakeTranscriber struct {
	err      error
	requests []ports.SpeechToTextRequest
	calls    int
}

func (f *fakeTranscriber) Transcribe(_ context.Context, req ports.SpeechToTextRequest) (ports.SpeechToTextResult, error) {
	f.calls++
	f.requests = append(f.requests, req)
	if f.err != nil {
		return ports.SpeechToTextResult{}, f.err
	}
	if f.calls == 1 {
		return ports.SpeechToTextResult{
			Text: "Hello. Hi.", Language: "en", Duration: 120, UsageSeconds: 120, UsageCost: 0.1,
			Segments: []ports.SpeechToTextSegment{
				{StartMS: 0, EndMS: 1000, Speaker: 0, Text: "Hello"},
				{StartMS: 1000, EndMS: 2000, Speaker: 1, Text: "Hi"},
			},
		}, nil
	}
	return ports.SpeechToTextResult{
		Text: "Welcome back.", Language: "en", Duration: 118, UsageSeconds: 118, UsageCost: 0.12,
		Segments: []ports.SpeechToTextSegment{{StartMS: 500, EndMS: 1500, Speaker: 0, Text: "Welcome back"}},
	}, nil
}

type fakeCompleter struct {
	prompts []string
	err     error
}

func (f *fakeCompleter) Complete(_ context.Context, system, prompt string) (string, string, float64, error) {
	if f.err != nil {
		return "", "", 0, f.err
	}
	f.prompts = append(f.prompts, system+"\n"+prompt)
	return "# Notes\nSummary body", "text-model", 0.05, nil
}

type fixture struct {
	svc         *Service
	store       *sqlitestore.Store
	dir         string
	transcriber *fakeTranscriber
	splitter    fakeSplitter
	completer   *fakeCompleter
}

func newFixture(t *testing.T) fixture {
	t.Helper()
	store, err := sqlitestore.Open(filepath.Join(t.TempDir(), "eggy.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	dir := t.TempDir()
	transcriber := &fakeTranscriber{}
	completer := &fakeCompleter{}
	splitter := fakeSplitter{available: true}
	svc, err := New(Options{
		Store: store, Transcriber: transcriber, Splitter: splitter, Completer: completer,
		Dir:      func(accountID string) (string, error) { return filepath.Join(dir, accountID), nil },
		Provider: "openrouter", Model: "openai/gpt-4o-transcribe-diarize", Language: "en",
	})
	if err != nil {
		t.Fatal(err)
	}
	return fixture{svc: svc, store: store, dir: dir, transcriber: transcriber, splitter: splitter, completer: completer}
}

func accountCtx(account string) context.Context {
	return ports.WithPrincipal(context.Background(), ports.Principal{AccountID: account})
}

func TestRecordingIsSavedContinuouslyTranscribedAndRetainsAudio(t *testing.T) {
	f := newFixture(t)
	ctx := accountCtx("a")
	rec, err := f.svc.CreateRecording(ctx, "Lecture 1", "chemistry context", "lecture", "")
	if err != nil {
		t.Fatal(err)
	}
	if rec.Status != ports.EggyFlowStateDraft || rec.Model != "openai/gpt-4o-transcribe-diarize" || rec.Language != "en" {
		t.Fatalf("created = %+v", rec)
	}
	if _, err := f.svc.UploadCapturePart(ctx, rec.ID, 0, "audio/webm;codecs=opus", []byte("AA")); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.UploadCapturePart(ctx, rec.ID, 1, "audio/webm;codecs=opus", []byte("BB")); err != nil {
		t.Fatal(err)
	}
	// Identical retry is idempotent, different bytes conflict, other account is absent.
	if _, err := f.svc.UploadCapturePart(ctx, rec.ID, 0, "audio/webm", []byte("AA")); err != nil {
		t.Fatalf("idempotent retry: %v", err)
	}
	if _, err := f.svc.UploadCapturePart(ctx, rec.ID, 0, "audio/webm", []byte("XX")); !errors.Is(err, ports.ErrEggyFlowConflict) {
		t.Fatalf("conflict err = %v", err)
	}
	if _, err := f.svc.GetRecording(accountCtx("b"), rec.ID); !errors.Is(err, ports.ErrEggyFlowNotFound) {
		t.Fatalf("other account get err = %v", err)
	}
	finished, err := f.svc.Finish(ctx, rec.ID)
	if err != nil {
		t.Fatal(err)
	}
	if finished.Status != ports.EggyFlowStateQueued || finished.AudioBytes != 4 || finished.AudioMIME != "audio/webm" {
		t.Fatalf("finished = %+v", finished)
	}
	audioPath := filepath.Join(f.dir, "a", rec.ID, "recording.webm")
	if data, err := os.ReadFile(audioPath); err != nil || string(data) != "AABB" {
		t.Fatalf("saved audio = %q err=%v", data, err)
	}

	f.svc.process(ctx)
	detail, err := f.svc.Detail(ctx, rec.ID)
	if err != nil {
		t.Fatal(err)
	}
	if detail.Recording.Status != ports.EggyFlowStateReady || detail.Recording.Error != "" {
		t.Fatalf("recording = %+v", detail.Recording)
	}
	if len(detail.Segments) != 3 || detail.Segments[0].Speaker != "Speaker 1 (part 1)" || detail.Segments[2].Speaker != "Speaker 1 (part 2)" {
		t.Fatalf("segments = %+v", detail.Segments)
	}
	if detail.Segments[1].StartMS != 1000 || detail.Segments[2].StartMS != 120500 {
		t.Fatalf("merged timestamps = %+v", detail.Segments)
	}
	if detail.Summary == nil || !strings.Contains(detail.Summary.Body, "Summary body") || detail.Summary.ModelAlias != "text-model" {
		t.Fatalf("summary = %+v", detail.Summary)
	}
	if !detail.AudioAvailable || detail.TotalCostUSD < 0.26 {
		t.Fatalf("detail audio=%v cost=%v", detail.AudioAvailable, detail.TotalCostUSD)
	}
	if data, err := os.ReadFile(audioPath); err != nil || string(data) != "AABB" {
		t.Fatalf("original audio was not retained: %q err=%v", data, err)
	}
	if f.transcriber.calls != 2 || !f.transcriber.requests[0].Diarize || f.transcriber.requests[0].Language != "en" || f.transcriber.requests[1].Prompt == "" {
		t.Fatalf("transcriber requests = %+v", f.transcriber.requests)
	}
	if _, err := os.Stat(filepath.Join(f.dir, "a", rec.ID, "transcribe")); err == nil {
		if entries, _ := os.ReadDir(filepath.Join(f.dir, "a", rec.ID, "transcribe")); len(entries) != 0 {
			t.Fatalf("temporary transcription files remain: %v", entries)
		}
	}

	// Prep artifact.
	prep, err := f.svc.GeneratePrep(ctx, rec.ID)
	if err != nil || prep.Kind != "prep" || len(f.completer.prompts) == 0 {
		t.Fatalf("prep = %+v err=%v", prep, err)
	}

	// Speaker rename/merge is stored and reflected in the transcript; summary
	// regeneration uses the new names in its prompt.
	speakers, _ := f.store.ListEggyFlowSpeakers(ctx, rec.ID)
	for i := range speakers {
		speakers[i].DisplayName = "Lecturer"
		speakers[i].CanonicalID = "lecturer"
	}
	if err := f.svc.UpdateSpeakers(ctx, rec.ID, speakers); err != nil {
		t.Fatal(err)
	}
	detail, _ = f.svc.Detail(ctx, rec.ID)
	if detail.Segments[0].Speaker != "Lecturer" || detail.Segments[1].Speaker != "Lecturer" {
		t.Fatalf("renamed segments = %+v", detail.Segments)
	}
	f.completer.prompts = nil
	queued, err := f.svc.QueueSummary(ctx, rec.ID)
	if err != nil {
		t.Fatal(err)
	}
	if queued.Status != ports.EggyFlowStateQueued || len(f.completer.prompts) != 0 {
		t.Fatalf("queued summary = %+v prompts=%d (must not run in the request)", queued, len(f.completer.prompts))
	}
	f.svc.process(ctx)
	if again, _ := f.svc.Detail(ctx, rec.ID); again.Recording.Status != ports.EggyFlowStateReady || f.transcriber.calls != 2 {
		t.Fatalf("after summary: status=%s transcriber calls=%d", again.Recording.Status, f.transcriber.calls)
	}
	if len(f.completer.prompts) != 1 || !strings.Contains(f.completer.prompts[0], "[02:00] Lecturer: Welcome back") {
		t.Fatalf("summary prompt = %q", f.completer.prompts)
	}

	// Deleting removes the saved audio and rows.
	if _, err := f.svc.DeleteRecording(ctx, rec.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(f.dir, "a", rec.ID)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("recording dir after delete err = %v", err)
	}
	if _, err := f.svc.Detail(ctx, rec.ID); !errors.Is(err, ports.ErrEggyFlowNotFound) {
		t.Fatalf("detail after delete err = %v", err)
	}
}

func TestInterruptedRecordingIsFinalizedAndTranscribedAutomatically(t *testing.T) {
	f := newFixture(t)
	ctx := accountCtx("a")
	rec, err := f.svc.CreateRecording(ctx, "Lecture interrupted", "", "lecture", "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.UploadCapturePart(ctx, rec.ID, 0, "audio/ogg;codecs=opus", []byte("part")); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-10 * time.Minute)
	if _, err := f.store.UpdateEggyFlowRecording(ctx, rec.ID, func(r *ports.EggyFlowRecording) error {
		r.HeartbeatAt = old
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	f.svc.process(ctx)
	detail, err := f.svc.Detail(ctx, rec.ID)
	if err != nil {
		t.Fatal(err)
	}
	if detail.Recording.Status != ports.EggyFlowStateReady || !detail.AudioAvailable || len(detail.Segments) == 0 {
		t.Fatalf("interrupted recording detail = %+v", detail)
	}
}

func TestFailedTranscriptionKeepsAudioAndCanRetry(t *testing.T) {
	f := newFixture(t)
	ctx := accountCtx("a")
	rec, _ := f.svc.CreateRecording(ctx, "Retry me", "", "meeting", "")
	_, _ = f.svc.UploadCapturePart(ctx, rec.ID, 0, "audio/mp4", []byte("audio"))
	if _, err := f.svc.Finish(ctx, rec.ID); err != nil {
		t.Fatal(err)
	}
	f.transcriber.err = errors.New("provider unavailable")
	f.svc.process(ctx)
	detail, _ := f.svc.Detail(ctx, rec.ID)
	if detail.Recording.Status != ports.EggyFlowStateFailed || !strings.Contains(detail.Recording.Error, "provider unavailable") || !detail.AudioAvailable {
		t.Fatalf("failed detail = %+v", detail)
	}
	f.transcriber.err = nil
	if _, err := f.svc.RetryTranscription(ctx, rec.ID); err != nil {
		t.Fatal(err)
	}
	f.svc.process(ctx)
	detail, _ = f.svc.Detail(ctx, rec.ID)
	if detail.Recording.Status != ports.EggyFlowStateReady || len(detail.Segments) == 0 {
		t.Fatalf("retried detail = %+v", detail)
	}
}

func TestMissingFFmpegStillSavesAudioAndReportsUnavailable(t *testing.T) {
	f := newFixture(t)
	// Build a second service sharing the store but without a splitter.
	svc, err := New(Options{
		Store: f.store, Transcriber: f.transcriber, Splitter: fakeSplitter{available: false}, Completer: f.completer,
		Dir:      func(accountID string) (string, error) { return filepath.Join(f.dir, accountID), nil },
		Provider: "openrouter", Model: "m",
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx := accountCtx("a")
	rec, _ := svc.CreateRecording(ctx, "No ffmpeg", "", "lecture", "")
	_, _ = svc.UploadCapturePart(ctx, rec.ID, 0, "audio/webm", []byte("saved audio"))
	if _, err := svc.Finish(ctx, rec.ID); err != nil {
		t.Fatal(err)
	}
	svc.process(ctx)
	detail, _ := svc.Detail(ctx, rec.ID)
	if detail.Recording.Status != ports.EggyFlowStateFailed || !strings.Contains(detail.Recording.Error, "ffmpeg") || !detail.AudioAvailable {
		t.Fatalf("missing ffmpeg detail = %+v", detail)
	}
}

func TestSummaryFailureLeavesTranscriptReady(t *testing.T) {
	f := newFixture(t)
	f.completer.err = errors.New("summary model down")
	ctx := accountCtx("a")
	rec, _ := f.svc.CreateRecording(ctx, "Summary down", "", "study", "")
	_, _ = f.svc.UploadCapturePart(ctx, rec.ID, 0, "audio/webm", []byte("audio"))
	_, _ = f.svc.Finish(ctx, rec.ID)
	f.svc.process(ctx)
	detail, _ := f.svc.Detail(ctx, rec.ID)
	if detail.Recording.Status != ports.EggyFlowStateReady || detail.Recording.SummaryError != "summary model down" || len(detail.Segments) == 0 || detail.Summary != nil {
		t.Fatalf("summary failure detail = %+v", detail)
	}
}

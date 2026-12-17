// Package eggyflow is Eggy's bot-free meeting/lecture transcription extension:
// continuous browser capture saved durably as one recording, batch
// transcription through a narrow speech-to-text port, speaker mapping, and
// optional prep/summary notes. It is constructed only when eggyflow.enabled is
// set; disabled it registers no route, starts no worker and reads no store.
package eggyflow

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"mime"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/nigelteosw/eggy/internal/ports"
)

const (
	maxTitleRunes   = 200
	maxContextRunes = 4000
	maxCaptureBytes = 16 << 20
	// captureStaleAfter is how long a recording may go without a heartbeat
	// before the worker finalizes what it has and queues transcription.
	captureStaleAfter  = 5 * time.Minute
	defaultPartSeconds = 120
)

// Completer is the tool-less model call used for prep and summary notes.
type Completer interface {
	Complete(ctx context.Context, system, prompt string) (text string, modelAlias string, costUSD float64, err error)
}

// AudioPart is one internal transcription split produced from the saved
// recording. Files are written under outDir as part-%04d.wav.
type AudioPart struct {
	Index   int
	StartMS int64
	EndMS   int64
}

// Splitter splits one saved recording into provider-sized audio parts. The
// command implementation uses ffmpeg; tests inject a fake.
type Splitter interface {
	Available() bool
	Split(ctx context.Context, inputPath, outDir string, seconds int) ([]AudioPart, error)
}

// Options configures a Service. Bootstrap supplies the provider, model and
// account directory resolver; the extension never reads config or env itself.
type Options struct {
	Store       ports.EggyFlowStore
	Transcriber ports.SpeechToText
	Splitter    Splitter
	Completer   Completer
	Dir         func(accountID string) (string, error)
	Provider    string
	Model       string
	Language    string
	Now         func() time.Time
	NewID       func() string
	Logger      *slog.Logger
	PartSeconds int
}

// Service is the one write path for EggyFlow recordings, capture parts,
// transcripts, speakers and artifacts.
type Service struct {
	opts Options
	wake chan struct{}
}

// New validates the options up front so a missing collaborator fails at
// startup rather than on the owner's first recording.
func New(opts Options) (*Service, error) {
	if opts.Store == nil {
		return nil, errors.New("eggyflow: store is required")
	}
	if opts.Dir == nil {
		return nil, errors.New("eggyflow: account directory resolver is required")
	}
	if strings.TrimSpace(opts.Model) == "" {
		return nil, errors.New("eggyflow: speech model is required")
	}
	if opts.Now == nil {
		opts.Now = time.Now
	}
	if opts.NewID == nil {
		opts.NewID = randomID
	}
	if opts.Logger == nil {
		opts.Logger = slog.Default()
	}
	if opts.PartSeconds <= 0 {
		opts.PartSeconds = defaultPartSeconds
	}
	return &Service{opts: opts, wake: make(chan struct{}, 1)}, nil
}

func randomID() string {
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		panic(fmt.Sprintf("eggyflow: random bytes: %v", err))
	}
	return hex.EncodeToString(raw[:])
}

func invalid(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ports.ErrEggyFlowInvalid, fmt.Sprintf(format, args...))
}

var (
	recordingIDPattern  = regexp.MustCompile(`^[a-f0-9]{32}$`)
	canonicalPattern    = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9 _.-]{0,63}$`)
	languageCodePattern = regexp.MustCompile(`^[a-z]{2,3}$`)
)

func cleanText(field, value string, limit int, required bool) (string, error) {
	value = strings.TrimSpace(value)
	if required && value == "" {
		return "", invalid("%s is required", field)
	}
	if len([]rune(value)) > limit {
		return "", invalid("%s is longer than %d characters", field, limit)
	}
	return value, nil
}

func canonicalTemplate(value string) (string, error) {
	value = strings.ToLower(strings.TrimSpace(value))
	if value == "" {
		value = "lecture"
	}
	switch value {
	case "lecture", "meeting", "study":
		return value, nil
	default:
		return "", invalid("template %q must be lecture, meeting or study", value)
	}
}

// canonicalMediaType maps what MediaRecorder reports onto the three formats
// EggyFlow stores and sends to the speech provider.
func canonicalMediaType(value string) (string, error) {
	mediaType, _, err := mime.ParseMediaType(strings.TrimSpace(value))
	if err != nil {
		return "", invalid("audio type %q is not valid", value)
	}
	switch mediaType {
	case "audio/webm":
		return "audio/webm", nil
	case "audio/ogg":
		return "audio/ogg", nil
	case "audio/mp4", "audio/m4a":
		return "audio/mp4", nil
	default:
		return "", invalid("audio type %q is not supported; send webm, ogg or mp4 audio", mediaType)
	}
}

func extensionForMIME(mediaType string) string {
	switch mediaType {
	case "audio/ogg":
		return "ogg"
	case "audio/mp4":
		return "m4a"
	default:
		return "webm"
	}
}

func formatForMIME(mediaType string) string {
	switch mediaType {
	case "audio/ogg":
		return "ogg"
	case "audio/mp4":
		return "m4a"
	default:
		return "webm"
	}
}

func (s *Service) principal(ctx context.Context) (ports.Principal, error) {
	return ports.PrincipalFromContext(ctx)
}

func (s *Service) accountDir(ctx context.Context) (string, error) {
	principal, err := s.principal(ctx)
	if err != nil {
		return "", err
	}
	return s.opts.Dir(principal.AccountID)
}

func (s *Service) recordingDir(ctx context.Context, recordingID string) (string, error) {
	if !recordingIDPattern.MatchString(recordingID) {
		return "", ports.ErrEggyFlowNotFound
	}
	base, err := s.accountDir(ctx)
	if err != nil {
		return "", err
	}
	return filepath.Join(base, recordingID), nil
}

func (s *Service) audioPath(ctx context.Context, rec ports.EggyFlowRecording) (string, error) {
	dir, err := s.recordingDir(ctx, rec.ID)
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "recording."+extensionForMIME(rec.AudioMIME)), nil
}

func capturePartPath(dir string, seq int) string {
	return filepath.Join(dir, "capture", fmt.Sprintf("%06d.part", seq))
}

func transcriptionPartPath(dir string, index int) string {
	return filepath.Join(dir, "transcribe", fmt.Sprintf("part-%04d.wav", index))
}

func writeAtomic(path string, data []byte, mode os.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".tmp-*")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	defer os.Remove(tmpPath)
	if err := tmp.Chmod(mode); err != nil {
		tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmpPath, path)
}

// CreateRecording starts a draft. No audio dir is created until the first
// capture part arrives.
func (s *Service) CreateRecording(ctx context.Context, title, contextText, template, language string) (ports.EggyFlowRecording, error) {
	if _, err := s.principal(ctx); err != nil {
		return ports.EggyFlowRecording{}, err
	}
	title, err := cleanText("title", title, maxTitleRunes, true)
	if err != nil {
		return ports.EggyFlowRecording{}, err
	}
	contextText, err = cleanText("context", contextText, maxContextRunes, false)
	if err != nil {
		return ports.EggyFlowRecording{}, err
	}
	tmpl, err := canonicalTemplate(template)
	if err != nil {
		return ports.EggyFlowRecording{}, err
	}
	lang := strings.ToLower(strings.TrimSpace(language))
	if lang == "" {
		lang = s.opts.Language
	}
	if lang != "" && !languageCodePattern.MatchString(lang) {
		return ports.EggyFlowRecording{}, invalid("language %q must be a 2-3 letter code", language)
	}
	now := s.opts.Now()
	rec := ports.EggyFlowRecording{
		ID: s.opts.NewID(), Title: title, Context: contextText, Template: tmpl, Language: lang,
		Provider: s.opts.Provider, Model: s.opts.Model, Status: ports.EggyFlowStateDraft,
		CreatedAt: now, UpdatedAt: now,
	}
	if err := s.opts.Store.CreateEggyFlowRecording(ctx, rec); err != nil {
		return ports.EggyFlowRecording{}, err
	}
	return rec, nil
}

func (s *Service) GetRecording(ctx context.Context, id string) (ports.EggyFlowRecording, error) {
	return s.opts.Store.GetEggyFlowRecording(ctx, id)
}

func (s *Service) ListRecordings(ctx context.Context) ([]ports.EggyFlowRecording, error) {
	return s.opts.Store.ListEggyFlowRecordings(ctx)
}

// PatchRecording changes metadata fields the owner can edit on a recording.
func (s *Service) PatchRecording(ctx context.Context, id string, title, contextText, template *string) (ports.EggyFlowRecording, error) {
	return s.opts.Store.UpdateEggyFlowRecording(ctx, id, func(rec *ports.EggyFlowRecording) error {
		if title != nil {
			clean, err := cleanText("title", *title, maxTitleRunes, true)
			if err != nil {
				return err
			}
			rec.Title = clean
		}
		if contextText != nil {
			clean, err := cleanText("context", *contextText, maxContextRunes, false)
			if err != nil {
				return err
			}
			rec.Context = clean
		}
		if template != nil {
			clean, err := canonicalTemplate(*template)
			if err != nil {
				return err
			}
			rec.Template = clean
		}
		rec.UpdatedAt = s.opts.Now()
		return nil
	})
}

// DeleteRecording removes the recording, its rows and its saved audio.
func (s *Service) DeleteRecording(ctx context.Context, id string) (ports.EggyFlowRecording, error) {
	dir, err := s.recordingDir(ctx, id)
	if err != nil {
		return ports.EggyFlowRecording{}, err
	}
	rec, err := s.opts.Store.DeleteEggyFlowRecording(ctx, id)
	if err != nil {
		return ports.EggyFlowRecording{}, err
	}
	if err := os.RemoveAll(dir); err != nil {
		s.opts.Logger.Warn("eggyflow: could not remove recording directory", "recording", id, "error", err)
	}
	return rec, nil
}

// UploadCapturePart stores one slice of an in-progress recording. It is
// idempotent for identical bytes at the same sequence and refuses different
// bytes at a sequence already stored.
func (s *Service) UploadCapturePart(ctx context.Context, recordingID string, seq int, mediaType string, data []byte) (ports.EggyFlowRecording, error) {
	if seq < 0 || seq > 1_000_000 {
		return ports.EggyFlowRecording{}, invalid("capture sequence is out of range")
	}
	if len(data) == 0 {
		return ports.EggyFlowRecording{}, invalid("capture part is empty")
	}
	if len(data) > maxCaptureBytes {
		return ports.EggyFlowRecording{}, invalid("capture part exceeds %d bytes", maxCaptureBytes)
	}
	canonical, err := canonicalMediaType(mediaType)
	if err != nil {
		return ports.EggyFlowRecording{}, err
	}
	rec, err := s.opts.Store.GetEggyFlowRecording(ctx, recordingID)
	if err != nil {
		return ports.EggyFlowRecording{}, err
	}
	switch rec.Status {
	case ports.EggyFlowStateDraft, ports.EggyFlowStatusRecording, ports.EggyFlowStateInterrupted:
	case ports.EggyFlowStateQueued, ports.EggyFlowStateTranscribing, ports.EggyFlowStateFinalizing:
		return ports.EggyFlowRecording{}, invalid("recording is already finished")
	default:
		return ports.EggyFlowRecording{}, invalid("recording cannot accept more audio in state %s", rec.Status)
	}
	if rec.AudioMIME != "" && rec.AudioMIME != canonical {
		return ports.EggyFlowRecording{}, invalid("recording audio type cannot change from %s to %s", rec.AudioMIME, canonical)
	}
	dir, err := s.recordingDir(ctx, recordingID)
	if err != nil {
		return ports.EggyFlowRecording{}, err
	}
	captureDir := filepath.Join(dir, "capture")
	if err := os.MkdirAll(captureDir, 0o700); err != nil {
		return ports.EggyFlowRecording{}, err
	}
	tmp, err := os.CreateTemp(captureDir, ".part-*")
	if err != nil {
		return ports.EggyFlowRecording{}, err
	}
	tmpPath := tmp.Name()
	defer os.Remove(tmpPath)
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return ports.EggyFlowRecording{}, err
	}
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return ports.EggyFlowRecording{}, err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return ports.EggyFlowRecording{}, err
	}
	if err := tmp.Close(); err != nil {
		return ports.EggyFlowRecording{}, err
	}
	sum := sha256.Sum256(data)
	now := s.opts.Now()
	part := ports.EggyFlowCapturePart{RecordingID: recordingID, Seq: seq, Bytes: int64(len(data)), SHA256: hex.EncodeToString(sum[:]), ReceivedAt: now}
	if err := s.opts.Store.PutEggyFlowCapturePart(ctx, part); err != nil {
		return ports.EggyFlowRecording{}, err
	}
	final := capturePartPath(dir, seq)
	if err := os.Rename(tmpPath, final); err != nil {
		return ports.EggyFlowRecording{}, err
	}
	updated, err := s.opts.Store.UpdateEggyFlowRecording(ctx, recordingID, func(r *ports.EggyFlowRecording) error {
		if r.AudioMIME == "" {
			r.AudioMIME = canonical
		}
		if r.Status == ports.EggyFlowStateDraft || r.Status == ports.EggyFlowStateInterrupted {
			r.Status = ports.EggyFlowStatusRecording
		}
		r.HeartbeatAt = now
		r.UpdatedAt = now
		return nil
	})
	if err != nil {
		return ports.EggyFlowRecording{}, err
	}
	return updated, nil
}

// Heartbeat records that the browser is still recording, so the stale-recording
// recovery does not finalize it early.
func (s *Service) Heartbeat(ctx context.Context, id string) error {
	rec, err := s.opts.Store.GetEggyFlowRecording(ctx, id)
	if err != nil {
		return err
	}
	if rec.Status != ports.EggyFlowStatusRecording && rec.Status != ports.EggyFlowStateDraft {
		return invalid("recording is not active")
	}
	return s.opts.Store.TouchEggyFlowHeartbeat(ctx, id, s.opts.Now())
}

// Finish finalizes the concatenated saved recording and queues batch
// transcription.
func (s *Service) Finish(ctx context.Context, id string) (ports.EggyFlowRecording, error) {
	rec, err := s.opts.Store.GetEggyFlowRecording(ctx, id)
	if err != nil {
		return ports.EggyFlowRecording{}, err
	}
	switch rec.Status {
	case ports.EggyFlowStateQueued, ports.EggyFlowStateTranscribing, ports.EggyFlowStateSummarizing, ports.EggyFlowStateReady:
		return rec, nil
	case ports.EggyFlowStateDraft, ports.EggyFlowStatusRecording, ports.EggyFlowStateInterrupted:
	default:
		return ports.EggyFlowRecording{}, invalid("recording cannot be finished in state %s", rec.Status)
	}
	return s.finalize(ctx, rec)
}

func (s *Service) finalize(ctx context.Context, rec ports.EggyFlowRecording) (ports.EggyFlowRecording, error) {
	parts, err := s.opts.Store.ListEggyFlowCaptureParts(ctx, rec.ID)
	if err != nil {
		return ports.EggyFlowRecording{}, err
	}
	if len(parts) == 0 {
		return ports.EggyFlowRecording{}, invalid("no audio was uploaded for this recording")
	}
	for i, part := range parts {
		if part.Seq != i {
			return ports.EggyFlowRecording{}, invalid("capture parts are not contiguous: expected part %d, found %d", i, part.Seq)
		}
	}
	dir, err := s.recordingDir(ctx, rec.ID)
	if err != nil {
		return ports.EggyFlowRecording{}, err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return ports.EggyFlowRecording{}, err
	}
	mediaType := rec.AudioMIME
	if mediaType == "" {
		return ports.EggyFlowRecording{}, invalid("recording has no audio type")
	}
	audioPath := filepath.Join(dir, "recording."+extensionForMIME(mediaType))
	tmp, err := os.CreateTemp(dir, ".recording-*")
	if err != nil {
		return ports.EggyFlowRecording{}, err
	}
	tmpPath := tmp.Name()
	defer os.Remove(tmpPath)
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return ports.EggyFlowRecording{}, err
	}
	var total int64
	for _, part := range parts {
		f, err := os.Open(capturePartPath(dir, part.Seq))
		if err != nil {
			tmp.Close()
			return ports.EggyFlowRecording{}, fmt.Errorf("open capture part %d: %w", part.Seq, err)
		}
		n, copyErr := io.Copy(tmp, f)
		closeErr := f.Close()
		if copyErr != nil {
			tmp.Close()
			return ports.EggyFlowRecording{}, copyErr
		}
		if closeErr != nil {
			tmp.Close()
			return ports.EggyFlowRecording{}, closeErr
		}
		if n != part.Bytes {
			tmp.Close()
			return ports.EggyFlowRecording{}, fmt.Errorf("capture part %d size changed: got %d want %d", part.Seq, n, part.Bytes)
		}
		total += n
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return ports.EggyFlowRecording{}, err
	}
	if err := tmp.Close(); err != nil {
		return ports.EggyFlowRecording{}, err
	}
	if err := os.Rename(tmpPath, audioPath); err != nil {
		return ports.EggyFlowRecording{}, err
	}
	// Remove capture part files only after the saved recording is durable.
	for _, part := range parts {
		_ = os.Remove(capturePartPath(dir, part.Seq))
	}
	_ = os.RemoveAll(filepath.Join(dir, "capture"))
	if err := s.opts.Store.DeleteEggyFlowCaptureParts(ctx, rec.ID); err != nil {
		return ports.EggyFlowRecording{}, err
	}
	now := s.opts.Now()
	updated, err := s.opts.Store.UpdateEggyFlowRecording(ctx, rec.ID, func(r *ports.EggyFlowRecording) error {
		r.Status = ports.EggyFlowStateQueued
		r.AudioMIME = mediaType
		r.AudioBytes = total
		r.Error = ""
		r.SummaryError = ""
		r.UpdatedAt = now
		return nil
	})
	if err != nil {
		return ports.EggyFlowRecording{}, err
	}
	s.Wake()
	return updated, nil
}

// RetryTranscription requeues a failed recording or finalizes an interrupted
// one without changing its saved audio.
func (s *Service) RetryTranscription(ctx context.Context, id string) (ports.EggyFlowRecording, error) {
	rec, err := s.opts.Store.GetEggyFlowRecording(ctx, id)
	if err != nil {
		return ports.EggyFlowRecording{}, err
	}
	if rec.Status == ports.EggyFlowStateInterrupted || rec.Status == ports.EggyFlowStatusRecording || rec.Status == ports.EggyFlowStateDraft {
		return s.Finish(ctx, id)
	}
	if rec.Status != ports.EggyFlowStateFailed && rec.Status != ports.EggyFlowStateQueued && rec.Status != ports.EggyFlowStateReady {
		return ports.EggyFlowRecording{}, invalid("recording cannot be retried in state %s", rec.Status)
	}
	if rec.AudioBytes == 0 {
		return ports.EggyFlowRecording{}, invalid("recording has no saved audio to transcribe")
	}
	parts, err := s.opts.Store.ListEggyFlowTranscriptionParts(ctx, id)
	if err != nil {
		return ports.EggyFlowRecording{}, err
	}
	for _, part := range parts {
		if part.State == ports.EggyFlowPartDone {
			continue
		}
		part.State = ports.EggyFlowPartPending
		part.Error = ""
		if err := s.opts.Store.UpdateEggyFlowTranscriptionPart(ctx, part); err != nil {
			return ports.EggyFlowRecording{}, err
		}
	}
	now := s.opts.Now()
	updated, err := s.opts.Store.UpdateEggyFlowRecording(ctx, id, func(r *ports.EggyFlowRecording) error {
		r.Status = ports.EggyFlowStateQueued
		r.Error = ""
		r.UpdatedAt = now
		return nil
	})
	if err != nil {
		return ports.EggyFlowRecording{}, err
	}
	s.Wake()
	return updated, nil
}

// UpdateSpeakers replaces the owner's speaker mapping for a recording.
func (s *Service) UpdateSpeakers(ctx context.Context, recordingID string, speakers []ports.EggyFlowSpeaker) error {
	if _, err := s.opts.Store.GetEggyFlowRecording(ctx, recordingID); err != nil {
		return err
	}
	seen := map[[2]int]bool{}
	cleaned := make([]ports.EggyFlowSpeaker, 0, len(speakers))
	for _, speaker := range speakers {
		if speaker.PartIndex < 0 || speaker.LocalSpeaker < 0 {
			return invalid("speaker part and local index must not be negative")
		}
		key := [2]int{speaker.PartIndex, speaker.LocalSpeaker}
		if seen[key] {
			return invalid("speaker mapping repeated for part %d speaker %d", speaker.PartIndex, speaker.LocalSpeaker)
		}
		seen[key] = true
		canonical := strings.TrimSpace(speaker.CanonicalID)
		if !canonicalPattern.MatchString(canonical) {
			return invalid("speaker id %q is invalid", speaker.CanonicalID)
		}
		display, err := cleanText("speaker name", speaker.DisplayName, 80, true)
		if err != nil {
			return err
		}
		speaker.RecordingID = recordingID
		speaker.CanonicalID, speaker.DisplayName = canonical, display
		cleaned = append(cleaned, speaker)
	}
	return s.opts.Store.ReplaceEggyFlowSpeakers(ctx, recordingID, cleaned)
}

// Detail returns the recording, its transcript, speakers and artifacts for the
// panel, with audio availability and total provider cost.
func (s *Service) Detail(ctx context.Context, id string) (ports.EggyFlowDetail, error) {
	rec, err := s.opts.Store.GetEggyFlowRecording(ctx, id)
	if err != nil {
		return ports.EggyFlowDetail{}, err
	}
	parts, err := s.opts.Store.ListEggyFlowTranscriptionParts(ctx, id)
	if err != nil {
		return ports.EggyFlowDetail{}, err
	}
	speakers, err := s.opts.Store.ListEggyFlowSpeakers(ctx, id)
	if err != nil {
		return ports.EggyFlowDetail{}, err
	}
	detail := ports.EggyFlowDetail{Recording: rec, Parts: parts, Speakers: speakers}
	detail.Segments = mergeSegments(parts, speakers)
	for _, part := range parts {
		detail.TotalCostUSD += part.UsageCost
	}
	if prep, ok, err := s.opts.Store.GetEggyFlowArtifact(ctx, id, "prep"); err != nil {
		return ports.EggyFlowDetail{}, err
	} else if ok {
		detail.Prep = &prep
	}
	if summary, ok, err := s.opts.Store.GetEggyFlowArtifact(ctx, id, "summary"); err != nil {
		return ports.EggyFlowDetail{}, err
	} else if ok {
		detail.Summary = &summary
		detail.TotalCostUSD += summary.CostUSD
	}
	if rec.AudioBytes > 0 {
		if path, err := s.audioPath(ctx, rec); err == nil {
			if _, statErr := os.Stat(path); statErr == nil {
				detail.AudioAvailable = true
			}
		}
	}
	return detail, nil
}

func mergeSegments(parts []ports.EggyFlowTranscriptionPart, speakers []ports.EggyFlowSpeaker) []ports.EggyFlowMergedSegment {
	names := map[[2]int]string{}
	for _, sp := range speakers {
		names[[2]int{sp.PartIndex, sp.LocalSpeaker}] = sp.DisplayName
	}
	var out []ports.EggyFlowMergedSegment
	for _, part := range parts {
		if part.State != ports.EggyFlowPartDone {
			continue
		}
		for _, seg := range part.Segments {
			speaker := ""
			if seg.Speaker >= 0 {
				speaker = names[[2]int{part.Index, seg.Speaker}]
				if speaker == "" {
					speaker = fmt.Sprintf("Speaker %d (part %d)", seg.Speaker+1, part.Index+1)
				}
			}
			out = append(out, ports.EggyFlowMergedSegment{
				StartMS: part.StartMS + seg.StartMS, EndMS: part.StartMS + seg.EndMS,
				Speaker: speaker, Text: seg.Text, PartIndex: part.Index,
			})
		}
	}
	return out
}

// AudioFile opens a recording's saved audio for a route only after the calling
// account owns it.
func (s *Service) AudioFile(ctx context.Context, id string) (*os.File, ports.EggyFlowRecording, error) {
	rec, err := s.opts.Store.GetEggyFlowRecording(ctx, id)
	if err != nil {
		return nil, ports.EggyFlowRecording{}, err
	}
	if rec.AudioBytes == 0 {
		return nil, ports.EggyFlowRecording{}, ports.ErrEggyFlowNotFound
	}
	path, err := s.audioPath(ctx, rec)
	if err != nil {
		return nil, ports.EggyFlowRecording{}, err
	}
	file, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, ports.EggyFlowRecording{}, ports.ErrEggyFlowNotFound
	}
	if err != nil {
		return nil, ports.EggyFlowRecording{}, err
	}
	return file, rec, nil
}

// GeneratePrep runs the optional tool-less model call that prepares the owner
// before recording.
func (s *Service) GeneratePrep(ctx context.Context, id string) (ports.EggyFlowArtifact, error) {
	rec, err := s.opts.Store.GetEggyFlowRecording(ctx, id)
	if err != nil {
		return ports.EggyFlowArtifact{}, err
	}
	if s.opts.Completer == nil {
		return ports.EggyFlowArtifact{}, invalid("no text model is available for prep notes")
	}
	system, prompt := prepPrompt(rec)
	body, alias, cost, err := s.opts.Completer.Complete(ctx, system, prompt)
	if err != nil {
		return ports.EggyFlowArtifact{}, err
	}
	artifact := ports.EggyFlowArtifact{RecordingID: id, Kind: "prep", Body: strings.TrimSpace(body), ModelAlias: alias, CostUSD: cost, CreatedAt: s.opts.Now()}
	if err := s.opts.Store.PutEggyFlowArtifact(ctx, artifact); err != nil {
		return ports.EggyFlowArtifact{}, err
	}
	return artifact, nil
}

// GenerateSummary regenerates the post-recording summary from the merged
// transcript.
func (s *Service) GenerateSummary(ctx context.Context, id string) (ports.EggyFlowArtifact, error) {
	rec, err := s.opts.Store.GetEggyFlowRecording(ctx, id)
	if err != nil {
		return ports.EggyFlowArtifact{}, err
	}
	artifact, err := s.generateSummary(ctx, rec)
	if err != nil {
		_, _ = s.opts.Store.UpdateEggyFlowRecording(ctx, id, func(r *ports.EggyFlowRecording) error {
			r.SummaryError = err.Error()
			r.UpdatedAt = s.opts.Now()
			return nil
		})
		return ports.EggyFlowArtifact{}, err
	}
	if _, err := s.opts.Store.UpdateEggyFlowRecording(ctx, id, func(r *ports.EggyFlowRecording) error {
		r.SummaryError = ""
		r.UpdatedAt = s.opts.Now()
		return nil
	}); err != nil {
		return ports.EggyFlowArtifact{}, err
	}
	return artifact, nil
}

func (s *Service) generateSummary(ctx context.Context, rec ports.EggyFlowRecording) (ports.EggyFlowArtifact, error) {
	if s.opts.Completer == nil {
		return ports.EggyFlowArtifact{}, invalid("no text model is available for summaries")
	}
	parts, err := s.opts.Store.ListEggyFlowTranscriptionParts(ctx, rec.ID)
	if err != nil {
		return ports.EggyFlowArtifact{}, err
	}
	speakers, err := s.opts.Store.ListEggyFlowSpeakers(ctx, rec.ID)
	if err != nil {
		return ports.EggyFlowArtifact{}, err
	}
	segments := mergeSegments(parts, speakers)
	if len(segments) == 0 {
		return ports.EggyFlowArtifact{}, invalid("recording has no transcript yet")
	}
	system, prompt := summaryPrompt(rec, segments)
	body, alias, cost, err := s.opts.Completer.Complete(ctx, system, prompt)
	if err != nil {
		return ports.EggyFlowArtifact{}, err
	}
	artifact := ports.EggyFlowArtifact{RecordingID: rec.ID, Kind: "summary", Body: strings.TrimSpace(body), ModelAlias: alias, CostUSD: cost, CreatedAt: s.opts.Now()}
	if err := s.opts.Store.PutEggyFlowArtifact(ctx, artifact); err != nil {
		return ports.EggyFlowArtifact{}, err
	}
	return artifact, nil
}

// Wake nudges the worker without blocking; the bounded channel collapses
// several uploads into one wake.
func (s *Service) Wake() {
	select {
	case s.wake <- struct{}{}:
	default:
	}
}

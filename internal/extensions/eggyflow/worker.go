package eggyflow

import (
	"context"
	"errors"
	"fmt"
	"os"
	"time"

	"github.com/nigelteosw/eggy/internal/ports"
)

const workerTick = 30 * time.Second

// Run is the single EggyFlow worker. It finalizes stale interrupted recordings
// and processes queued recordings one at a time. Durable state is SQLite, so a
// restart resumes in-progress work rather than losing a lecture.
func (s *Service) Run(ctx context.Context) error {
	s.process(ctx)
	ticker := time.NewTicker(workerTick)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-s.wake:
		case <-ticker.C:
		}
		s.process(ctx)
	}
}

func (s *Service) process(ctx context.Context) {
	if ctx.Err() != nil {
		return
	}
	s.finalizeStale(ctx)
	for {
		rec, ok, err := s.opts.Store.NextEggyFlowRecording(ctx)
		if err != nil {
			s.opts.Logger.Error("eggyflow: reading queued recordings", "error", err)
			return
		}
		if !ok || ctx.Err() != nil {
			return
		}
		ownerCtx := ports.WithPrincipal(ctx, ports.Principal{AccountID: rec.AccountID})
		if err := s.processRecording(ownerCtx, rec); err != nil {
			s.opts.Logger.Error("eggyflow: processing recording", "recording", rec.ID, "error", err)
			// processRecording records its own failure; if it failed before a
			// state transition, mark the recording failed so the worker does
			// not pick it forever.
			if current, getErr := s.opts.Store.GetEggyFlowRecording(ownerCtx, rec.ID); getErr == nil {
				if current.Status == ports.EggyFlowStateQueued || current.Status == ports.EggyFlowStateTranscribing || current.Status == ports.EggyFlowStateSummarizing {
					_, _ = s.opts.Store.UpdateEggyFlowRecording(ownerCtx, rec.ID, func(r *ports.EggyFlowRecording) error {
						r.Status = ports.EggyFlowStateFailed
						r.Error = err.Error()
						r.UpdatedAt = s.opts.Now()
						return nil
					})
				}
			}
		}
	}
}

func (s *Service) finalizeStale(ctx context.Context) {
	stale, err := s.opts.Store.StaleEggyFlowRecordings(ctx, s.opts.Now().Add(-captureStaleAfter))
	if err != nil {
		s.opts.Logger.Error("eggyflow: checking stale recordings", "error", err)
		return
	}
	for _, rec := range stale {
		ownerCtx := ports.WithPrincipal(ctx, ports.Principal{AccountID: rec.AccountID})
		interrupted, err := s.opts.Store.UpdateEggyFlowRecording(ownerCtx, rec.ID, func(r *ports.EggyFlowRecording) error {
			r.Status = ports.EggyFlowStateInterrupted
			r.UpdatedAt = s.opts.Now()
			return nil
		})
		if err != nil {
			s.opts.Logger.Warn("eggyflow: marking interrupted recording", "recording", rec.ID, "error", err)
			continue
		}
		if _, err := s.finalize(ownerCtx, interrupted); err != nil {
			s.opts.Logger.Warn("eggyflow: finalizing interrupted recording", "recording", rec.ID, "error", err)
			_, _ = s.opts.Store.UpdateEggyFlowRecording(ownerCtx, rec.ID, func(r *ports.EggyFlowRecording) error {
				r.Status = ports.EggyFlowStateFailed
				r.Error = "recording was interrupted and could not be finalized: " + err.Error()
				r.UpdatedAt = s.opts.Now()
				return nil
			})
		}
	}
}

func (s *Service) processRecording(ctx context.Context, rec ports.EggyFlowRecording) error {
	now := s.opts.Now()
	rec, err := s.opts.Store.UpdateEggyFlowRecording(ctx, rec.ID, func(r *ports.EggyFlowRecording) error {
		r.Status = ports.EggyFlowStateTranscribing
		r.Error = ""
		r.UpdatedAt = now
		return nil
	})
	if err != nil {
		return err
	}
	parts, err := s.opts.Store.ListEggyFlowTranscriptionParts(ctx, rec.ID)
	if err != nil {
		return err
	}
	allDone := len(parts) > 0
	for _, part := range parts {
		if part.State != ports.EggyFlowPartDone {
			allDone = false
		}
	}
	if !allDone {
		if err := s.prepareTranscriptionParts(ctx, rec, parts); err != nil {
			s.failRecording(ctx, rec, err)
			return err
		}
		if err := s.opts.Store.ResetEggyFlowTranscribingParts(ctx, rec.ID); err != nil {
			s.failRecording(ctx, rec, err)
			return err
		}
		parts, err = s.opts.Store.ListEggyFlowTranscriptionParts(ctx, rec.ID)
		if err != nil {
			s.failRecording(ctx, rec, err)
			return err
		}
		if err := s.transcribeParts(ctx, rec, parts); err != nil {
			return err
		}
		parts, err = s.opts.Store.ListEggyFlowTranscriptionParts(ctx, rec.ID)
		if err != nil {
			return err
		}
	}
	// Merge summary state; serialise updates so recording timestamps and totals
	// are current.
	var totalSeconds float64
	for _, part := range parts {
		totalSeconds += part.Duration
	}
	rec, err = s.opts.Store.UpdateEggyFlowRecording(ctx, rec.ID, func(r *ports.EggyFlowRecording) error {
		r.Status = ports.EggyFlowStateSummarizing
		r.Error = ""
		if totalSeconds > 0 {
			r.AudioSeconds = totalSeconds
		}
		r.UpdatedAt = s.opts.Now()
		return nil
	})
	if err != nil {
		return err
	}
	if _, summaryErr := s.generateSummary(ctx, rec); summaryErr != nil {
		s.opts.Logger.Warn("eggyflow: summary failed; transcript remains available", "recording", rec.ID, "error", summaryErr)
		_, updateErr := s.opts.Store.UpdateEggyFlowRecording(ctx, rec.ID, func(r *ports.EggyFlowRecording) error {
			r.Status = ports.EggyFlowStateReady
			r.SummaryError = summaryErr.Error()
			r.UpdatedAt = s.opts.Now()
			return nil
		})
		return updateErr
	}
	_, err = s.opts.Store.UpdateEggyFlowRecording(ctx, rec.ID, func(r *ports.EggyFlowRecording) error {
		r.Status = ports.EggyFlowStateReady
		r.Error = ""
		r.SummaryError = ""
		r.UpdatedAt = s.opts.Now()
		return nil
	})
	return err
}

func (s *Service) failRecording(ctx context.Context, rec ports.EggyFlowRecording, cause error) {
	_, _ = s.opts.Store.UpdateEggyFlowRecording(ctx, rec.ID, func(r *ports.EggyFlowRecording) error {
		r.Status = ports.EggyFlowStateFailed
		r.Error = cause.Error()
		r.UpdatedAt = s.opts.Now()
		return nil
	})
}

func (s *Service) prepareTranscriptionParts(ctx context.Context, rec ports.EggyFlowRecording, existing []ports.EggyFlowTranscriptionPart) error {
	if s.opts.Splitter == nil || !s.opts.Splitter.Available() {
		return errors.New("transcription is unavailable: ffmpeg is not installed on this server")
	}
	audioPath, err := s.audioPath(ctx, rec)
	if err != nil {
		return err
	}
	if _, err := os.Stat(audioPath); err != nil {
		return fmt.Errorf("saved recording is missing: %w", err)
	}
	dir, err := s.recordingDir(ctx, rec.ID)
	if err != nil {
		return err
	}
	outDir := dir + "/transcribe"
	// Split whenever there are no parts or any unfinished part's file is
	// missing (for example after a restart mid-split).
	needSplit := len(existing) == 0
	if !needSplit {
		for _, part := range existing {
			if part.State == ports.EggyFlowPartDone {
				continue
			}
			if _, err := os.Stat(transcriptionPartPath(dir, part.Index)); err != nil {
				needSplit = true
				break
			}
		}
	}
	var split []AudioPart
	if needSplit {
		split, err = s.opts.Splitter.Split(ctx, audioPath, outDir, s.opts.PartSeconds)
		if err != nil {
			return err
		}
	}
	if len(existing) == 0 {
		rows := make([]ports.EggyFlowTranscriptionPart, 0, len(split))
		for _, p := range split {
			rows = append(rows, ports.EggyFlowTranscriptionPart{
				RecordingID: rec.ID, Index: p.Index, StartMS: p.StartMS, EndMS: p.EndMS, State: ports.EggyFlowPartPending,
			})
		}
		return s.opts.Store.CreateEggyFlowTranscriptionParts(ctx, rec.ID, rows)
	}
	if len(split) > 0 && len(split) != len(existing) {
		return fmt.Errorf("recording split changed from %d to %d parts", len(existing), len(split))
	}
	return nil
}

func (s *Service) transcribeParts(ctx context.Context, rec ports.EggyFlowRecording, parts []ports.EggyFlowTranscriptionPart) error {
	if s.opts.Transcriber == nil {
		err := errors.New("no speech-to-text adapter is configured")
		s.failRecording(ctx, rec, err)
		return err
	}
	dir, err := s.recordingDir(ctx, rec.ID)
	if err != nil {
		return err
	}
	previousTail := ""
	for _, part := range parts {
		if part.State == ports.EggyFlowPartDone {
			previousTail = tailOfPart(part)
			continue
		}
		part.State = ports.EggyFlowPartTranscribing
		part.Attempts++
		if err := s.opts.Store.UpdateEggyFlowTranscriptionPart(ctx, part); err != nil {
			s.failRecording(ctx, rec, err)
			return err
		}
		path := transcriptionPartPath(dir, part.Index)
		audio, err := os.ReadFile(path)
		if err != nil {
			wrapped := fmt.Errorf("read transcription part %d: %w", part.Index, err)
			part.State, part.Error = ports.EggyFlowPartFailed, wrapped.Error()
			_ = s.opts.Store.UpdateEggyFlowTranscriptionPart(ctx, part)
			s.failRecording(ctx, rec, wrapped)
			return wrapped
		}
		result, err := s.opts.Transcriber.Transcribe(ctx, ports.SpeechToTextRequest{
			Model: rec.Model, Audio: audio, Format: "wav", Language: rec.Language,
			Diarize: true, Prompt: previousTail,
		})
		if err != nil {
			part.State, part.Error = ports.EggyFlowPartFailed, err.Error()
			_ = s.opts.Store.UpdateEggyFlowTranscriptionPart(ctx, part)
			s.failRecording(ctx, rec, err)
			return err
		}
		segments := make([]ports.EggyFlowTranscriptSegment, 0, len(result.Segments))
		for _, seg := range result.Segments {
			segments = append(segments, ports.EggyFlowTranscriptSegment{
				StartMS: seg.StartMS, EndMS: seg.EndMS, Speaker: seg.Speaker, Text: seg.Text,
			})
		}
		part.State = ports.EggyFlowPartDone
		part.Segments = segments
		part.Language = result.Language
		part.Duration = result.Duration
		part.UsageSeconds = result.UsageSeconds
		part.UsageCost = result.UsageCost
		part.Error = ""
		if err := s.opts.Store.UpdateEggyFlowTranscriptionPart(ctx, part); err != nil {
			s.failRecording(ctx, rec, err)
			return err
		}
		_ = os.Remove(path)
		if err := s.ensureSpeakers(ctx, rec.ID, part); err != nil {
			s.failRecording(ctx, rec, err)
			return err
		}
		previousTail = tailOfPart(part)
	}
	return nil
}

func tailOfPart(part ports.EggyFlowTranscriptionPart) string {
	if len(part.Segments) == 0 {
		return ""
	}
	var b []byte
	for i := len(part.Segments) - 1; i >= 0 && len(b) < 600; i-- {
		s := part.Segments[i].Text
		if len(b)+len(s) > 600 {
			break
		}
		b = append([]byte(s+" "), b...)
	}
	return string(b)
}

func (s *Service) ensureSpeakers(ctx context.Context, recordingID string, part ports.EggyFlowTranscriptionPart) error {
	speakers, err := s.opts.Store.ListEggyFlowSpeakers(ctx, recordingID)
	if err != nil {
		return err
	}
	seen := map[[2]int]bool{}
	for _, sp := range speakers {
		seen[[2]int{sp.PartIndex, sp.LocalSpeaker}] = true
	}
	for _, seg := range part.Segments {
		if seg.Speaker < 0 {
			continue
		}
		key := [2]int{part.Index, seg.Speaker}
		if seen[key] {
			continue
		}
		seen[key] = true
		speakers = append(speakers, ports.EggyFlowSpeaker{
			RecordingID: recordingID, PartIndex: part.Index, LocalSpeaker: seg.Speaker,
			CanonicalID: fmt.Sprintf("p%d-s%d", part.Index, seg.Speaker),
			DisplayName: fmt.Sprintf("Speaker %d (part %d)", seg.Speaker+1, part.Index+1),
		})
	}
	return s.opts.Store.ReplaceEggyFlowSpeakers(ctx, recordingID, speakers)
}

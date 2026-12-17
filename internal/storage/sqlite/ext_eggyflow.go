package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/nigelteosw/eggy/internal/ports"
)

// eggyflowSchema is additive: every statement is IF NOT EXISTS, so an older
// binary can open the file and ignore it, and no MachineStateVersion bump is
// needed. The tables exist whether or not the extension is enabled, so turning
// it off never loses recordings or transcripts.
const eggyflowSchema = `
CREATE TABLE IF NOT EXISTS eggyflow_recordings (
  id            TEXT PRIMARY KEY,
  account_id    TEXT NOT NULL,
  title         TEXT NOT NULL,
  context       TEXT NOT NULL DEFAULT '',
  template      TEXT NOT NULL DEFAULT 'lecture',
  language      TEXT NOT NULL DEFAULT '',
  provider      TEXT NOT NULL DEFAULT '',
  model         TEXT NOT NULL DEFAULT '',
  status        TEXT NOT NULL,
  audio_mime    TEXT NOT NULL DEFAULT '',
  audio_bytes   INTEGER NOT NULL DEFAULT 0,
  audio_seconds REAL NOT NULL DEFAULT 0,
  heartbeat_at  TEXT NOT NULL DEFAULT '',
  error         TEXT NOT NULL DEFAULT '',
  summary_error TEXT NOT NULL DEFAULT '',
  created_at    TEXT NOT NULL,
  updated_at    TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS eggyflow_recordings_account_created
  ON eggyflow_recordings (account_id, created_at DESC);
CREATE INDEX IF NOT EXISTS eggyflow_recordings_status_updated
  ON eggyflow_recordings (status, updated_at);
CREATE TABLE IF NOT EXISTS eggyflow_capture_parts (
  recording_id TEXT NOT NULL,
  account_id   TEXT NOT NULL,
  seq          INTEGER NOT NULL,
  bytes        INTEGER NOT NULL,
  sha256       TEXT NOT NULL,
  received_at  TEXT NOT NULL,
  PRIMARY KEY (recording_id, seq)
);
CREATE TABLE IF NOT EXISTS eggyflow_transcription_parts (
  recording_id  TEXT NOT NULL,
  account_id    TEXT NOT NULL,
  idx           INTEGER NOT NULL,
  start_ms      INTEGER NOT NULL,
  end_ms        INTEGER NOT NULL,
  state         TEXT NOT NULL,
  attempts      INTEGER NOT NULL DEFAULT 0,
  available_at  TEXT NOT NULL DEFAULT '',
  segments      TEXT NOT NULL DEFAULT '[]',
  language      TEXT NOT NULL DEFAULT '',
  duration      REAL NOT NULL DEFAULT 0,
  usage_seconds REAL NOT NULL DEFAULT 0,
  usage_cost    REAL NOT NULL DEFAULT 0,
  error         TEXT NOT NULL DEFAULT '',
  PRIMARY KEY (recording_id, idx)
);
CREATE TABLE IF NOT EXISTS eggyflow_speakers (
  recording_id  TEXT NOT NULL,
  account_id    TEXT NOT NULL,
  part_index    INTEGER NOT NULL,
  local_speaker INTEGER NOT NULL,
  canonical_id  TEXT NOT NULL,
  display_name  TEXT NOT NULL,
  PRIMARY KEY (recording_id, part_index, local_speaker)
);
CREATE TABLE IF NOT EXISTS eggyflow_artifacts (
  recording_id TEXT NOT NULL,
  account_id   TEXT NOT NULL,
  kind         TEXT NOT NULL,
  body         TEXT NOT NULL,
  model_alias  TEXT NOT NULL DEFAULT '',
  cost_usd     REAL NOT NULL DEFAULT 0,
  created_at   TEXT NOT NULL,
  PRIMARY KEY (recording_id, kind)
);
`

const eggyflowRecordingColumns = `account_id, id, title, context, template, language, provider, model, status, audio_mime, audio_bytes, audio_seconds, heartbeat_at, error, summary_error, created_at, updated_at`

const eggyflowRecordingInsertColumns = `id, title, context, template, language, provider, model, status, audio_mime, audio_bytes, audio_seconds, heartbeat_at, error, summary_error, created_at, updated_at`

func scanEggyFlowRecording(scan func(...any) error) (ports.EggyFlowRecording, error) {
	var (
		rec                         ports.EggyFlowRecording
		heartbeat, created, updated string
	)
	if err := scan(&rec.AccountID, &rec.ID, &rec.Title, &rec.Context, &rec.Template, &rec.Language,
		&rec.Provider, &rec.Model, &rec.Status, &rec.AudioMIME, &rec.AudioBytes, &rec.AudioSeconds,
		&heartbeat, &rec.Error, &rec.SummaryError, &created, &updated); err != nil {
		return ports.EggyFlowRecording{}, err
	}
	var err error
	if rec.HeartbeatAt, err = parseOptionalTime(heartbeat); err != nil {
		return ports.EggyFlowRecording{}, fmt.Errorf("recording %s heartbeat_at: %w", rec.ID, err)
	}
	if rec.CreatedAt, err = parseTime(created); err != nil {
		return ports.EggyFlowRecording{}, fmt.Errorf("recording %s created_at: %w", rec.ID, err)
	}
	if rec.UpdatedAt, err = parseTime(updated); err != nil {
		return ports.EggyFlowRecording{}, fmt.Errorf("recording %s updated_at: %w", rec.ID, err)
	}
	return rec, nil
}

func parseOptionalTime(value string) (time.Time, error) {
	if value == "" {
		return time.Time{}, nil
	}
	return parseTime(value)
}

func eggyflowRecordingArgs(rec ports.EggyFlowRecording) []any {
	heartbeat := ""
	if !rec.HeartbeatAt.IsZero() {
		heartbeat = formatTime(rec.HeartbeatAt)
	}
	return []any{rec.ID, rec.Title, rec.Context, rec.Template, rec.Language, rec.Provider, rec.Model,
		rec.Status, rec.AudioMIME, rec.AudioBytes, rec.AudioSeconds, heartbeat, rec.Error, rec.SummaryError,
		formatTime(rec.CreatedAt), formatTime(rec.UpdatedAt)}
}

func (s *Store) CreateEggyFlowRecording(ctx context.Context, rec ports.EggyFlowRecording) error {
	account, err := accountOf(ctx)
	if err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx, `INSERT INTO eggyflow_recordings (account_id, `+eggyflowRecordingInsertColumns+`)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		append([]any{account}, eggyflowRecordingArgs(rec)...)...)
	if err != nil {
		return fmt.Errorf("create eggyflow recording: %w", err)
	}
	return nil
}

func (s *Store) GetEggyFlowRecording(ctx context.Context, id string) (ports.EggyFlowRecording, error) {
	account, err := accountOf(ctx)
	if err != nil {
		return ports.EggyFlowRecording{}, err
	}
	rec, err := scanEggyFlowRecording(s.db.QueryRowContext(ctx, `SELECT `+eggyflowRecordingColumns+` FROM eggyflow_recordings WHERE id = ? AND account_id = ?`, id, account).Scan)
	if errors.Is(err, sql.ErrNoRows) {
		return ports.EggyFlowRecording{}, ports.ErrEggyFlowNotFound
	}
	return rec, err
}

func (s *Store) ListEggyFlowRecordings(ctx context.Context) ([]ports.EggyFlowRecording, error) {
	account, err := accountOf(ctx)
	if err != nil {
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx, `SELECT `+eggyflowRecordingColumns+` FROM eggyflow_recordings WHERE account_id = ? ORDER BY created_at DESC, id DESC`, account)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ports.EggyFlowRecording
	for rows.Next() {
		rec, err := scanEggyFlowRecording(rows.Scan)
		if err != nil {
			return nil, err
		}
		out = append(out, rec)
	}
	return out, rows.Err()
}

func (s *Store) UpdateEggyFlowRecording(ctx context.Context, id string, mutate func(*ports.EggyFlowRecording) error) (ports.EggyFlowRecording, error) {
	account, err := accountOf(ctx)
	if err != nil {
		return ports.EggyFlowRecording{}, err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return ports.EggyFlowRecording{}, err
	}
	defer tx.Rollback()
	rec, err := scanEggyFlowRecording(tx.QueryRowContext(ctx, `SELECT `+eggyflowRecordingColumns+` FROM eggyflow_recordings WHERE id = ? AND account_id = ?`, id, account).Scan)
	if errors.Is(err, sql.ErrNoRows) {
		return ports.EggyFlowRecording{}, ports.ErrEggyFlowNotFound
	}
	if err != nil {
		return ports.EggyFlowRecording{}, err
	}
	created := rec.CreatedAt
	accountID := rec.AccountID
	if err := mutate(&rec); err != nil {
		return ports.EggyFlowRecording{}, err
	}
	rec.ID, rec.AccountID, rec.CreatedAt = id, accountID, created
	if _, err := tx.ExecContext(ctx, `UPDATE eggyflow_recordings SET title = ?, context = ?, template = ?, language = ?, provider = ?, model = ?, status = ?, audio_mime = ?, audio_bytes = ?, audio_seconds = ?, heartbeat_at = ?, error = ?, summary_error = ?, updated_at = ? WHERE id = ? AND account_id = ?`,
		rec.Title, rec.Context, rec.Template, rec.Language, rec.Provider, rec.Model, rec.Status, rec.AudioMIME, rec.AudioBytes, rec.AudioSeconds,
		optionalTimeString(rec.HeartbeatAt), rec.Error, rec.SummaryError, formatTime(rec.UpdatedAt), id, account); err != nil {
		return ports.EggyFlowRecording{}, fmt.Errorf("update eggyflow recording: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return ports.EggyFlowRecording{}, err
	}
	return rec, nil
}

func optionalTimeString(value time.Time) string {
	if value.IsZero() {
		return ""
	}
	return formatTime(value)
}

func (s *Store) DeleteEggyFlowRecording(ctx context.Context, id string) (ports.EggyFlowRecording, error) {
	account, err := accountOf(ctx)
	if err != nil {
		return ports.EggyFlowRecording{}, err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return ports.EggyFlowRecording{}, err
	}
	defer tx.Rollback()
	rec, err := scanEggyFlowRecording(tx.QueryRowContext(ctx, `SELECT `+eggyflowRecordingColumns+` FROM eggyflow_recordings WHERE id = ? AND account_id = ?`, id, account).Scan)
	if errors.Is(err, sql.ErrNoRows) {
		return ports.EggyFlowRecording{}, ports.ErrEggyFlowNotFound
	}
	if err != nil {
		return ports.EggyFlowRecording{}, err
	}
	for _, table := range []string{"eggyflow_capture_parts", "eggyflow_transcription_parts", "eggyflow_speakers", "eggyflow_artifacts"} {
		if _, err := tx.ExecContext(ctx, `DELETE FROM `+table+` WHERE recording_id = ? AND account_id = ?`, id, account); err != nil {
			return ports.EggyFlowRecording{}, err
		}
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM eggyflow_recordings WHERE id = ? AND account_id = ?`, id, account); err != nil {
		return ports.EggyFlowRecording{}, err
	}
	if err := tx.Commit(); err != nil {
		return ports.EggyFlowRecording{}, err
	}
	return rec, nil
}

func (s *Store) TouchEggyFlowHeartbeat(ctx context.Context, id string, at time.Time) error {
	account, err := accountOf(ctx)
	if err != nil {
		return err
	}
	res, err := s.db.ExecContext(ctx, `UPDATE eggyflow_recordings SET heartbeat_at = ?, updated_at = ? WHERE id = ? AND account_id = ?`, formatTime(at), formatTime(at), id, account)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ports.ErrEggyFlowNotFound
	}
	return nil
}

func (s *Store) PutEggyFlowCapturePart(ctx context.Context, part ports.EggyFlowCapturePart) error {
	account, err := accountOf(ctx)
	if err != nil {
		return err
	}
	// The recording must belong to the acting account.
	var owner string
	if err := s.db.QueryRowContext(ctx, `SELECT account_id FROM eggyflow_recordings WHERE id = ?`, part.RecordingID).Scan(&owner); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ports.ErrEggyFlowNotFound
		}
		return err
	}
	if owner != account {
		return ports.ErrEggyFlowNotFound
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var stored string
	err = tx.QueryRowContext(ctx, `SELECT sha256 FROM eggyflow_capture_parts WHERE recording_id = ? AND seq = ?`, part.RecordingID, part.Seq).Scan(&stored)
	if err == nil {
		if stored != part.SHA256 {
			return ports.ErrEggyFlowConflict
		}
		return nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO eggyflow_capture_parts (recording_id, account_id, seq, bytes, sha256, received_at) VALUES (?, ?, ?, ?, ?, ?)`,
		part.RecordingID, account, part.Seq, part.Bytes, part.SHA256, formatTime(part.ReceivedAt))
	if err != nil {
		return fmt.Errorf("store capture part: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `UPDATE eggyflow_recordings SET heartbeat_at = ?, updated_at = ? WHERE id = ? AND account_id = ?`, formatTime(part.ReceivedAt), formatTime(part.ReceivedAt), part.RecordingID, account); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) ListEggyFlowCaptureParts(ctx context.Context, recordingID string) ([]ports.EggyFlowCapturePart, error) {
	account, err := accountOf(ctx)
	if err != nil {
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx, `SELECT recording_id, account_id, seq, bytes, sha256, received_at FROM eggyflow_capture_parts WHERE recording_id = ? AND account_id = ? ORDER BY seq`, recordingID, account)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ports.EggyFlowCapturePart
	for rows.Next() {
		var p ports.EggyFlowCapturePart
		var received string
		if err := rows.Scan(&p.RecordingID, &p.AccountID, &p.Seq, &p.Bytes, &p.SHA256, &received); err != nil {
			return nil, err
		}
		if p.ReceivedAt, err = parseTime(received); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

func (s *Store) DeleteEggyFlowCaptureParts(ctx context.Context, recordingID string) error {
	account, err := accountOf(ctx)
	if err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx, `DELETE FROM eggyflow_capture_parts WHERE recording_id = ? AND account_id = ?`, recordingID, account)
	return err
}

func (s *Store) CreateEggyFlowTranscriptionParts(ctx context.Context, recordingID string, parts []ports.EggyFlowTranscriptionPart) error {
	account, err := accountOf(ctx)
	if err != nil {
		return err
	}
	var owner string
	if err := s.db.QueryRowContext(ctx, `SELECT account_id FROM eggyflow_recordings WHERE id = ?`, recordingID).Scan(&owner); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ports.ErrEggyFlowNotFound
		}
		return err
	}
	if owner != account {
		return ports.ErrEggyFlowNotFound
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, p := range parts {
		segments, err := json.Marshal(p.Segments)
		if err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `INSERT OR IGNORE INTO eggyflow_transcription_parts
			(recording_id, account_id, idx, start_ms, end_ms, state, attempts, available_at, segments, language, duration, usage_seconds, usage_cost, error)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			recordingID, account, p.Index, p.StartMS, p.EndMS, p.State, p.Attempts, optionalTimeString(p.AvailableAt), string(segments), p.Language, p.Duration, p.UsageSeconds, p.UsageCost, p.Error)
		if err != nil {
			return fmt.Errorf("create transcription part: %w", err)
		}
	}
	return tx.Commit()
}

func scanEggyFlowPart(scan func(...any) error) (ports.EggyFlowTranscriptionPart, error) {
	var (
		p                   ports.EggyFlowTranscriptionPart
		available, segments string
	)
	if err := scan(&p.RecordingID, &p.AccountID, &p.Index, &p.StartMS, &p.EndMS, &p.State, &p.Attempts, &available, &segments, &p.Language, &p.Duration, &p.UsageSeconds, &p.UsageCost, &p.Error); err != nil {
		return ports.EggyFlowTranscriptionPart{}, err
	}
	var err error
	if p.AvailableAt, err = parseOptionalTime(available); err != nil {
		return ports.EggyFlowTranscriptionPart{}, err
	}
	if strings.TrimSpace(segments) != "" {
		if err := json.Unmarshal([]byte(segments), &p.Segments); err != nil {
			return ports.EggyFlowTranscriptionPart{}, fmt.Errorf("decode segments: %w", err)
		}
	}
	return p, nil
}

func (s *Store) ListEggyFlowTranscriptionParts(ctx context.Context, recordingID string) ([]ports.EggyFlowTranscriptionPart, error) {
	account, err := accountOf(ctx)
	if err != nil {
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx, `SELECT recording_id, account_id, idx, start_ms, end_ms, state, attempts, available_at, segments, language, duration, usage_seconds, usage_cost, error FROM eggyflow_transcription_parts WHERE recording_id = ? AND account_id = ? ORDER BY idx`, recordingID, account)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ports.EggyFlowTranscriptionPart
	for rows.Next() {
		p, err := scanEggyFlowPart(rows.Scan)
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

func (s *Store) UpdateEggyFlowTranscriptionPart(ctx context.Context, part ports.EggyFlowTranscriptionPart) error {
	account, err := accountOf(ctx)
	if err != nil {
		return err
	}
	segments, err := json.Marshal(part.Segments)
	if err != nil {
		return err
	}
	res, err := s.db.ExecContext(ctx, `UPDATE eggyflow_transcription_parts
		SET start_ms = ?, end_ms = ?, state = ?, attempts = ?, available_at = ?, segments = ?, language = ?, duration = ?, usage_seconds = ?, usage_cost = ?, error = ?
		WHERE recording_id = ? AND idx = ? AND account_id = ?`,
		part.StartMS, part.EndMS, part.State, part.Attempts, optionalTimeString(part.AvailableAt), string(segments), part.Language,
		part.Duration, part.UsageSeconds, part.UsageCost, part.Error, part.RecordingID, part.Index, account)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ports.ErrEggyFlowNotFound
	}
	return nil
}

func (s *Store) ResetEggyFlowTranscribingParts(ctx context.Context, recordingID string) error {
	account, err := accountOf(ctx)
	if err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx, `UPDATE eggyflow_transcription_parts SET state = ? WHERE recording_id = ? AND account_id = ? AND state = ?`,
		ports.EggyFlowPartPending, recordingID, account, ports.EggyFlowPartTranscribing)
	return err
}

func (s *Store) ListEggyFlowSpeakers(ctx context.Context, recordingID string) ([]ports.EggyFlowSpeaker, error) {
	account, err := accountOf(ctx)
	if err != nil {
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx, `SELECT recording_id, part_index, local_speaker, canonical_id, display_name FROM eggyflow_speakers WHERE recording_id = ? AND account_id = ? ORDER BY part_index, local_speaker`, recordingID, account)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ports.EggyFlowSpeaker
	for rows.Next() {
		var sp ports.EggyFlowSpeaker
		if err := rows.Scan(&sp.RecordingID, &sp.PartIndex, &sp.LocalSpeaker, &sp.CanonicalID, &sp.DisplayName); err != nil {
			return nil, err
		}
		out = append(out, sp)
	}
	return out, rows.Err()
}

func (s *Store) ReplaceEggyFlowSpeakers(ctx context.Context, recordingID string, speakers []ports.EggyFlowSpeaker) error {
	account, err := accountOf(ctx)
	if err != nil {
		return err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var exists string
	if err := tx.QueryRowContext(ctx, `SELECT account_id FROM eggyflow_recordings WHERE id = ?`, recordingID).Scan(&exists); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ports.ErrEggyFlowNotFound
		}
		return err
	}
	if exists != account {
		return ports.ErrEggyFlowNotFound
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM eggyflow_speakers WHERE recording_id = ? AND account_id = ?`, recordingID, account); err != nil {
		return err
	}
	for _, sp := range speakers {
		_, err := tx.ExecContext(ctx, `INSERT INTO eggyflow_speakers (recording_id, account_id, part_index, local_speaker, canonical_id, display_name) VALUES (?, ?, ?, ?, ?, ?)`,
			recordingID, account, sp.PartIndex, sp.LocalSpeaker, sp.CanonicalID, sp.DisplayName)
		if err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *Store) GetEggyFlowArtifact(ctx context.Context, recordingID, kind string) (ports.EggyFlowArtifact, bool, error) {
	account, err := accountOf(ctx)
	if err != nil {
		return ports.EggyFlowArtifact{}, false, err
	}
	var a ports.EggyFlowArtifact
	var created string
	err = s.db.QueryRowContext(ctx, `SELECT recording_id, account_id, kind, body, model_alias, cost_usd, created_at FROM eggyflow_artifacts WHERE recording_id = ? AND account_id = ? AND kind = ?`, recordingID, account, kind).
		Scan(&a.RecordingID, &a.AccountID, &a.Kind, &a.Body, &a.ModelAlias, &a.CostUSD, &created)
	if errors.Is(err, sql.ErrNoRows) {
		return ports.EggyFlowArtifact{}, false, nil
	}
	if err != nil {
		return ports.EggyFlowArtifact{}, false, err
	}
	if a.CreatedAt, err = parseTime(created); err != nil {
		return ports.EggyFlowArtifact{}, false, err
	}
	return a, true, nil
}

func (s *Store) PutEggyFlowArtifact(ctx context.Context, a ports.EggyFlowArtifact) error {
	account, err := accountOf(ctx)
	if err != nil {
		return err
	}
	var owner string
	if err := s.db.QueryRowContext(ctx, `SELECT account_id FROM eggyflow_recordings WHERE id = ?`, a.RecordingID).Scan(&owner); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ports.ErrEggyFlowNotFound
		}
		return err
	}
	if owner != account {
		return ports.ErrEggyFlowNotFound
	}
	_, err = s.db.ExecContext(ctx, `INSERT INTO eggyflow_artifacts (recording_id, account_id, kind, body, model_alias, cost_usd, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(recording_id, kind) DO UPDATE SET body = excluded.body, model_alias = excluded.model_alias, cost_usd = excluded.cost_usd, created_at = excluded.created_at`,
		a.RecordingID, account, a.Kind, a.Body, a.ModelAlias, a.CostUSD, formatTime(a.CreatedAt))
	return err
}

func (s *Store) NextEggyFlowRecording(ctx context.Context) (ports.EggyFlowRecording, bool, error) {
	rec, err := scanEggyFlowRecording(s.db.QueryRowContext(ctx, `SELECT `+eggyflowRecordingColumns+` FROM eggyflow_recordings
		WHERE status IN (?, ?, ?) ORDER BY updated_at, created_at LIMIT 1`,
		ports.EggyFlowStateQueued, ports.EggyFlowStateTranscribing, ports.EggyFlowStateSummarizing).Scan)
	if errors.Is(err, sql.ErrNoRows) {
		return ports.EggyFlowRecording{}, false, nil
	}
	if err != nil {
		return ports.EggyFlowRecording{}, false, err
	}
	return rec, true, nil
}

func (s *Store) StaleEggyFlowRecordings(ctx context.Context, cutoff time.Time) ([]ports.EggyFlowRecording, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+eggyflowRecordingColumns+` FROM eggyflow_recordings
		WHERE status = ? AND heartbeat_at != '' AND heartbeat_at < ? ORDER BY updated_at`, ports.EggyFlowStatusRecording, formatTime(cutoff))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ports.EggyFlowRecording
	for rows.Next() {
		rec, err := scanEggyFlowRecording(rows.Scan)
		if err != nil {
			return nil, err
		}
		out = append(out, rec)
	}
	return out, rows.Err()
}

func (s *Store) RecordingIDsForStatus(ctx context.Context, status string) ([]ports.EggyFlowRecording, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+eggyflowRecordingColumns+` FROM eggyflow_recordings WHERE status = ? ORDER BY updated_at`, status)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ports.EggyFlowRecording
	for rows.Next() {
		rec, err := scanEggyFlowRecording(rows.Scan)
		if err != nil {
			return nil, err
		}
		out = append(out, rec)
	}
	return out, rows.Err()
}

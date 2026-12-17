package ports

import (
	"context"
	"errors"
	"time"
)

// ErrEggyFlowNotFound is returned for a recording id that does not exist for
// the acting account. Another account's recording is indistinguishable from a
// missing one on purpose.
var ErrEggyFlowNotFound = errors.New("recording not found")

// ErrEggyFlowInvalid wraps refusals of a request's contents (bad title, bad
// part order, unsupported MIME type) so the panel can answer 400.
var ErrEggyFlowInvalid = errors.New("invalid EggyFlow request")

// ErrEggyFlowConflict reports two different bytes uploaded for the same capture
// part sequence. Retrying identical bytes is idempotent; replacing them is not.
var ErrEggyFlowConflict = errors.New("capture part conflicts with the stored bytes")

// EggyFlow recording states. The service owns transitions; the store persists.
const (
	EggyFlowStateDraft        = "draft"
	EggyFlowStatusRecording   = "recording"
	EggyFlowStateInterrupted  = "interrupted"
	EggyFlowStateFinalizing   = "finalizing"
	EggyFlowStateQueued       = "queued"
	EggyFlowStateTranscribing = "transcribing"
	EggyFlowStateSummarizing  = "summarizing"
	EggyFlowStateReady        = "ready"
	EggyFlowStateFailed       = "failed"
)

// Transcription part states.
const (
	EggyFlowPartPending      = "pending"
	EggyFlowPartTranscribing = "transcribing"
	EggyFlowPartDone         = "done"
	EggyFlowPartFailed       = "failed"
)

// EggyFlowRecording is one saved recording and its processing state. AccountID
// is read back by the store for the worker; no caller chooses it on create,
// because the account always comes from the context.
type EggyFlowRecording struct {
	ID           string
	AccountID    string
	Title        string
	Context      string
	Template     string
	Language     string
	Provider     string
	Model        string
	Status       string
	AudioMIME    string
	AudioBytes   int64
	AudioSeconds float64
	HeartbeatAt  time.Time
	Error        string
	SummaryError string
	CreatedAt    time.Time
	UpdatedAt    time.Time
}

// EggyFlowCapturePart is one durable ~5s slice of an in-progress recording.
type EggyFlowCapturePart struct {
	RecordingID string
	AccountID   string
	Seq         int
	Bytes       int64
	SHA256      string
	ReceivedAt  time.Time
}

// EggyFlowTranscriptSegment is one timestamped segment from a transcription
// part. Speaker is the provider's local speaker index within that part (-1
// when the model returned no speaker labels).
type EggyFlowTranscriptSegment struct {
	StartMS int64  `json:"start_ms"`
	EndMS   int64  `json:"end_ms"`
	Speaker int    `json:"speaker"`
	Text    string `json:"text"`
}

// EggyFlowTranscriptionPart is one internal split of the saved recording sent
// to speech-to-text. It is never shown as the owner's unit of work.
type EggyFlowTranscriptionPart struct {
	RecordingID  string
	AccountID    string
	Index        int
	StartMS      int64
	EndMS        int64
	State        string
	Attempts     int
	AvailableAt  time.Time
	Segments     []EggyFlowTranscriptSegment
	Language     string
	Duration     float64
	UsageSeconds float64
	UsageCost    float64
	Error        string
}

// EggyFlowSpeaker maps a part-local speaker index to a recording-level
// speaker identity and display name. The owner renames or merges by writing
// the same canonical id/name for several rows.
type EggyFlowSpeaker struct {
	RecordingID  string
	PartIndex    int
	LocalSpeaker int
	CanonicalID  string
	DisplayName  string
}

// EggyFlowArtifact is a Markdown prep brief or summary tied to a recording.
type EggyFlowArtifact struct {
	RecordingID string
	AccountID   string
	Kind        string // "prep" or "summary"
	Body        string
	ModelAlias  string
	CostUSD     float64
	CreatedAt   time.Time
}

// EggyFlowStore is the persistence the EggyFlow extension needs. Account-facing
// methods act as the principal on the context and fail closed without one.
// The worker methods deliberately cross accounts because the single worker
// serves every account and is never driven by a request.
type EggyFlowStore interface {
	CreateEggyFlowRecording(ctx context.Context, rec EggyFlowRecording) error
	GetEggyFlowRecording(ctx context.Context, id string) (EggyFlowRecording, error)
	ListEggyFlowRecordings(ctx context.Context) ([]EggyFlowRecording, error)
	UpdateEggyFlowRecording(ctx context.Context, id string, mutate func(*EggyFlowRecording) error) (EggyFlowRecording, error)
	DeleteEggyFlowRecording(ctx context.Context, id string) (EggyFlowRecording, error)
	TouchEggyFlowHeartbeat(ctx context.Context, id string, at time.Time) error
	PutEggyFlowCapturePart(ctx context.Context, part EggyFlowCapturePart) error
	ListEggyFlowCaptureParts(ctx context.Context, recordingID string) ([]EggyFlowCapturePart, error)
	DeleteEggyFlowCaptureParts(ctx context.Context, recordingID string) error
	CreateEggyFlowTranscriptionParts(ctx context.Context, recordingID string, parts []EggyFlowTranscriptionPart) error
	ListEggyFlowTranscriptionParts(ctx context.Context, recordingID string) ([]EggyFlowTranscriptionPart, error)
	UpdateEggyFlowTranscriptionPart(ctx context.Context, part EggyFlowTranscriptionPart) error
	ResetEggyFlowTranscribingParts(ctx context.Context, recordingID string) error
	ListEggyFlowSpeakers(ctx context.Context, recordingID string) ([]EggyFlowSpeaker, error)
	ReplaceEggyFlowSpeakers(ctx context.Context, recordingID string, speakers []EggyFlowSpeaker) error
	GetEggyFlowArtifact(ctx context.Context, recordingID, kind string) (EggyFlowArtifact, bool, error)
	PutEggyFlowArtifact(ctx context.Context, artifact EggyFlowArtifact) error

	// Worker queries across accounts.
	NextEggyFlowRecording(ctx context.Context) (EggyFlowRecording, bool, error)
	StaleEggyFlowRecordings(ctx context.Context, cutoff time.Time) ([]EggyFlowRecording, error)
	RecordingIDsForStatus(ctx context.Context, status string) ([]EggyFlowRecording, error)
}

// EggyFlowMergedSegment is a transcript segment on the recording timeline with
// the owner-facing speaker name already resolved.
type EggyFlowMergedSegment struct {
	StartMS   int64  `json:"start_ms"`
	EndMS     int64  `json:"end_ms"`
	Speaker   string `json:"speaker"`
	Text      string `json:"text"`
	PartIndex int    `json:"part_index"`
}

// EggyFlowDetail is everything the panel needs to draw one recording.
type EggyFlowDetail struct {
	Recording      EggyFlowRecording
	Parts          []EggyFlowTranscriptionPart
	Speakers       []EggyFlowSpeaker
	Segments       []EggyFlowMergedSegment
	Prep           *EggyFlowArtifact
	Summary        *EggyFlowArtifact
	AudioAvailable bool
	TotalCostUSD   float64
}

// SpeechToTextRequest is one batch transcription request. Audio is raw bytes;
// Format is the provider format name (wav, webm, ogg, m4a, mp3). The adapter
// maps credentials and wire types inside its own package.
//
//nolint:unused // documentation note for the request fields below
type SpeechToTextRequest struct {
	Model    string
	Audio    []byte
	Format   string
	Language string
	Diarize  bool
	Prompt   string
	Keyterms []string
}

// SpeechToTextSegment is one provider segment, with times relative to the
// audio sent in that request.
type SpeechToTextSegment struct {
	StartMS int64
	EndMS   int64
	Speaker int
	Text    string
}

// SpeechToTextResult is the normalized batch transcription response.
type SpeechToTextResult struct {
	Text         string
	Language     string
	Duration     float64
	Segments     []SpeechToTextSegment
	UsageSeconds float64
	UsageCost    float64
	Model        string
}

// SpeechToText is the narrow provider-neutral batch transcription contract.
type SpeechToText interface {
	Transcribe(ctx context.Context, req SpeechToTextRequest) (SpeechToTextResult, error)
}

// SpeechToTextModel describes one transcription model a provider serves.
type SpeechToTextModel struct {
	ID         string
	Name       string
	Diarize    bool
	Timestamps bool
	Keyterms   bool
}

// SpeechToTextCatalog is the optional discovery side of a speech adapter.
type SpeechToTextCatalog interface {
	ListTranscriptionModels(ctx context.Context) ([]SpeechToTextModel, error)
}

package panel

import (
	"context"
	"errors"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/nigelteosw/eggy/internal/ports"
)

// EggyFlowService is the EggyFlow extension as the panel sees it. Every
// method acts on the account the session guard put on the context.
type EggyFlowService interface {
	ListRecordings(ctx context.Context) ([]ports.EggyFlowRecording, error)
	CreateRecording(ctx context.Context, title, contextText, template, language string) (ports.EggyFlowRecording, error)
	PatchRecording(ctx context.Context, id string, title, contextText, template *string) (ports.EggyFlowRecording, error)
	DeleteRecording(ctx context.Context, id string) (ports.EggyFlowRecording, error)
	UploadCapturePart(ctx context.Context, recordingID string, seq int, mediaType string, data []byte) (ports.EggyFlowRecording, error)
	Heartbeat(ctx context.Context, id string) error
	Finish(ctx context.Context, id string) (ports.EggyFlowRecording, error)
	RetryTranscription(ctx context.Context, id string) (ports.EggyFlowRecording, error)
	Detail(ctx context.Context, id string) (ports.EggyFlowDetail, error)
	UpdateSpeakers(ctx context.Context, recordingID string, speakers []ports.EggyFlowSpeaker) error
	GeneratePrep(ctx context.Context, id string) (ports.EggyFlowArtifact, error)
	GenerateSummary(ctx context.Context, id string) (ports.EggyFlowArtifact, error)
	AudioFile(ctx context.Context, id string) (*os.File, ports.EggyFlowRecording, error)
}

// VoiceModelCatalog lists OpenRouter transcription models for the Models card.
type VoiceModelCatalog interface {
	VoiceModels(ctx context.Context, provider string) ([]VoiceModelInfo, error)
}

type VoiceModelInfo struct {
	ID         string `json:"id"`
	Name       string `json:"name,omitempty"`
	Diarize    bool   `json:"diarize"`
	Timestamps bool   `json:"timestamps"`
	Keyterms   bool   `json:"keyterms"`
}

func writeEggyFlowFailure(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, ports.ErrEggyFlowInvalid):
		writeWebError(w, http.StatusBadRequest, strings.TrimPrefix(err.Error(), ports.ErrEggyFlowInvalid.Error()+": "))
	case errors.Is(err, ports.ErrEggyFlowNotFound):
		writeWebError(w, http.StatusNotFound, "recording not found")
	case errors.Is(err, ports.ErrEggyFlowConflict):
		writeWebError(w, http.StatusConflict, "a different audio part with this sequence already exists")
	default:
		writeWebError(w, http.StatusInternalServerError, "could not complete the EggyFlow request")
	}
}

type eggyFlowRecordingJSON struct {
	ID           string    `json:"id"`
	Title        string    `json:"title"`
	Context      string    `json:"context"`
	Template     string    `json:"template"`
	Language     string    `json:"language"`
	Provider     string    `json:"provider"`
	Model        string    `json:"model"`
	Status       string    `json:"status"`
	AudioMIME    string    `json:"audio_mime"`
	AudioBytes   int64     `json:"audio_bytes"`
	AudioSeconds float64   `json:"audio_seconds"`
	Error        string    `json:"error,omitempty"`
	SummaryError string    `json:"summary_error,omitempty"`
	CreatedAt    time.Time `json:"created_at"`
	UpdatedAt    time.Time `json:"updated_at"`
}

func eggyFlowRecording(r ports.EggyFlowRecording) eggyFlowRecordingJSON {
	return eggyFlowRecordingJSON{
		ID: r.ID, Title: r.Title, Context: r.Context, Template: r.Template, Language: r.Language,
		Provider: r.Provider, Model: r.Model, Status: r.Status, AudioMIME: r.AudioMIME,
		AudioBytes: r.AudioBytes, AudioSeconds: r.AudioSeconds, Error: r.Error, SummaryError: r.SummaryError,
		CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt,
	}
}

type eggyFlowArtifactJSON struct {
	Body       string    `json:"body"`
	ModelAlias string    `json:"model_alias"`
	CostUSD    float64   `json:"cost_usd"`
	CreatedAt  time.Time `json:"created_at"`
}

type eggyFlowDetailJSON struct {
	Recording      eggyFlowRecordingJSON         `json:"recording"`
	Segments       []ports.EggyFlowMergedSegment `json:"segments"`
	Speakers       []eggyFlowSpeakerJSON         `json:"speakers"`
	PartsDone      int                           `json:"parts_done"`
	PartsTotal     int                           `json:"parts_total"`
	Prep           *eggyFlowArtifactJSON         `json:"prep,omitempty"`
	Summary        *eggyFlowArtifactJSON         `json:"summary,omitempty"`
	AudioAvailable bool                          `json:"audio_available"`
	TotalCostUSD   float64                       `json:"total_cost_usd"`
}

type eggyFlowSpeakerJSON struct {
	PartIndex    int    `json:"part_index"`
	LocalSpeaker int    `json:"local_speaker"`
	CanonicalID  string `json:"canonical_id"`
	DisplayName  string `json:"display_name"`
}

func eggyFlowDetail(d ports.EggyFlowDetail) eggyFlowDetailJSON {
	out := eggyFlowDetailJSON{
		Recording: eggyFlowRecording(d.Recording), Segments: d.Segments,
		PartsTotal: len(d.Parts), AudioAvailable: d.AudioAvailable, TotalCostUSD: d.TotalCostUSD,
	}
	if out.Segments == nil {
		out.Segments = []ports.EggyFlowMergedSegment{}
	}
	out.Speakers = make([]eggyFlowSpeakerJSON, 0, len(d.Speakers))
	for _, sp := range d.Speakers {
		out.Speakers = append(out.Speakers, eggyFlowSpeakerJSON{PartIndex: sp.PartIndex, LocalSpeaker: sp.LocalSpeaker, CanonicalID: sp.CanonicalID, DisplayName: sp.DisplayName})
	}
	for _, part := range d.Parts {
		if part.State == ports.EggyFlowPartDone {
			out.PartsDone++
		}
	}
	if d.Prep != nil {
		out.Prep = &eggyFlowArtifactJSON{Body: d.Prep.Body, ModelAlias: d.Prep.ModelAlias, CostUSD: d.Prep.CostUSD, CreatedAt: d.Prep.CreatedAt}
	}
	if d.Summary != nil {
		out.Summary = &eggyFlowArtifactJSON{Body: d.Summary.Body, ModelAlias: d.Summary.ModelAlias, CostUSD: d.Summary.CostUSD, CreatedAt: d.Summary.CreatedAt}
	}
	return out
}

func mountEggyFlowRoutes(mount mounter, svc EggyFlowService) {
	mount("GET /api/eggyflow/recordings", personal, eggyFlowList(svc))
	mount("POST /api/eggyflow/recordings", personal, eggyFlowCreate(svc))
	mount("GET /api/eggyflow/recordings/{id}", personal, eggyFlowGet(svc))
	mount("PATCH /api/eggyflow/recordings/{id}", personal, eggyFlowPatch(svc))
	mount("DELETE /api/eggyflow/recordings/{id}", personal, eggyFlowDelete(svc))
	mount("GET /api/eggyflow/recordings/{id}/audio", personal, eggyFlowAudio(svc))
	mount("POST /api/eggyflow/recordings/{id}/prep", personal, eggyFlowPrep(svc))
	mount("PUT /api/eggyflow/recordings/{id}/capture/{seq}", personal, eggyFlowCapture(svc))
	mount("POST /api/eggyflow/recordings/{id}/heartbeat", personal, eggyFlowHeartbeat(svc))
	mount("POST /api/eggyflow/recordings/{id}/finish", personal, eggyFlowFinish(svc))
	mount("POST /api/eggyflow/recordings/{id}/transcribe", personal, eggyFlowTranscribe(svc))
	mount("POST /api/eggyflow/recordings/{id}/summary", personal, eggyFlowSummary(svc))
	mount("PUT /api/eggyflow/recordings/{id}/speakers", personal, eggyFlowSpeakers(svc))
}

func eggyFlowList(svc EggyFlowService) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		recordings, err := svc.ListRecordings(r.Context())
		if err != nil {
			writeEggyFlowFailure(w, err)
			return
		}
		out := make([]eggyFlowRecordingJSON, 0, len(recordings))
		for _, rec := range recordings {
			out = append(out, eggyFlowRecording(rec))
		}
		writeJSON(w, map[string]any{"recordings": out})
	}
}

func eggyFlowCreate(svc EggyFlowService) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Title    string `json:"title"`
			Context  string `json:"context"`
			Template string `json:"template"`
			Language string `json:"language"`
		}
		if err := decodeStrictJSONBody(w, r, &body); err != nil {
			writeWebError(w, http.StatusBadRequest, "invalid request body")
			return
		}
		rec, err := svc.CreateRecording(r.Context(), body.Title, body.Context, body.Template, body.Language)
		if err != nil {
			writeEggyFlowFailure(w, err)
			return
		}
		writeJSON(w, eggyFlowRecording(rec))
	}
}

func eggyFlowGet(svc EggyFlowService) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		detail, err := svc.Detail(r.Context(), r.PathValue("id"))
		if err != nil {
			writeEggyFlowFailure(w, err)
			return
		}
		writeJSON(w, eggyFlowDetail(detail))
	}
}

func eggyFlowPatch(svc EggyFlowService) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Title    *string `json:"title"`
			Context  *string `json:"context"`
			Template *string `json:"template"`
		}
		if err := decodeStrictJSONBody(w, r, &body); err != nil {
			writeWebError(w, http.StatusBadRequest, "invalid request body")
			return
		}
		rec, err := svc.PatchRecording(r.Context(), r.PathValue("id"), body.Title, body.Context, body.Template)
		if err != nil {
			writeEggyFlowFailure(w, err)
			return
		}
		writeJSON(w, eggyFlowRecording(rec))
	}
}

func eggyFlowDelete(svc EggyFlowService) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		rec, err := svc.DeleteRecording(r.Context(), r.PathValue("id"))
		if err != nil {
			writeEggyFlowFailure(w, err)
			return
		}
		writeJSON(w, eggyFlowRecording(rec))
	}
}

func eggyFlowAudio(svc EggyFlowService) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		file, rec, err := svc.AudioFile(r.Context(), r.PathValue("id"))
		if err != nil {
			writeEggyFlowFailure(w, err)
			return
		}
		defer file.Close()
		info, err := file.Stat()
		if err != nil {
			writeWebError(w, http.StatusInternalServerError, "could not read recording")
			return
		}
		if rec.AudioMIME != "" {
			w.Header().Set("Content-Type", rec.AudioMIME)
		}
		disposition := "inline"
		if r.URL.Query().Get("download") == "1" {
			disposition = "attachment"
		}
		w.Header().Set("Content-Disposition", disposition+`; filename="recording.`+audioExtension(rec.AudioMIME)+`"`)
		http.ServeContent(w, r, "recording."+audioExtension(rec.AudioMIME), rec.CreatedAt, file)
		_ = info
	}
}

func audioExtension(mediaType string) string {
	switch mediaType {
	case "audio/ogg":
		return "ogg"
	case "audio/mp4":
		return "m4a"
	default:
		return "webm"
	}
}

func eggyFlowPrep(svc EggyFlowService) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		artifact, err := svc.GeneratePrep(r.Context(), r.PathValue("id"))
		if err != nil {
			writeEggyFlowFailure(w, err)
			return
		}
		writeJSON(w, eggyFlowArtifactJSON{Body: artifact.Body, ModelAlias: artifact.ModelAlias, CostUSD: artifact.CostUSD, CreatedAt: artifact.CreatedAt})
	}
}

func eggyFlowCapture(svc EggyFlowService) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		seq, err := strconv.Atoi(r.PathValue("seq"))
		if err != nil || seq < 0 {
			writeWebError(w, http.StatusBadRequest, "capture sequence must be a non-negative whole number")
			return
		}
		data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 16<<20))
		if err != nil {
			writeWebError(w, http.StatusBadRequest, "capture part is too large or unreadable")
			return
		}
		rec, err := svc.UploadCapturePart(r.Context(), r.PathValue("id"), seq, r.Header.Get("Content-Type"), data)
		if err != nil {
			writeEggyFlowFailure(w, err)
			return
		}
		writeJSON(w, eggyFlowRecording(rec))
	}
}

func eggyFlowHeartbeat(svc EggyFlowService) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if err := svc.Heartbeat(r.Context(), r.PathValue("id")); err != nil {
			writeEggyFlowFailure(w, err)
			return
		}
		writeJSON(w, map[string]any{"ok": true})
	}
}

func eggyFlowFinish(svc EggyFlowService) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		rec, err := svc.Finish(r.Context(), r.PathValue("id"))
		if err != nil {
			writeEggyFlowFailure(w, err)
			return
		}
		writeJSON(w, eggyFlowRecording(rec))
	}
}

func eggyFlowTranscribe(svc EggyFlowService) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		rec, err := svc.RetryTranscription(r.Context(), r.PathValue("id"))
		if err != nil {
			writeEggyFlowFailure(w, err)
			return
		}
		writeJSON(w, eggyFlowRecording(rec))
	}
}

func eggyFlowSummary(svc EggyFlowService) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		artifact, err := svc.GenerateSummary(r.Context(), r.PathValue("id"))
		if err != nil {
			writeEggyFlowFailure(w, err)
			return
		}
		writeJSON(w, eggyFlowArtifactJSON{Body: artifact.Body, ModelAlias: artifact.ModelAlias, CostUSD: artifact.CostUSD, CreatedAt: artifact.CreatedAt})
	}
}

func eggyFlowSpeakers(svc EggyFlowService) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Speakers []eggyFlowSpeakerJSON `json:"speakers"`
		}
		if err := decodeStrictJSONBody(w, r, &body); err != nil {
			writeWebError(w, http.StatusBadRequest, "invalid request body")
			return
		}
		id := r.PathValue("id")
		speakers := make([]ports.EggyFlowSpeaker, 0, len(body.Speakers))
		for _, sp := range body.Speakers {
			speakers = append(speakers, ports.EggyFlowSpeaker{
				RecordingID: id, PartIndex: sp.PartIndex, LocalSpeaker: sp.LocalSpeaker, CanonicalID: sp.CanonicalID, DisplayName: sp.DisplayName,
			})
		}
		if err := svc.UpdateSpeakers(r.Context(), id, speakers); err != nil {
			writeEggyFlowFailure(w, err)
			return
		}
		writeJSON(w, map[string]any{"ok": true})
	}
}

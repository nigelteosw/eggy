// Package openrouter is Eggy's batch speech-to-text adapter for OpenRouter's
// dedicated transcription endpoint. Wire types and the API key stay here; the
// extension talks only to ports.SpeechToText.
package openrouter

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/nigelteosw/eggy/internal/ports"
)

const (
	defaultModelPath = "/audio/transcriptions"
	maxAudioBytes    = 32 << 20
	maxAttempts      = 3
)

// Adapter implements ports.SpeechToText and ports.SpeechToTextCatalog.
type Adapter struct {
	baseURL string
	apiKey  string
	http    *http.Client
	// retryDelay is a package test seam; production uses the default.
	retryDelay time.Duration
}

var _ ports.SpeechToText = (*Adapter)(nil)
var _ ports.SpeechToTextCatalog = (*Adapter)(nil)

// New builds an adapter for a configured OpenRouter provider. baseURL is the
// provider's own base URL (typically https://openrouter.ai/api/v1) and apiKey
// is resolved from that provider's api_key_env by config/bootstrap.
func New(baseURL, apiKey string, client *http.Client) *Adapter {
	if client == nil {
		client = http.DefaultClient
	}
	return &Adapter{baseURL: strings.TrimRight(strings.TrimSpace(baseURL), "/"), apiKey: apiKey, http: client, retryDelay: 300 * time.Millisecond}
}

// APIError is a classified provider refusal. Retryable is decided here so the
// service need not interpret provider bodies.
type APIError struct {
	Status    int
	Message   string
	Retryable bool
}

func (e *APIError) Error() string {
	if e.Status > 0 {
		return fmt.Sprintf("speech provider returned HTTP %d: %s", e.Status, e.Message)
	}
	return "speech provider: " + e.Message
}

type transcriptionRequest struct {
	Model                string          `json:"model"`
	InputAudio           transcriptAudio `json:"input_audio"`
	Language             string          `json:"language,omitempty"`
	Prompt               string          `json:"prompt,omitempty"`
	Keyterms             []string        `json:"keyterms,omitempty"`
	ResponseFormat       string          `json:"response_format"`
	TimestampGranularity []string        `json:"timestamp_granularities,omitempty"`
	Diarize              bool            `json:"diarize,omitempty"`
}

type transcriptAudio struct {
	Data   string `json:"data"`
	Format string `json:"format"`
}

type transcriptionResponse struct {
	Text     string  `json:"text"`
	Language string  `json:"language"`
	Duration float64 `json:"duration"`
	Segments []struct {
		Start   float64 `json:"start"`
		End     float64 `json:"end"`
		Text    string  `json:"text"`
		Speaker *int    `json:"speaker"`
	} `json:"segments"`
	Usage struct {
		Seconds float64 `json:"seconds"`
		Cost    float64 `json:"cost"`
	} `json:"usage"`
	Model string `json:"model"`
}

// Transcribe sends one batch audio part to OpenRouter. It retries only
// transient failures (network/timeout, 429, 5xx) and never retries a 4xx.
func (a *Adapter) Transcribe(ctx context.Context, req ports.SpeechToTextRequest) (ports.SpeechToTextResult, error) {
	if strings.TrimSpace(req.Model) == "" {
		return ports.SpeechToTextResult{}, &APIError{Status: http.StatusBadRequest, Message: "model is required"}
	}
	if len(req.Audio) == 0 {
		return ports.SpeechToTextResult{}, &APIError{Status: http.StatusBadRequest, Message: "audio is empty"}
	}
	if len(req.Audio) > maxAudioBytes {
		return ports.SpeechToTextResult{}, &APIError{Status: http.StatusRequestEntityTooLarge, Message: fmt.Sprintf("audio part is %d bytes, over the %d byte limit", len(req.Audio), maxAudioBytes)}
	}
	format := strings.ToLower(strings.TrimSpace(req.Format))
	if format == "" {
		format = "wav"
	}
	body := transcriptionRequest{
		Model: req.Model,
		InputAudio: transcriptAudio{
			Data:   base64.StdEncoding.EncodeToString(req.Audio),
			Format: format,
		},
		Language: req.Language, Prompt: req.Prompt, Keyterms: req.Keyterms,
		ResponseFormat: "verbose_json", TimestampGranularity: []string{"segment"}, Diarize: req.Diarize,
	}
	payload, err := json.Marshal(body)
	if err != nil {
		return ports.SpeechToTextResult{}, err
	}
	var lastErr error
	for attempt := 0; attempt < maxAttempts; attempt++ {
		if attempt > 0 {
			select {
			case <-ctx.Done():
				return ports.SpeechToTextResult{}, ctx.Err()
			case <-time.After(a.retryDelay * time.Duration(attempt)):
			}
		}
		result, err := a.once(ctx, payload)
		if err == nil {
			return result, nil
		}
		lastErr = err
		var apiErr *APIError
		if !errorsAs(err, &apiErr) || !apiErr.Retryable {
			return ports.SpeechToTextResult{}, err
		}
	}
	return ports.SpeechToTextResult{}, lastErr
}

func errorsAs(err error, target **APIError) bool {
	e, ok := err.(*APIError)
	if ok {
		*target = e
	}
	return ok
}

func (a *Adapter) once(ctx context.Context, payload []byte) (ports.SpeechToTextResult, error) {
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, a.baseURL+defaultModelPath, bytes.NewReader(payload))
	if err != nil {
		return ports.SpeechToTextResult{}, err
	}
	httpReq.Header.Set("Authorization", "Bearer "+a.apiKey)
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("X-OpenRouter-Title", "Eggy")
	resp, err := a.http.Do(httpReq)
	if err != nil {
		if ctx.Err() != nil {
			return ports.SpeechToTextResult{}, ctx.Err()
		}
		return ports.SpeechToTextResult{}, &APIError{Message: err.Error(), Retryable: true}
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return ports.SpeechToTextResult{}, &APIError{Message: err.Error(), Retryable: true}
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		message := providerMessage(raw)
		retryable := resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= 500
		return ports.SpeechToTextResult{}, &APIError{Status: resp.StatusCode, Message: message, Retryable: retryable}
	}
	var parsed transcriptionResponse
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return ports.SpeechToTextResult{}, &APIError{Status: resp.StatusCode, Message: "could not decode transcription response", Retryable: true}
	}
	out := ports.SpeechToTextResult{
		Text: parsed.Text, Language: parsed.Language, Duration: parsed.Duration, Model: parsed.Model,
		UsageSeconds: parsed.Usage.Seconds, UsageCost: parsed.Usage.Cost,
	}
	if out.UsageSeconds == 0 {
		out.UsageSeconds = parsed.Duration
	}
	if out.Duration == 0 {
		out.Duration = parsed.Usage.Seconds
	}
	for _, seg := range parsed.Segments {
		speaker := -1
		if seg.Speaker != nil {
			speaker = *seg.Speaker
		}
		out.Segments = append(out.Segments, ports.SpeechToTextSegment{
			StartMS: int64(seg.Start * 1000), EndMS: int64(seg.End * 1000), Speaker: speaker, Text: strings.TrimSpace(seg.Text),
		})
	}
	if len(out.Segments) == 0 && strings.TrimSpace(out.Text) != "" {
		endMS := int64(out.Duration * 1000)
		if endMS <= 0 {
			endMS = 1000
		}
		out.Segments = []ports.SpeechToTextSegment{{StartMS: 0, EndMS: endMS, Speaker: -1, Text: strings.TrimSpace(out.Text)}}
	}
	return out, nil
}

func providerMessage(raw []byte) string {
	var body struct {
		Error struct {
			Message string `json:"message"`
		} `json:"error"`
		Message string `json:"message"`
	}
	if json.Unmarshal(raw, &body) == nil {
		if body.Error.Message != "" {
			return body.Error.Message
		}
		if body.Message != "" {
			return body.Message
		}
	}
	text := strings.TrimSpace(string(raw))
	if len(text) > 400 {
		text = text[:400]
	}
	if text == "" {
		text = "empty error response"
	}
	return text
}

type transcriptionModelsResponse struct {
	Data []transcriptionModel `json:"data"`
	// Some deployments return the list under "models".
	Models []transcriptionModel `json:"models"`
}

type transcriptionModel struct {
	ID               string                  `json:"id"`
	Name             string                  `json:"name"`
	OutputModalities []transcriptionModality `json:"output_modalities"`
	Endpoints        []transcriptionEndpoint `json:"endpoints"`
}

type transcriptionEndpoint struct {
	OutputModalities []transcriptionModality `json:"output_modalities"`
}

type transcriptionModality struct {
	Type                string                     `json:"type"`
	SupportedParameters map[string]json.RawMessage `json:"supported_parameters"`
}

// ListTranscriptionModels asks OpenRouter's transcription catalog for models
// and the capabilities the models section uses to warn about speaker support.
func (a *Adapter) ListTranscriptionModels(ctx context.Context) ([]ports.SpeechToTextModel, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, a.baseURL+defaultModelPath+"/models", nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+a.apiKey)
	req.Header.Set("X-OpenRouter-Title", "Eggy")
	resp, err := a.http.Do(req)
	if err != nil {
		return nil, &APIError{Message: err.Error()}
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, &APIError{Status: resp.StatusCode, Message: providerMessage(raw), Retryable: resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= 500}
	}
	var parsed transcriptionModelsResponse
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return nil, fmt.Errorf("decode transcription models: %w", err)
	}
	models := parsed.Data
	if len(models) == 0 {
		models = parsed.Models
	}
	out := make([]ports.SpeechToTextModel, 0, len(models))
	for _, model := range models {
		modalities := model.OutputModalities
		if len(modalities) == 0 {
			for _, endpoint := range model.Endpoints {
				modalities = append(modalities, endpoint.OutputModalities...)
			}
		}
		entry := ports.SpeechToTextModel{ID: model.ID, Name: model.Name}
		for _, modality := range modalities {
			if modality.Type != "" && modality.Type != "transcription" {
				continue
			}
			params := modality.SupportedParameters
			if _, ok := params["diarize"]; ok {
				entry.Diarize = true
			}
			if _, ok := params["keyterms"]; ok {
				entry.Keyterms = true
			}
			if _, ok := params["timestamps"]; ok {
				entry.Timestamps = true
			}
			if raw, ok := params["timestamp_granularities"]; ok && strings.Contains(string(raw), "segment") {
				entry.Timestamps = true
			}
			if raw, ok := params["response_format"]; ok && strings.Contains(string(raw), "verbose_json") {
				entry.Timestamps = true
			}
		}
		out = append(out, entry)
	}
	return out, nil
}

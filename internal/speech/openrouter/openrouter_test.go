package openrouter

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nigelteosw/eggy/internal/ports"
)

func TestTranscribeSendsBatchAudioAndParsesDiarizedSegments(t *testing.T) {
	var got map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/audio/transcriptions" || r.Method != http.MethodPost {
			t.Fatalf("request = %s %s", r.Method, r.URL.Path)
		}
		if r.Header.Get("Authorization") != "Bearer secret-key" {
			t.Fatalf("authorization = %q", r.Header.Get("Authorization"))
		}
		body, _ := io.ReadAll(r.Body)
		if err := json.Unmarshal(body, &got); err != nil {
			t.Fatal(err)
		}
		io.WriteString(w, `{"text":"Hello class","language":"en","duration":12.5,"model":"openai/whisper-1",
			"segments":[{"start":0.0,"end":4.2,"text":"Hello class","speaker":0},{"start":4.2,"end":8.0,"text":"Welcome","speaker":1}],
			"usage":{"seconds":12.5,"cost":0.01}}`)
	}))
	defer server.Close()
	adapter := New(server.URL, "secret-key", server.Client())
	adapter.retryDelay = time.Millisecond
	result, err := adapter.Transcribe(context.Background(), ports.SpeechToTextRequest{
		Model: "openai/whisper-1", Audio: []byte("RIFFfake"), Format: "wav", Language: "en", Diarize: true, Prompt: "previous", Keyterms: []string{"Eggy"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if got["model"] != "openai/whisper-1" || got["response_format"] != "verbose_json" || got["diarize"] != true {
		t.Fatalf("body = %#v", got)
	}
	audio := got["input_audio"].(map[string]any)
	if audio["format"] != "wav" || audio["data"] == "" {
		t.Fatalf("input_audio = %#v", audio)
	}
	if len(result.Segments) != 2 || result.Segments[0].Speaker != 0 || result.Segments[1].Speaker != 1 || result.Segments[1].StartMS != 4200 {
		t.Fatalf("segments = %+v", result.Segments)
	}
	if result.UsageCost != 0.01 || result.Duration != 12.5 || result.Language != "en" {
		t.Fatalf("result = %+v", result)
	}
}

func TestTranscribeRetriesTransientFailuresButNot400(t *testing.T) {
	var attempts int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := atomic.AddInt32(&attempts, 1)
		if n < 3 {
			w.WriteHeader(http.StatusInternalServerError)
			io.WriteString(w, `{"error":{"message":"busy"}}`)
			return
		}
		io.WriteString(w, `{"text":"ok","segments":[{"start":0,"end":1,"text":"ok"}]}`)
	}))
	defer server.Close()
	adapter := New(server.URL, "k", server.Client())
	adapter.retryDelay = time.Millisecond
	if _, err := adapter.Transcribe(context.Background(), ports.SpeechToTextRequest{Model: "m", Audio: []byte("a"), Format: "wav"}); err != nil {
		t.Fatalf("transient failure should retry: %v", err)
	}
	if atomic.LoadInt32(&attempts) != 3 {
		t.Fatalf("attempts = %d, want 3", attempts)
	}

	attempts = 0
	bad := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&attempts, 1)
		w.WriteHeader(http.StatusBadRequest)
		io.WriteString(w, `{"error":{"message":"model does not support diarize"}}`)
	}))
	defer bad.Close()
	adapter = New(bad.URL, "k", bad.Client())
	adapter.retryDelay = time.Millisecond
	if _, err := adapter.Transcribe(context.Background(), ports.SpeechToTextRequest{Model: "m", Audio: []byte("a"), Format: "wav", Diarize: true}); err == nil || !strings.Contains(err.Error(), "diarize") {
		t.Fatalf("err = %v", err)
	}
	if atomic.LoadInt32(&attempts) != 1 {
		t.Fatalf("400 was retried %d times", attempts)
	}
}

func TestListTranscriptionModelsReportsCapabilities(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/audio/transcriptions/models" {
			t.Fatalf("path = %s", r.URL.Path)
		}
		io.WriteString(w, `{"data":[
			{"id":"openai/gpt-4o-transcribe-diarize","name":"Diarize","output_modalities":[{"type":"transcription","supported_parameters":{"response_format":{"type":"enum","values":["json","verbose_json"]},"timestamp_granularities":{"type":"array"},"diarize":{"type":"boolean"},"keyterms":{"type":"array"}}}]},
			{"id":"plain/whisper","name":"Plain","output_modalities":[{"type":"transcription","supported_parameters":{"response_format":{"type":"enum","values":["json"]}}}]}
		]}`)
	}))
	defer server.Close()
	adapter := New(server.URL, "k", server.Client())
	models, err := adapter.ListTranscriptionModels(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(models) != 2 || !models[0].Diarize || !models[0].Timestamps || !models[0].Keyterms || models[1].Diarize || models[1].Timestamps {
		t.Fatalf("models = %+v", models)
	}
}

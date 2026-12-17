package bootstrap

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nigelteosw/eggy/internal/config"
)

func newEggyFlowTestApp(t *testing.T) *App {
	t.Helper()
	var transcriptionCalls int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/audio/transcriptions" {
			http.NotFound(w, r)
			return
		}
		atomic.AddInt32(&transcriptionCalls, 1)
		io.WriteString(w, `{"text":"Hello from the lecture","language":"en","duration":120,
			"segments":[{"start":0,"end":2,"text":"Hello from the lecture","speaker":0}],
			"usage":{"seconds":120,"cost":0.02}}`)
	}))
	t.Cleanup(server.Close)
	dir := t.TempDir()
	configPath := filepath.Join(dir, "config.yaml")
	body := `data_dir: ` + dir + `
server:
  public_base_url: https://eggy.example
accounts:
  - id: nigel
web:
  password_account_id: nigel
agent:
  default_model: model
  timezone: Asia/Singapore
providers:
  openrouter:
    adapter: openai_compatible
    base_url: https://openrouter.ai/api/v1
    api_key_env: OPENROUTER_API_KEY
models:
  model:
    provider: openrouter
    model: model-id
eggyflow:
  enabled: true
  provider: openrouter
  model: openai/whisper-1
  language: en
repositories: []
runner:
  root: ` + filepath.Join(dir, "runs") + `
  timeout: 5m
  retention: 15m
  max_output_bytes: 1048576
  allowed_env: [PATH]
`
	if err := os.WriteFile(configPath, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	getenv := func(key string) string {
		return map[string]string{
			"EGGY_UI_USER_EMAIL": "owner@example.com", "EGGY_UI_PASSWORD": "operator-password",
			"OPENROUTER_API_KEY": "openrouter-key", "EGGY_ENCRYPTION_KEY": strings.Repeat("A", 43) + "=",
		}[key]
	}
	cfg, secrets, err := config.LoadConfig(configPath, getenv)
	if err != nil {
		t.Fatal(err)
	}
	app, err := NewApp(cfg, secrets, AppOptions{FakeAdapters: true, ConfigPath: configPath, Getenv: getenv, ProviderBaseURLs: map[string]string{"openrouter": server.URL}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = app.database.Close() })
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		_ = app.eggyFlow.Run(ctx)
		close(done)
	}()
	t.Cleanup(func() {
		cancel()
		<-done
	})
	return app
}

func TestEggyFlowEndToEndSavesAudioAndTranscribes(t *testing.T) {
	app := newEggyFlowTestApp(t)
	if app.eggyFlow == nil {
		t.Fatal("EggyFlow worker is not wired")
	}
	cookie := loginThrough(t, app, "owner@example.com", "operator-password")
	if cookie == nil {
		t.Fatal("could not sign in")
	}
	_, csrf := sessionOf(t, app, cookie)
	if features := sessionFeatures(t, app, cookie); !slices.Contains(features, "eggyflow") {
		t.Fatalf("features = %v", features)
	}
	created := apiCall(t, app, cookie, csrf, http.MethodPost, "/api/eggyflow/recordings", `{"title":"Lecture 1","context":"organic chemistry","template":"lecture","language":"en"}`)
	if created.Code != http.StatusOK {
		t.Fatalf("create status=%d body=%s", created.Code, created.Body.String())
	}
	var rec struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(created.Body.Bytes(), &rec); err != nil || rec.ID == "" {
		t.Fatalf("created = %s err=%v", created.Body.String(), err)
	}
	for seq, chunk := range []string{"first-audio-", "second-audio"} {
		request := httptest.NewRequest(http.MethodPut, "/api/eggyflow/recordings/"+rec.ID+"/capture/"+string(rune('0'+seq)), strings.NewReader(chunk))
		request.Header.Set("Content-Type", "audio/webm;codecs=opus")
		request.AddCookie(cookie)
		request.Header.Set("X-Eggy-CSRF", csrf)
		response := httptest.NewRecorder()
		app.Handler().ServeHTTP(response, request)
		if response.Code != http.StatusOK {
			t.Fatalf("upload %d status=%d body=%s", seq, response.Code, response.Body.String())
		}
	}
	finished := apiCall(t, app, cookie, csrf, http.MethodPost, "/api/eggyflow/recordings/"+rec.ID+"/finish", "{}")
	if finished.Code != http.StatusOK {
		t.Fatalf("finish status=%d body=%s", finished.Code, finished.Body.String())
	}
	var detail struct {
		Recording struct {
			Status string `json:"status"`
			Error  string `json:"error"`
		} `json:"recording"`
		AudioAvailable bool `json:"audio_available"`
		Segments       []struct {
			Text    string `json:"text"`
			Speaker string `json:"speaker"`
		} `json:"segments"`
		Summary *struct {
			Body string `json:"body"`
		} `json:"summary"`
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		response := apiCall(t, app, cookie, csrf, http.MethodGet, "/api/eggyflow/recordings/"+rec.ID, "")
		if response.Code != http.StatusOK {
			t.Fatalf("detail status=%d body=%s", response.Code, response.Body.String())
		}
		if err := json.Unmarshal(response.Body.Bytes(), &detail); err != nil {
			t.Fatal(err)
		}
		if detail.Recording.Status == "ready" || detail.Recording.Status == "failed" || time.Now().After(deadline) {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if detail.Recording.Status != "ready" || detail.Recording.Error != "" {
		t.Fatalf("detail = %+v", detail.Recording)
	}
	if !detail.AudioAvailable || len(detail.Segments) != 1 || detail.Segments[0].Text != "Hello from the lecture" || detail.Segments[0].Speaker == "" {
		t.Fatalf("detail = %+v", detail)
	}
	if detail.Summary == nil || detail.Summary.Body == "" {
		t.Fatalf("summary missing: %+v", detail.Summary)
	}
	// Saved original audio is retained and downloadable via the account route.
	audio := apiCall(t, app, cookie, csrf, http.MethodGet, "/api/eggyflow/recordings/"+rec.ID+"/audio", "")
	if audio.Code != http.StatusOK || audio.Body.String() != "first-audio-second-audio" {
		t.Fatalf("audio status=%d body=%q", audio.Code, audio.Body.String())
	}
}

package panel

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nigelteosw/eggy/internal/config"
	"github.com/nigelteosw/eggy/internal/ports"
)

type fakeEggyFlow struct {
	recording  ports.EggyFlowRecording
	list       []ports.EggyFlowRecording
	detail     ports.EggyFlowDetail
	artifact   ports.EggyFlowArtifact
	audioPath  string
	audioErr   error
	account    string
	title      string
	speakers   []ports.EggyFlowSpeaker
	uploadSeq  int
	uploadMIME string
	uploadLen  int
	finishID   string
	prepID     string
	summaryID  string
	patchTitle *string
	deleteID   string
	err        error
}

func (f *fakeEggyFlow) note(ctx context.Context) {
	if p, err := ports.PrincipalFromContext(ctx); err == nil {
		f.account = p.AccountID
	}
}
func (f *fakeEggyFlow) ListRecordings(ctx context.Context) ([]ports.EggyFlowRecording, error) {
	f.note(ctx)
	return f.list, f.err
}
func (f *fakeEggyFlow) CreateRecording(ctx context.Context, title, contextText, template, language string) (ports.EggyFlowRecording, error) {
	f.note(ctx)
	f.title = title
	if f.err != nil {
		return ports.EggyFlowRecording{}, f.err
	}
	return ports.EggyFlowRecording{ID: "r1", Title: title, Context: contextText, Template: template, Language: language, Status: ports.EggyFlowStateDraft, CreatedAt: time.Now(), UpdatedAt: time.Now()}, nil
}
func (f *fakeEggyFlow) PatchRecording(ctx context.Context, id string, title, contextText, template *string) (ports.EggyFlowRecording, error) {
	f.note(ctx)
	f.patchTitle = title
	return ports.EggyFlowRecording{ID: id, Title: *title, Status: ports.EggyFlowStateDraft}, f.err
}
func (f *fakeEggyFlow) DeleteRecording(ctx context.Context, id string) (ports.EggyFlowRecording, error) {
	f.note(ctx)
	f.deleteID = id
	return ports.EggyFlowRecording{ID: id}, f.err
}
func (f *fakeEggyFlow) UploadCapturePart(ctx context.Context, recordingID string, seq int, mediaType string, data []byte) (ports.EggyFlowRecording, error) {
	f.note(ctx)
	f.uploadSeq, f.uploadMIME, f.uploadLen = seq, mediaType, len(data)
	if f.err != nil {
		return ports.EggyFlowRecording{}, f.err
	}
	return ports.EggyFlowRecording{ID: recordingID, Status: ports.EggyFlowStatusRecording}, nil
}
func (f *fakeEggyFlow) Heartbeat(ctx context.Context, id string) error { f.note(ctx); return f.err }
func (f *fakeEggyFlow) Finish(ctx context.Context, id string) (ports.EggyFlowRecording, error) {
	f.note(ctx)
	f.finishID = id
	if f.err != nil {
		return ports.EggyFlowRecording{}, f.err
	}
	return ports.EggyFlowRecording{ID: id, Status: ports.EggyFlowStateQueued}, nil
}
func (f *fakeEggyFlow) RetryTranscription(ctx context.Context, id string) (ports.EggyFlowRecording, error) {
	f.note(ctx)
	return ports.EggyFlowRecording{ID: id, Status: ports.EggyFlowStateQueued}, f.err
}
func (f *fakeEggyFlow) Detail(ctx context.Context, id string) (ports.EggyFlowDetail, error) {
	f.note(ctx)
	if f.err != nil {
		return ports.EggyFlowDetail{}, f.err
	}
	d := f.detail
	if d.Recording.ID == "" {
		d.Recording = ports.EggyFlowRecording{ID: id, Title: "Lecture", Status: ports.EggyFlowStateReady}
	}
	return d, nil
}
func (f *fakeEggyFlow) UpdateSpeakers(ctx context.Context, id string, speakers []ports.EggyFlowSpeaker) error {
	f.note(ctx)
	f.speakers = speakers
	return f.err
}
func (f *fakeEggyFlow) GeneratePrep(ctx context.Context, id string) (ports.EggyFlowArtifact, error) {
	f.note(ctx)
	f.prepID = id
	return f.artifact, f.err
}
func (f *fakeEggyFlow) GenerateSummary(ctx context.Context, id string) (ports.EggyFlowArtifact, error) {
	f.note(ctx)
	f.summaryID = id
	return f.artifact, f.err
}
func (f *fakeEggyFlow) AudioFile(ctx context.Context, id string) (*os.File, ports.EggyFlowRecording, error) {
	f.note(ctx)
	if f.audioErr != nil {
		return nil, ports.EggyFlowRecording{}, f.audioErr
	}
	file, err := os.Open(f.audioPath)
	if err != nil {
		return nil, ports.EggyFlowRecording{}, err
	}
	return file, ports.EggyFlowRecording{ID: id, AudioMIME: "audio/webm", CreatedAt: time.Now()}, nil
}

type fakeVoiceModels struct {
	models   []VoiceModelInfo
	provider string
}

func (f *fakeVoiceModels) VoiceModels(_ context.Context, provider string) ([]VoiceModelInfo, error) {
	f.provider = provider
	return f.models, nil
}

func eggyFlowHandler(t *testing.T, svc EggyFlowService) (http.Handler, *http.Cookie) {
	t.Helper()
	webConfig := testWebConfig(t, time.Date(2026, 12, 17, 0, 0, 0, 0, time.UTC))
	if svc != nil {
		webConfig.EggyFlow = svc
	}
	handler := NewWebHandler("", webConfig)
	return handler, webLoginCookie(t, handler)
}

func TestEggyFlowRoutesMountOnlyWhenWiredAndReportFeature(t *testing.T) {
	for _, c := range []struct {
		name string
		svc  EggyFlowService
		want []string
	}{{"disabled", nil, []string{}}, {"enabled", &fakeEggyFlow{}, []string{"eggyflow"}}} {
		handler, cookie := eggyFlowHandler(t, c.svc)
		response := call(t, handler, cookie, http.MethodGet, "/api/session", "")
		var body struct {
			Features []string `json:"features"`
		}
		if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil {
			t.Fatal(err)
		}
		if strings.Join(body.Features, ",") != strings.Join(c.want, ",") {
			t.Fatalf("%s features=%v want=%v", c.name, body.Features, c.want)
		}
		routes := []struct{ method, path string }{
			{http.MethodGet, "/api/eggyflow/recordings"},
			{http.MethodPost, "/api/eggyflow/recordings"},
			{http.MethodGet, "/api/eggyflow/recordings/x"},
			{http.MethodGet, "/api/eggyflow/recordings/x/audio"},
		}
		for _, route := range routes {
			got := call(t, handler, cookie, route.method, route.path, "")
			if c.svc == nil && got.Code == http.StatusOK {
				t.Errorf("%s %s answered 200 while disabled", route.method, route.path)
			}
			if c.svc != nil && got.Code == http.StatusNotFound {
				t.Errorf("%s %s is not mounted while enabled", route.method, route.path)
			}
		}
	}
}

func TestEggyFlowRoutesUseSessionPrincipalAndStrictBodies(t *testing.T) {
	fake := &fakeEggyFlow{recording: ports.EggyFlowRecording{ID: "r1", Status: ports.EggyFlowStateFailed}}
	handler, cookie := eggyFlowHandler(t, fake)
	response := call(t, handler, cookie, http.MethodPost, "/api/eggyflow/recordings", `{"title":"Lecture","context":"c","template":"lecture","language":"en"}`)
	if response.Code != http.StatusOK || fake.account != "42" || fake.title != "Lecture" {
		t.Fatalf("create status=%d body=%s account=%q title=%q", response.Code, response.Body.String(), fake.account, fake.title)
	}
	bad := call(t, handler, cookie, http.MethodPost, "/api/eggyflow/recordings", `{"title":"Lecture","account_id":"other"}`)
	if bad.Code != http.StatusBadRequest {
		t.Fatalf("unknown field status=%d", bad.Code)
	}
	// Capture upload is raw audio and carries the content type.
	raw := httptest.NewRequest(http.MethodPut, "/api/eggyflow/recordings/r1/capture/3", strings.NewReader("abc"))
	raw.Header.Set("Content-Type", "audio/webm;codecs=opus")
	attachSession(raw, cookie)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, raw)
	if rec.Code != http.StatusOK || fake.uploadSeq != 3 || fake.uploadLen != 3 || fake.uploadMIME != "audio/webm;codecs=opus" || fake.account != "42" {
		t.Fatalf("capture status=%d body=%s seq=%d len=%d mime=%q", rec.Code, rec.Body.String(), fake.uploadSeq, fake.uploadLen, fake.uploadMIME)
	}
	// No session, no route.
	unauth := httptest.NewRecorder()
	handler.ServeHTTP(unauth, httptest.NewRequest(http.MethodGet, "/api/eggyflow/recordings", nil))
	if unauth.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated status=%d", unauth.Code)
	}
	// Missing CSRF refuses a write.
	noCSRF := httptest.NewRequest(http.MethodPost, "/api/eggyflow/recordings/r1/finish", strings.NewReader("{}"))
	attachSession(noCSRF, cookie)
	noCSRF.Header.Del(csrfHeader)
	denied := httptest.NewRecorder()
	handler.ServeHTTP(denied, noCSRF)
	if denied.Code != http.StatusForbidden {
		t.Fatalf("missing CSRF status=%d", denied.Code)
	}
	mapped := call(t, handler, cookie, http.MethodPost, "/api/eggyflow/recordings/r1/summary", `{}`)
	if mapped.Code != http.StatusOK {
		t.Fatalf("summary status=%d", mapped.Code)
	}
	// Errors map to statuses.
	fake.err = ports.ErrEggyFlowInvalid
	if got := call(t, handler, cookie, http.MethodPost, "/api/eggyflow/recordings", `{"title":"x"}`); got.Code != http.StatusBadRequest {
		t.Fatalf("invalid status=%d", got.Code)
	}
	fake.err = ports.ErrEggyFlowNotFound
	if got := call(t, handler, cookie, http.MethodGet, "/api/eggyflow/recordings/missing", ""); got.Code != http.StatusNotFound {
		t.Fatalf("not found status=%d", got.Code)
	}
	fake.err = errors.New("boom")
	if got := call(t, handler, cookie, http.MethodGet, "/api/eggyflow/recordings/r1", ""); got.Code != http.StatusInternalServerError {
		t.Fatalf("internal status=%d", got.Code)
	}
}

func TestEggyFlowAudioServesRangeAndDownload(t *testing.T) {
	path := filepath.Join(t.TempDir(), "recording.webm")
	if err := os.WriteFile(path, []byte("0123456789"), 0o600); err != nil {
		t.Fatal(err)
	}
	fake := &fakeEggyFlow{audioPath: path}
	handler, cookie := eggyFlowHandler(t, fake)
	req := httptest.NewRequest(http.MethodGet, "/api/eggyflow/recordings/r1/audio", nil)
	req.Header.Set("Range", "bytes=2-5")
	attachSession(req, cookie)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusPartialContent || rec.Body.String() != "2345" {
		t.Fatalf("range status=%d body=%q", rec.Code, rec.Body.String())
	}
	if rec.Header().Get("Content-Type") != "audio/webm" || !strings.Contains(rec.Header().Get("Content-Disposition"), "inline") {
		t.Fatalf("headers=%v", rec.Header())
	}
	req = httptest.NewRequest(http.MethodGet, "/api/eggyflow/recordings/r1/audio?download=1", nil)
	attachSession(req, cookie)
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if !strings.Contains(rec.Header().Get("Content-Disposition"), "attachment") {
		t.Fatalf("download disposition=%q", rec.Header().Get("Content-Disposition"))
	}
}

func TestModelsSettingsExposeDefaultImageAndVoiceSelectors(t *testing.T) {
	path := writeConfigFile(t, validConfig())
	if err := config.SetProvider(path, config.ProviderInput{Name: "openrouter", Adapter: "openai_compatible", BaseURL: "https://openrouter.ai/api/v1", APIKeyEnv: "OPENROUTER_API_KEY"}); err != nil {
		t.Fatal(err)
	}
	if err := config.SetModelAlias(path, config.ModelAliasInput{Alias: "painter", Provider: "openrouter", Model: "google/gemini-2.5-flash-image"}); err != nil {
		t.Fatal(err)
	}
	webConfig := testWebConfig(t, time.Date(2026, 12, 17, 0, 0, 0, 0, time.UTC))
	voice := &fakeVoiceModels{models: []VoiceModelInfo{{ID: "openai/whisper-1", Diarize: true}}}
	webConfig.VoiceModels = voice
	handler := NewWebHandler(path, webConfig)
	cookie := webLoginCookie(t, handler)

	request := httptest.NewRequest(http.MethodPost, "/api/config/models", strings.NewReader(`{"default_model":"painter"}`))
	attachSession(request, cookie)
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != http.StatusOK {
		t.Fatalf("default model status=%d body=%s", response.Code, response.Body.String())
	}
	request = httptest.NewRequest(http.MethodPost, "/api/config/models", strings.NewReader(`{"voice_model":"openai/whisper-1"}`))
	attachSession(request, cookie)
	response = httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != http.StatusOK {
		t.Fatalf("voice model status=%d body=%s", response.Code, response.Body.String())
	}
	if doc, _ := config.LoadDocument(path); doc.Agent.DefaultModel != "painter" || doc.EggyFlow.Model != "openai/whisper-1" {
		t.Fatalf("saved models = default %q voice %q", doc.Agent.DefaultModel, doc.EggyFlow.Model)
	}
	request = httptest.NewRequest(http.MethodGet, "/api/config/models", nil)
	attachSession(request, cookie)
	response = httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	body := response.Body.String()
	if !strings.Contains(body, `"label":"default_model","value":"painter"`) || !strings.Contains(body, `"label":"voice_model","value":"openai/whisper-1"`) {
		t.Fatalf("models section = %s", body)
	}
	request = httptest.NewRequest(http.MethodGet, "/api/config/models/voice?provider=openrouter", nil)
	attachSession(request, cookie)
	response = httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != http.StatusOK || voice.provider != "openrouter" || !strings.Contains(response.Body.String(), `"id":"openai/whisper-1"`) {
		t.Fatalf("voice models status=%d provider=%q body=%s", response.Code, voice.provider, response.Body.String())
	}
}

func TestEggyFlowConfigCardSavesAndReads(t *testing.T) {
	path := writeConfigFile(t, validConfig())
	if err := config.SetProvider(path, config.ProviderInput{Name: "openrouter", Adapter: "openai_compatible", BaseURL: "https://openrouter.ai/api/v1", APIKeyEnv: "OPENROUTER_API_KEY"}); err != nil {
		t.Fatal(err)
	}
	handler := NewWebHandler(path, testWebConfig(t, time.Date(2026, 12, 17, 0, 0, 0, 0, time.UTC)))
	cookie := webLoginCookie(t, handler)
	request := httptest.NewRequest(http.MethodPost, "/api/config/eggyflow", strings.NewReader(`{"enabled":"true","provider":"openrouter","model":"openai/whisper-1","language":"en"}`))
	attachSession(request, cookie)
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != http.StatusOK {
		t.Fatalf("save status=%d body=%s", response.Code, response.Body.String())
	}
	if doc, _ := config.LoadDocument(path); !doc.EggyFlow.Enabled || doc.EggyFlow.Model != "openai/whisper-1" || doc.EggyFlow.Language != "en" {
		t.Fatalf("saved eggyflow = %+v", doc.EggyFlow)
	}
	request = httptest.NewRequest(http.MethodGet, "/api/config/eggyflow", nil)
	attachSession(request, cookie)
	response = httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), `"label":"enabled","value":"true"`) || !strings.Contains(response.Body.String(), `"label":"model","value":"openai/whisper-1"`) {
		t.Fatalf("read status=%d body=%s", response.Code, response.Body.String())
	}
}

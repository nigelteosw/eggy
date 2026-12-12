package panel

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/nigelteosw/eggy/internal/ports"
)

type fakeMemoryDocs struct {
	user   string
	memory string
	err    error
}

func (f *fakeMemoryDocs) Load(context.Context) (ports.AgentContext, error) {
	if f.err != nil {
		return ports.AgentContext{}, f.err
	}
	return ports.AgentContext{User: f.user, Memory: f.memory}, nil
}

func (f *fakeMemoryDocs) ReplaceDocument(_ context.Context, document ports.ContextDocument, content string) error {
	if f.err != nil {
		return f.err
	}
	switch document {
	case ports.ContextUser:
		f.user = content
	case ports.ContextMemory:
		f.memory = content
	default:
		return errors.New("unexpected document: " + string(document))
	}
	return nil
}

func TestWebMemoryGetAndSet(t *testing.T) {
	store := &fakeMemoryDocs{
		user:   "# User\n\n- Prefers concise answers\n",
		memory: "# Memory\n\n- Working on Eggy\n",
	}
	webConfig := testWebConfig(t, time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	webConfig.Documents = store
	handler := NewWebHandler("", webConfig)
	cookie := webLoginCookie(t, handler)

	getReq := httptest.NewRequest(http.MethodGet, "/api/context/memory", nil)
	attachSession(getReq, cookie)
	getRes := httptest.NewRecorder()
	handler.ServeHTTP(getRes, getReq)
	if getRes.Code != http.StatusOK {
		t.Fatalf("GET status=%d body=%s", getRes.Code, getRes.Body.String())
	}
	var got memoryDocumentsPayload
	if err := json.Unmarshal(getRes.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.User != store.user || got.Memory != store.memory {
		t.Fatalf("got=%+v", got)
	}

	postReq := httptest.NewRequest(http.MethodPost, "/api/context/memory", strings.NewReader(`{"document":"memory","content":"# Memory\n\n- Updated\n"}`))
	attachSession(postReq, cookie)
	postRes := httptest.NewRecorder()
	handler.ServeHTTP(postRes, postReq)
	if postRes.Code != http.StatusOK {
		t.Fatalf("POST status=%d body=%s", postRes.Code, postRes.Body.String())
	}
	if store.memory != "# Memory\n\n- Updated\n" {
		t.Fatalf("memory=%q", store.memory)
	}

	badReq := httptest.NewRequest(http.MethodPost, "/api/context/memory", strings.NewReader(`{"document":"soul","content":"nope"}`))
	attachSession(badReq, cookie)
	badRes := httptest.NewRecorder()
	handler.ServeHTTP(badRes, badReq)
	if badRes.Code != http.StatusBadRequest {
		t.Fatalf("bad document status=%d", badRes.Code)
	}
}

package panel

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
)

type fakePreviewer struct {
	tools []MCPToolPreview
	err   error
}

func (f fakePreviewer) Preview(context.Context, string) ([]MCPToolPreview, error) {
	return f.tools, f.err
}

// passThrough mounts routes with no guard, for tests of the handlers alone.
func passThrough(mux *http.ServeMux) mounter {
	return func(pattern string, _ access, h http.HandlerFunc) { mux.Handle(pattern, h) }
}

func previewResponse(t *testing.T, previewer MCPPreviewer) *httptest.ResponseRecorder {
	t.Helper()
	mux := http.NewServeMux()
	registerMCPApprovalRoutes(passThrough(mux), "", previewer)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/config/mcp/example/preview", nil))
	return rec
}

func TestMCPPreviewListsTools(t *testing.T) {
	rec := previewResponse(t, fakePreviewer{tools: []MCPToolPreview{{Name: "read", Description: "Reads"}}})
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d", rec.Code)
	}
	var body struct {
		Tools []MCPToolPreview `json:"tools"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if len(body.Tools) != 1 || body.Tools[0].Name != "read" {
		t.Fatalf("tools = %+v", body.Tools)
	}
}

func TestMCPPreviewRestartIsConflict(t *testing.T) {
	rec := previewResponse(t, fakePreviewer{err: ErrMCPRestartRequired})
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), `"restart":true`) {
		t.Fatalf("status %d body %s", rec.Code, rec.Body.String())
	}
}

func TestMCPPreviewLoginIsConflict(t *testing.T) {
	rec := previewResponse(t, fakePreviewer{err: ErrMCPLoginRequired})
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), `"login":true`) {
		t.Fatalf("status %d body %s", rec.Code, rec.Body.String())
	}
}

// With no MCP manager (no server at boot), a newly added server needs a
// restart, and the preview route says so rather than answering 404.
func TestMCPPreviewWithoutAManagerAsksForARestart(t *testing.T) {
	mux := http.NewServeMux()
	registerMCPApprovalRoutes(passThrough(mux), "", nil)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/config/mcp/example/preview", nil))
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), `"restart":true`) {
		t.Fatalf("status %d body %s, want a restart instruction", rec.Code, rec.Body.String())
	}
}

func TestMCPApprovalRefusesUnknownServer(t *testing.T) {
	mux := http.NewServeMux()
	registerMCPApprovalRoutes(passThrough(mux), filepath.Join(t.TempDir(), "config.yaml"), nil)
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPut, "/api/config/mcp/missing/approval", strings.NewReader(`{"enabled":true,"require_approval":["read"]}`))
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusInternalServerError || strings.Contains(rec.Body.String(), "config.yaml") {
		t.Fatalf("status %d %s, want 500 without the file path for an unreadable config", rec.Code, rec.Body)
	}
}

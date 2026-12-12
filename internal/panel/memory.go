package panel

import (
	"net/http"

	"github.com/nigelteosw/eggy/internal/ports"
)

type memoryDocumentsPayload struct {
	User   string `json:"user"`
	Memory string `json:"memory"`
}

// newMemoryGetRoute returns the calling account's USER.md and MEMORY.md so the
// person can inspect and edit what Eggy remembers about them in the web panel.
func newMemoryGetRoute(docs ContextDocuments) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if docs == nil {
			writeWebError(w, http.StatusNotFound, "no memory documents are available")
			return
		}
		agentContext, err := docs.Load(r.Context())
		if err != nil {
			writeWebError(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeJSON(w, memoryDocumentsPayload{
			User:   agentContext.User,
			Memory: agentContext.Memory,
		})
	}
}

// newMemorySetRoute replaces the calling account's USER.md or MEMORY.md.
// No restart is needed: the next turn reads the updated file directly.
func newMemorySetRoute(docs ContextDocuments) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if docs == nil {
			writeWebError(w, http.StatusNotFound, "no memory documents are available")
			return
		}
		var body struct {
			Document string `json:"document"`
			Content  string `json:"content"`
		}
		if err := decodeJSONBody(w, r, &body); err != nil {
			writeWebError(w, http.StatusBadRequest, "invalid request body")
			return
		}
		var doc ports.ContextDocument
		switch body.Document {
		case "user":
			doc = ports.ContextUser
		case "memory":
			doc = ports.ContextMemory
		default:
			writeWebError(w, http.StatusBadRequest, "document must be user or memory")
			return
		}
		if err := docs.ReplaceDocument(r.Context(), doc, body.Content); err != nil {
			writeWebError(w, http.StatusBadRequest, err.Error())
			return
		}
		writeWebResult(w, webResult{State: webSuccess, Title: "Saved."})
	}
}

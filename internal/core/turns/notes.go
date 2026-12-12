package turns

import (
	"encoding/json"
	"fmt"
	"strings"
	"sync"

	"github.com/nigelteosw/eggy/internal/core/agent"
)

// noteLimits bound the "Noted" line: it sits under a reply on a phone, so it
// stays one short line however much a turn wrote.
const (
	noteMaxEntries = 3
	noteMaxRunes   = 80
	notePrefix     = "📝 Noted: "
)

// memoryNotes collects what a turn wrote to USER.md, MEMORY.md, and WATCH.md,
// so the person sees what was kept without the model announcing it. The model
// is told to curate silently -- an "I've noted that" in every reply is noise --
// and this line is the turn's account of the writes, drawn from the same tool
// events the trace records, so it cannot claim a write that did not happen.
//
// SOUL.md is left out because the model announces that change itself.
type memoryNotes struct {
	mu      sync.Mutex
	entries []string
}

// observe records one successful memory write. Events can arrive from tool
// calls running side by side, hence the lock.
func (n *memoryNotes) observe(event agent.Event) {
	if event.Kind != agent.EventToolEnd || event.Call.Name != "memory" || event.Err != nil {
		return
	}
	// The tool answers {"updated":true} only once the file was written; an
	// approval gate's "awaiting" answer or a refusal says something else.
	var output struct {
		Updated bool `json:"updated"`
	}
	if json.Unmarshal([]byte(event.Output), &output) != nil || !output.Updated {
		return
	}
	var input struct {
		Action  string `json:"action"`
		File    string `json:"file"`
		Text    string `json:"text"`
		OldText string `json:"old_text"`
	}
	if json.Unmarshal(event.Call.Arguments, &input) != nil {
		return
	}
	var entry string
	switch input.File {
	case "user", "memory":
		entry = input.Text
		if input.Action == "remove" {
			entry = "Forgot: " + input.OldText
		}
	case "watch":
		entry = "Watching: " + input.Text
		if input.Action == "remove" {
			entry = "Stopped watching: " + input.OldText
		}
	default:
		return
	}
	entry = shortenNote(entry)
	if entry == "" {
		return
	}
	n.mu.Lock()
	n.entries = append(n.entries, entry)
	n.mu.Unlock()
}

// line is the note shown under the reply, or "" when nothing was written.
func (n *memoryNotes) line() string {
	n.mu.Lock()
	defer n.mu.Unlock()
	if len(n.entries) == 0 {
		return ""
	}
	shown := n.entries[:min(len(n.entries), noteMaxEntries)]
	line := notePrefix + strings.Join(shown, " · ")
	if extra := len(n.entries) - len(shown); extra > 0 {
		line += fmt.Sprintf(" · and %d more", extra)
	}
	return line
}

func shortenNote(text string) string {
	runes := []rune(strings.Join(strings.Fields(text), " "))
	if len(runes) > noteMaxRunes {
		return strings.TrimSpace(string(runes[:noteMaxRunes])) + "…"
	}
	return string(runes)
}

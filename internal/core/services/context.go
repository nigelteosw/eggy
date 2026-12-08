package services

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"regexp"
	"slices"
	"strings"

	"github.com/nigelteosw/eggy/internal/ports"
)

var (
	credentialSectionPattern  = regexp.MustCompile(`(?i)(credential|password|secret|api[ _-]?key|token|private[ _-]?key)`)
	credentialContentPatterns = []*regexp.Regexp{
		regexp.MustCompile(`(?i)github_pat_[A-Za-z0-9_]+`),
		regexp.MustCompile(`(?i)\bgh[pousr]_[A-Za-z0-9_]+`),
		regexp.MustCompile(`(?i)\bbearer\s+\S+`),
		regexp.MustCompile(`(?i)\b(password|api[ _-]?key|token|secret)\s*[:=]\s*\S+`),
		regexp.MustCompile(`(?i)-----BEGIN [A-Z ]*PRIVATE KEY-----`),
	}
)

type SecretGuard struct{ active []string }

func NewSecretGuard(activeSecrets []string) *SecretGuard {
	active := make([]string, 0, len(activeSecrets))
	for _, secret := range activeSecrets {
		if strings.TrimSpace(secret) != "" {
			active = append(active, secret)
		}
	}
	// Longest first, so a secret that contains another is masked whole rather
	// than leaving its tail behind once the shorter one is replaced.
	slices.SortStableFunc(active, func(a, b string) int { return cmp.Compare(len(b), len(a)) })
	return &SecretGuard{active: active}
}

func (g *SecretGuard) Validate(section, content string) error {
	if credentialSectionPattern.MatchString(section) {
		return errors.New("context write rejected: section may contain a secret")
	}
	for _, pattern := range credentialContentPatterns {
		if pattern.MatchString(content) {
			return errors.New("context write rejected: content may contain a secret")
		}
	}
	for _, secret := range g.active {
		if strings.Contains(content, secret) {
			return errors.New("context write rejected: content contains an active secret")
		}
	}
	return nil
}

// Redact masks active secrets and generic credential-shaped substrings in
// content that must be persisted or displayed rather than rejected outright,
// such as implementation-run output that legitimately echoes shell output.
func (g *SecretGuard) Redact(content string) string {
	for _, secret := range g.active {
		content = strings.ReplaceAll(content, secret, "[redacted]")
	}
	for _, pattern := range credentialContentPatterns {
		content = pattern.ReplaceAllString(content, "[redacted]")
	}
	return content
}

const memoryToolDescription = `Curate durable memory across sessions. file "memory" holds reusable knowledge and conventions; file "user" holds stable owner preferences and profile facts; file "watch" holds what the owner asked you to keep an eye on between check-ins.
Actions: "add" appends a new entry (needs text); "replace" rewrites an existing entry (needs old_text and text); "remove" deletes one (needs old_text).
old_text matches an entry by substring and must identify exactly one. "memory" and "user" are already in your context, so there is no read action.
A watch entry is a thing to look at, never a thing with its own schedule. Anything that should happen at a particular time is a schedule: use the schedule tool, not this one.
file "soul" is SOUL.md, your identity, shared by everyone who uses Eggy. It is prose, so the only edit is "replace" with no old_text, and text becomes the whole new document.
Store only durable, verified facts. Never store credentials, transient chat, or unsupported assumptions.`

var memoryToolSchema = json.RawMessage(`{"type":"object","properties":{"action":{"type":"string","enum":["add","replace","remove"]},"file":{"type":"string","enum":["memory","user","watch","soul"]},"text":{"type":"string","minLength":1},"old_text":{"type":"string","minLength":1}},"required":["action","file"],"additionalProperties":false}`)

type memoryTool struct {
	store ports.ContextStore
	guard *SecretGuard
	// adminNames names who to ask when a user tries to rewrite SOUL.md.
	adminNames func() []string
}

// NewContextTools returns the agent's durable-memory tool surface: one tool
// over the context documents. USER.md, MEMORY.md and WATCH.md are edited an
// entry at a time; SOUL.md is rewritten whole, when the owner asks for a
// change in how Eggy behaves -- by an admin only, since it is shared.
// adminNames says who a user is pointed at; nil names nobody.
func NewContextTools(store ports.ContextStore, guard *SecretGuard, adminNames func() []string) []ports.Tool {
	if guard == nil {
		guard = NewSecretGuard(nil)
	}
	return []ports.Tool{memoryTool{store: store, guard: guard, adminNames: adminNames}}
}

// RefuseCall refuses a user's rewrite of SOUL.md, before the approval gate
// could ask anyone about it. Every other file is the caller's own.
func (t memoryTool) RefuseCall(ctx context.Context, raw json.RawMessage) error {
	var input struct {
		File string `json:"file"`
	}
	if json.Unmarshal(raw, &input) != nil || input.File != "soul" || ports.IsAdmin(ctx) {
		return nil
	}
	var names []string
	if t.adminNames != nil {
		names = t.adminNames()
	}
	return errors.New(ports.AdminRefusal(names))
}

func (t memoryTool) Definition() ports.ToolDefinition {
	// Every action writes -- add, replace and remove are the whole surface, and
	// the files are already in context so there is nothing to read -- but every
	// write lands in a document the owner reads in the prompt and can edit
	// directly, and nowhere else. That is ports.InternalTool: normal mode lets
	// it through and strict still asks.
	//
	// SOUL.md is shared, so other accounts see a rewrite -- but only an admin
	// may make one (RefuseCall turns a user away before any approval), every
	// admin can already edit it directly in the panel, the policy has the
	// agent announce the change, and unprompted turns cannot reach it. See
	// AGENTS.md.
	return ports.ToolDefinition{Name: "memory", Description: memoryToolDescription, Schema: memoryToolSchema, Effect: ports.InternalTool()}
}

// memoryAppendDescription and memoryAppendSchema are memory as a turn granted
// only "add" sees it: appending an entry, and nothing that rewrites or removes
// what is already there. SOUL.md is left out because it is never appended to.
const memoryAppendDescription = `Append a durable entry to memory. file "memory" holds reusable knowledge and conventions, including what earlier runs of a recurring schedule already covered; file "user" holds stable owner preferences; file "watch" holds what to keep an eye on between check-ins.
Only action "add" is available on this turn: existing entries cannot be replaced or removed. "memory" and "user" are already in your context.
Store only durable, verified facts. Never store credentials or transient chat.`

var memoryAppendSchema = json.RawMessage(`{"type":"object","properties":{"action":{"type":"string","enum":["add"]},"file":{"type":"string","enum":["memory","user","watch"]},"text":{"type":"string","minLength":1}},"required":["action","file","text"],"additionalProperties":false}`)

// DefinitionForActions narrows memory for a restricted turn. A scheduled turn
// is granted "add" alone, so it is shown only that; the allowlist, not this
// definition, is what refuses anything else.
func (t memoryTool) DefinitionForActions(actions []string) ports.ToolDefinition {
	if len(actions) == 1 && actions[0] == "add" {
		return ports.ToolDefinition{Name: "memory", Description: memoryAppendDescription, Schema: memoryAppendSchema, Effect: ports.InternalTool()}
	}
	return t.Definition()
}

func (t memoryTool) Execute(ctx context.Context, raw json.RawMessage) (json.RawMessage, error) {
	var input struct {
		Action  string `json:"action"`
		File    string `json:"file"`
		Text    string `json:"text"`
		OldText string `json:"old_text"`
	}
	if err := DecodeToolInput(raw, &input); err != nil {
		return nil, err
	}
	document, err := writableDocument(input.File)
	if err != nil {
		return nil, err
	}
	if document == ports.ContextSoul {
		if err := t.RefuseCall(ctx, raw); err != nil {
			return nil, err
		}
		return t.rewriteSoul(ctx, input.Action, input.OldText, input.Text)
	}
	if input.Action != "remove" {
		if strings.TrimSpace(input.Text) == "" {
			return nil, errors.New("text is required")
		}
		if err := t.guard.Validate("", input.Text); err != nil {
			return nil, err
		}
	}
	if input.Action != "add" && strings.TrimSpace(input.OldText) == "" {
		return nil, errors.New("old_text is required")
	}

	switch input.Action {
	case "add":
		err = t.store.AddEntry(ctx, document, input.Text)
	case "replace":
		err = t.store.ReplaceEntry(ctx, document, input.OldText, input.Text)
	case "remove":
		err = t.store.RemoveEntry(ctx, document, input.OldText)
	default:
		return nil, errors.New("action must be add, replace, or remove")
	}
	if err != nil {
		return nil, err
	}
	return json.RawMessage(`{"updated":true}`), nil
}

// rewriteSoul replaces SOUL.md wholesale. It is the one edit soul takes:
// entry edits would flatten its headings into a list.
func (t memoryTool) rewriteSoul(ctx context.Context, action, oldText, text string) (json.RawMessage, error) {
	if action != "replace" || strings.TrimSpace(oldText) != "" {
		return nil, errors.New(`soul is rewritten whole: use action "replace" with no old_text, and put the whole new SOUL.md in text`)
	}
	if strings.TrimSpace(text) == "" {
		return nil, errors.New("text is required")
	}
	if err := t.guard.Validate("", text); err != nil {
		return nil, err
	}
	if err := t.store.ReplaceDocument(ctx, ports.ContextSoul, text); err != nil {
		return nil, err
	}
	return json.RawMessage(`{"updated":true}`), nil
}

func writableDocument(file string) (ports.ContextDocument, error) {
	switch file {
	case "memory":
		return ports.ContextMemory, nil
	case "user":
		return ports.ContextUser, nil
	case "watch":
		return ports.ContextWatch, nil
	case "soul":
		return ports.ContextSoul, nil
	default:
		return "", errors.New("file must be memory, user, watch, or soul")
	}
}

package panel

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/nigelteosw/eggy/internal/ports"
	"net/http"
	"strings"
)

// AgentSwitch is the model and reasoning-effort selection behind /model, read
// and written by the chat composer. It is the same authority the command
// writes: a picker that kept its own idea of the active alias would disagree
// with the phone the moment either was used.
type AgentSwitch interface {
	Aliases() []string
	SelectedModel(ctx context.Context) (string, error)
	SelectModel(ctx context.Context, alias string) error
	// ModelPinned is whether an admin has set the caller's model.
	ModelPinned(ctx context.Context) bool
	ReasoningEfforts(alias string) []string
	ReasoningEffort(ctx context.Context) (string, error)
	SelectReasoningEffort(ctx context.Context, effort string) error
	ShowThinking(ctx context.Context) (bool, error)
	SetShowThinking(ctx context.Context, show bool) error
	ShowMemoryNotes(ctx context.Context) (bool, error)
	SetShowMemoryNotes(ctx context.Context, show bool) error
	Heartbeat(ctx context.Context) (bool, error)
	SetHeartbeat(ctx context.Context, on bool) error
	Theme(ctx context.Context) (string, error)
	SetTheme(ctx context.Context, theme string) error
	Look(ctx context.Context) (ports.LookView, error)
	SetLook(ctx context.Context, change ports.LookChange) error
	SaveTheme(ctx context.Context, label, description string) (string, error)
	DeleteTheme(ctx context.Context, name string) error
}

// agentSelection is what the composer renders: every alias it may offer, the
// one in force, and the effort levels that alias supports. Efforts are the
// selected model's, not the union across models, because a level one model
// accepts is a level another rejects -- offering the union would put a
// rejection behind a control the panel drew as available.
type agentSelection struct {
	Models []string `json:"models"`
	Model  string   `json:"model"`
	// ModelPinned is true when an admin set the model; Model is then theirs.
	ModelPinned  bool     `json:"model_pinned"`
	Efforts      []string `json:"efforts"`
	Effort       string   `json:"effort"`
	ShowThinking bool     `json:"show_thinking"`
	// ShowMemoryNotes is whether a reply that saved something to memory
	// ends with a "Noted" line saying what.
	ShowMemoryNotes bool   `json:"show_memory_notes"`
	Heartbeat       bool   `json:"heartbeat"`
	Approval        string `json:"approval_mode,omitempty"`
	// Theme is the account's own palette, or "" to follow the deployment default.
	Theme string `json:"theme"`
	// Look is the account's own look and fonts, with the colour overrides it
	// resolves to, which the panel paints over its stylesheet.
	Look ports.LookView `json:"look"`
	// ApprovalSummaries says what each mode does, from the same source as
	// Telegram's /mode reply, so the web choice and the chat reply agree.
	ApprovalSummaries map[string]string `json:"approval_summaries,omitempty"`
}

// newAgentHandler answers the composer's one read. It folds in the approval
// mode because the composer shows all three controls in one row and a second
// round trip for one string would only make them settle at different times.
func newAgentHandler(agent AgentSwitch, gate ApprovalModeSwitch) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if agent == nil {
			writeWebError(w, http.StatusNotFound, "model selection is unavailable")
			return
		}
		respondAgentSelection(w, r, agent, gate)
	}
}

// newAgentModelHandler sets the active alias. An empty alias means "default",
// the same word /model accepts, so clearing the selection stays possible from
// the panel without a second route for it.
func newAgentModelHandler(agent AgentSwitch, gate ApprovalModeSwitch) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if agent == nil {
			writeWebError(w, http.StatusNotFound, "model selection is unavailable")
			return
		}
		alias := strings.TrimSpace(r.FormValue("model"))
		if alias == "default" {
			alias = ""
		}
		if err := agent.SelectModel(r.Context(), alias); err != nil {
			writeWebError(w, http.StatusBadRequest, err.Error())
			return
		}
		respondAgentSelection(w, r, agent, gate)
	}
}

// newAgentEffortHandler sets the reasoning effort for whichever model is
// selected. The runtime rejects a level that model does not support, and that
// rejection is reported rather than smoothed over: the panel's option list came
// from the same runtime, so a mismatch means the two are out of step and the
// owner should see it.
func newAgentEffortHandler(agent AgentSwitch, gate ApprovalModeSwitch) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if agent == nil {
			writeWebError(w, http.StatusNotFound, "model selection is unavailable")
			return
		}
		effort := strings.TrimSpace(r.FormValue("effort"))
		if err := agent.SelectReasoningEffort(r.Context(), effort); err != nil {
			writeWebError(w, http.StatusBadRequest, err.Error())
			return
		}
		respondAgentSelection(w, r, agent, gate)
	}
}

// newAgentThinkingHandler sets whether the model's reasoning is delivered as
// a separate message, the panel's half of /model thinking. Like every
// setting here it is the calling account's own; the body names no account
// and a body that tries to is refused by the strict decoder.
func newAgentThinkingHandler(agent AgentSwitch, gate ApprovalModeSwitch) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if agent == nil {
			writeWebError(w, http.StatusNotFound, "model selection is unavailable")
			return
		}
		var input struct {
			Show bool `json:"show"`
		}
		if err := decodeAuthBody(r, &input); err != nil {
			writeWebError(w, http.StatusBadRequest, "invalid request body")
			return
		}
		if err := agent.SetShowThinking(r.Context(), input.Show); err != nil {
			writeWebError(w, http.StatusBadRequest, err.Error())
			return
		}
		respondAgentSelection(w, r, agent, gate)
	}
}

// newAgentMemoryNotesHandler switches the "Noted" line under replies that
// saved something to the calling account's own USER.md or MEMORY.md.
func newAgentMemoryNotesHandler(agent AgentSwitch, gate ApprovalModeSwitch) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if agent == nil {
			writeWebError(w, http.StatusNotFound, "model selection is unavailable")
			return
		}
		var input struct {
			Show bool `json:"show"`
		}
		if err := decodeAuthBody(r, &input); err != nil {
			writeWebError(w, http.StatusBadRequest, "invalid request body")
			return
		}
		if err := agent.SetShowMemoryNotes(r.Context(), input.Show); err != nil {
			writeWebError(w, http.StatusBadRequest, err.Error())
			return
		}
		respondAgentSelection(w, r, agent, gate)
	}
}

// newAgentHeartbeatHandler switches the calling account's own check-ins, the
// panel's half of /heartbeat. Off until the person turns it on.
func newAgentHeartbeatHandler(agent AgentSwitch, gate ApprovalModeSwitch) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if agent == nil {
			writeWebError(w, http.StatusNotFound, "model selection is unavailable")
			return
		}
		var input struct {
			On bool `json:"on"`
		}
		if err := decodeAuthBody(r, &input); err != nil {
			writeWebError(w, http.StatusBadRequest, "invalid request body")
			return
		}
		if err := agent.SetHeartbeat(r.Context(), input.On); err != nil {
			writeWebError(w, http.StatusBadRequest, err.Error())
			return
		}
		respondAgentSelection(w, r, agent, gate)
	}
}

// newAgentThemeHandler stores the calling account's panel palette. The runtime
// checks the name, the same check the settings tool meets, so a stored value
// is always one the stylesheet defines.
func newAgentThemeHandler(agent AgentSwitch, gate ApprovalModeSwitch) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if agent == nil {
			writeWebError(w, http.StatusNotFound, "model selection is unavailable")
			return
		}
		var input struct {
			Theme string `json:"theme"`
		}
		if err := decodeAuthBody(r, &input); err != nil {
			writeWebError(w, http.StatusBadRequest, "invalid request body")
			return
		}
		if err := agent.SetTheme(r.Context(), input.Theme); err != nil {
			writeWebError(w, http.StatusBadRequest, err.Error())
			return
		}
		respondAgentSelection(w, r, agent, gate)
	}
}

// newAgentLookHandler changes the calling account's look and fonts from the
// Appearance card. It is the panel's half of the settings tool's set_theme and
// reaches the same runtime check; a field left out keeps what is stored.
func newAgentLookHandler(agent AgentSwitch, gate ApprovalModeSwitch) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if agent == nil {
			writeWebError(w, http.StatusNotFound, "model selection is unavailable")
			return
		}
		var input struct {
			Look     *string `json:"look"`
			TextFont *string `json:"text_font"`
			CodeFont *string `json:"code_font"`
		}
		if err := decodeAuthBody(r, &input); err != nil {
			writeWebError(w, http.StatusBadRequest, "invalid request body")
			return
		}
		change := ports.LookChange{Look: input.Look, TextFont: input.TextFont, CodeFont: input.CodeFont}
		if err := agent.SetLook(r.Context(), change); err != nil {
			writeWebError(w, http.StatusBadRequest, err.Error())
			return
		}
		respondAgentSelection(w, r, agent, gate)
	}
}

// newAgentThemeSaveHandler saves the account's custom look as a theme for
// everyone, under the name the person gave it.
func newAgentThemeSaveHandler(agent AgentSwitch, gate ApprovalModeSwitch) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if agent == nil {
			writeWebError(w, http.StatusNotFound, "model selection is unavailable")
			return
		}
		var input struct {
			Label       string `json:"label"`
			Description string `json:"description"`
		}
		if err := decodeAuthBody(r, &input); err != nil {
			writeWebError(w, http.StatusBadRequest, "invalid request body")
			return
		}
		if _, err := agent.SaveTheme(r.Context(), input.Label, input.Description); err != nil {
			status := http.StatusBadRequest
			if errors.Is(err, ports.ErrThemeExists) {
				status = http.StatusConflict
			}
			writeWebError(w, status, err.Error())
			return
		}
		respondAgentSelection(w, r, agent, gate)
	}
}

// newAgentThemeDeleteHandler deletes a saved theme its saver no longer wants.
func newAgentThemeDeleteHandler(agent AgentSwitch, gate ApprovalModeSwitch) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if agent == nil {
			writeWebError(w, http.StatusNotFound, "model selection is unavailable")
			return
		}
		if err := agent.DeleteTheme(r.Context(), r.PathValue("name")); err != nil {
			status := http.StatusBadRequest
			if errors.Is(err, ports.ErrThemeNotFound) {
				status = http.StatusNotFound
			}
			writeWebError(w, status, err.Error())
			return
		}
		respondAgentSelection(w, r, agent, gate)
	}
}

// respondAgentSelection answers every route here with the whole selection, so
// the composer re-renders from the runtime rather than from what it assumed a
// write did. It is one shape for all three because the composer replaces its
// state wholesale: a write that answered with a partial selection would blank
// the controls it did not mention -- switching models really can invalidate
// the stored effort, and only the runtime knows when it has.
func respondAgentSelection(w http.ResponseWriter, r *http.Request, agent AgentSwitch, gate ApprovalModeSwitch) {
	selection, err := readAgentSelection(r.Context(), agent)
	if err != nil {
		writeWebError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if gate != nil {
		mode, err := gate.Mode(r.Context())
		if err != nil {
			writeWebError(w, http.StatusInternalServerError, err.Error())
			return
		}
		selection.Approval = string(mode)
		selection.ApprovalSummaries = approvalSummaries()
	}
	writeJSON(w, selection)
}

func readAgentSelection(ctx context.Context, agent AgentSwitch) (agentSelection, error) {
	model, err := agent.SelectedModel(ctx)
	if err != nil {
		return agentSelection{}, err
	}
	effort, err := agent.ReasoningEffort(ctx)
	if err != nil {
		return agentSelection{}, err
	}
	models := agent.Aliases()
	if models == nil {
		models = []string{}
	}
	efforts := agent.ReasoningEfforts(model)
	if efforts == nil {
		efforts = []string{}
	}
	show, err := agent.ShowThinking(ctx)
	if err != nil {
		return agentSelection{}, err
	}
	notes, err := agent.ShowMemoryNotes(ctx)
	if err != nil {
		return agentSelection{}, err
	}
	heartbeat, err := agent.Heartbeat(ctx)
	if err != nil {
		return agentSelection{}, err
	}
	theme, err := agent.Theme(ctx)
	if err != nil {
		return agentSelection{}, err
	}
	look, err := agent.Look(ctx)
	if err != nil {
		return agentSelection{}, err
	}
	return agentSelection{Models: models, Model: model, ModelPinned: agent.ModelPinned(ctx), Efforts: efforts, Effort: effort, ShowThinking: show, ShowMemoryNotes: notes, Heartbeat: heartbeat, Theme: theme, Look: look}, nil
}

func writeJSON(w http.ResponseWriter, body any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(body)
}

// approvalSummaries is every mode's sentence, keyed by the mode's name, so the
// panel can show the choice in the owner's terms.
func approvalSummaries() map[string]string {
	modes := []ports.ApprovalMode{ports.ModeStrict, ports.ModeNormal, ports.ModeAuto}
	summaries := make(map[string]string, len(modes))
	for _, mode := range modes {
		summaries[string(mode)] = mode.Describe()
	}
	return summaries
}

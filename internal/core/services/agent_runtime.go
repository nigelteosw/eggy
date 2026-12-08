package services

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/nigelteosw/eggy/internal/ports"
	"github.com/nigelteosw/eggy/internal/themes"
)

type AgentRuntime struct {
	store        ports.StateStore
	defaultAlias string
	aliases      map[string]struct{}
	efforts      map[string][]string
	themes       ports.ThemeStore
	pins         ModelPins
	adminNames   func() []string
}

// ModelPins reports the model an admin pinned for an account, as the live
// configuration has it now. The runtime never reads config itself.
type ModelPins func(accountID string) (alias string, pinned bool)

// ErrModelPinned is what SelectModel returns while an admin has pinned the
// caller's model; match it with errors.Is.
var ErrModelPinned = errors.New("model is pinned by an admin")

type modelPinnedError struct{ admins []string }

func (e modelPinnedError) Error() string {
	return "Your model is set by an admin: " + joinNames(e.admins) + "."
}

func (e modelPinnedError) Is(target error) bool { return target == ErrModelPinned }

// joinNames reads "a", "a or b", "a, b or c".
func joinNames(names []string) string {
	switch len(names) {
	case 0:
		return "an admin"
	case 1:
		return names[0]
	}
	return strings.Join(names[:len(names)-1], ", ") + " or " + names[len(names)-1]
}

// UseModelPins lets an admin's choice of model override a person's own.
// adminNames says who to point them at; both read the live configuration.
func (r *AgentRuntime) UseModelPins(pins ModelPins, adminNames func() []string) {
	r.pins, r.adminNames = pins, adminNames
}

// ModelPinned reports whether the calling account's model is set by an admin.
func (r *AgentRuntime) ModelPinned(ctx context.Context) bool {
	_, pinned := r.pinFor(ctx)
	return pinned
}

func (r *AgentRuntime) pinFor(ctx context.Context) (string, bool) {
	if r.pins == nil {
		return "", false
	}
	principal, err := ports.PrincipalFromContext(ctx)
	if err != nil {
		return "", false
	}
	alias, pinned := r.pins(principal.AccountID)
	if !pinned {
		return "", false
	}
	// A pin to an alias this runtime does not know is ignored: aliases change
	// only with a restart, so config can briefly name one the runtime lacks.
	if _, ok := r.aliases[alias]; !ok {
		return "", false
	}
	return alias, true
}

// NewAgentRuntime constructs an AgentRuntime. efforts maps a model alias to
// the reasoning-effort levels it supports (e.g. "deepseek-pro": {"low",
// "medium", "high", "max"}); aliases absent from efforts, or mapped to an
// empty slice, don't support the option.
func NewAgentRuntime(store ports.StateStore, defaultAlias string, aliases []string, efforts map[string][]string) *AgentRuntime {
	known := make(map[string]struct{}, len(aliases))
	for _, alias := range aliases {
		known[alias] = struct{}{}
	}
	return &AgentRuntime{store: store, defaultAlias: defaultAlias, aliases: known, efforts: efforts}
}

// Aliases returns every configured model alias, sorted. The set is fixed at
// construction from config, so this is a read of what /model would accept --
// which is what a picker needs in order to offer the same choices the command
// does rather than a second list assembled somewhere else.
func (r *AgentRuntime) Aliases() []string {
	aliases := slices.Sorted(maps.Keys(r.aliases))
	return aliases
}

func (r *AgentRuntime) SelectedModel(ctx context.Context) (string, error) {
	if alias, pinned := r.pinFor(ctx); pinned {
		return alias, nil
	}
	state, err := r.store.Load(ctx)
	if err != nil {
		return "", err
	}
	if state.Agent.SelectedModel == "" {
		return r.defaultAlias, nil
	}
	if _, ok := r.aliases[state.Agent.SelectedModel]; !ok {
		return r.defaultAlias, nil
	}
	return state.Agent.SelectedModel, nil
}

func (r *AgentRuntime) SelectModel(ctx context.Context, alias string) error {
	if r.ModelPinned(ctx) {
		var names []string
		if r.adminNames != nil {
			names = r.adminNames()
		}
		return modelPinnedError{admins: names}
	}
	if alias != "" {
		if _, ok := r.aliases[alias]; !ok {
			return fmt.Errorf("model alias %q is not configured", alias)
		}
	}
	return r.update(ctx, func(state *ports.State) { state.Agent.SelectedModel = alias })
}

// ReasoningEfforts returns the reasoning-effort levels alias supports, or nil
// if it doesn't support the option.
func (r *AgentRuntime) ReasoningEfforts(alias string) []string {
	return r.efforts[alias]
}

// ReasoningEffort returns the effort level configured for the currently
// selected model. It returns "" whenever nothing has been set, or when a
// previously stored value no longer applies to the currently selected model
// (e.g. after switching to a model that doesn't support that level).
func (r *AgentRuntime) ReasoningEffort(ctx context.Context) (string, error) {
	alias, err := r.SelectedModel(ctx)
	if err != nil {
		return "", err
	}
	state, err := r.store.Load(ctx)
	if err != nil {
		return "", err
	}
	if !slices.Contains(r.efforts[alias], state.Agent.ReasoningEffort) {
		return "", nil
	}
	return state.Agent.ReasoningEffort, nil
}

// SelectReasoningEffort sets the reasoning effort for the currently selected
// model, rejecting levels that model doesn't support.
func (r *AgentRuntime) SelectReasoningEffort(ctx context.Context, effort string) error {
	// Empty restores provider defaults, including after switching to a model
	// that cannot use the previously stored effort.
	if effort == "" {
		return r.update(ctx, func(state *ports.State) { state.Agent.ReasoningEffort = "" })
	}
	alias, err := r.SelectedModel(ctx)
	if err != nil {
		return err
	}
	allowed := r.efforts[alias]
	if len(allowed) == 0 {
		return fmt.Errorf("model %q does not support a reasoning effort option", alias)
	}
	if !slices.Contains(allowed, effort) {
		return fmt.Errorf("model %q supports reasoning effort %s, not %q", alias, strings.Join(allowed, "|"), effort)
	}
	return r.update(ctx, func(state *ports.State) { state.Agent.ReasoningEffort = effort })
}

// ShowThinking reports whether the model's raw reasoning content should be
// delivered as a separate "Thinking:" message. Defaults to true.
func (r *AgentRuntime) ShowThinking(ctx context.Context) (bool, error) {
	state, err := r.store.Load(ctx)
	if err != nil {
		return false, err
	}
	return !state.Agent.HideThinking, nil
}

// SetShowThinking sets whether the model's raw reasoning content is
// delivered as a separate "Thinking:" message.
func (r *AgentRuntime) SetShowThinking(ctx context.Context, show bool) error {
	return r.update(ctx, func(state *ports.State) { state.Agent.HideThinking = !show })
}

// ShowMemoryNotes reports whether a turn that wrote to USER.md or MEMORY.md
// says what it noted, in one line under its reply. Defaults to true.
func (r *AgentRuntime) ShowMemoryNotes(ctx context.Context) (bool, error) {
	state, err := r.store.Load(ctx)
	if err != nil {
		return false, err
	}
	return !state.Agent.HideMemoryNotes, nil
}

// SetShowMemoryNotes sets whether that line is shown.
func (r *AgentRuntime) SetShowMemoryNotes(ctx context.Context, show bool) error {
	return r.update(ctx, func(state *ports.State) { state.Agent.HideMemoryNotes = !show })
}

// Theme reports the acting account's own panel palette, or "" when it has not
// chosen one and follows the deployment default.
func (r *AgentRuntime) Theme(ctx context.Context) (string, error) {
	state, err := r.store.Load(ctx)
	if err != nil {
		return "", err
	}
	return state.Agent.Theme, nil
}

// SetTheme stores the acting account's panel palette: system, light or dark.
// An empty value clears the choice so the account follows the deployment
// default again. The panel and the settings tool both reach it, so the name is
// checked here, once.
func (r *AgentRuntime) SetTheme(ctx context.Context, theme string) error {
	theme = strings.TrimSpace(theme)
	if err := CheckTheme(theme); err != nil {
		return err
	}
	return r.update(ctx, func(state *ports.State) { state.Agent.Theme = theme })
}

// CheckTheme refuses a palette name other than system, light or dark; empty
// means "follow the deployment default". The settings tool calls it before
// writing anything, so one refused field never leaves half a request applied.
func CheckTheme(theme string) error {
	if theme = strings.TrimSpace(theme); theme != "" && !themes.ValidScheme(theme) {
		return errors.New("theme must be system, light or dark")
	}
	return nil
}

// Heartbeat reports whether the acting account has switched its periodic
// check-ins on. Off by default.
func (r *AgentRuntime) Heartbeat(ctx context.Context) (bool, error) {
	state, err := r.store.Load(ctx)
	if err != nil {
		return false, err
	}
	return state.Agent.Heartbeat, nil
}

// SetHeartbeat switches the acting account's periodic check-ins on or off.
func (r *AgentRuntime) SetHeartbeat(ctx context.Context, on bool) error {
	return r.update(ctx, func(state *ports.State) { state.Agent.Heartbeat = on })
}

func (r *AgentRuntime) RecordUsage(ctx context.Context, alias string, usage ports.ModelUsage) error {
	if _, ok := r.aliases[alias]; !ok {
		return fmt.Errorf("model alias %q is not configured", alias)
	}
	if usage == (ports.ModelUsage{}) {
		return nil
	}
	return r.update(ctx, func(state *ports.State) {
		if state.Agent.Usage == nil {
			state.Agent.Usage = map[string]ports.ModelUsage{}
		}
		state.Agent.Usage[alias] = state.Agent.Usage[alias].Add(usage)
	})
}

func (r *AgentRuntime) Usage(ctx context.Context) (map[string]ports.ModelUsage, error) {
	state, err := r.store.Load(ctx)
	if err != nil {
		return nil, err
	}
	result := make(map[string]ports.ModelUsage, len(state.Agent.Usage))
	for alias, usage := range state.Agent.Usage {
		result[alias] = usage
	}
	return result, nil
}

func (r *AgentRuntime) ResetUsage(ctx context.Context) error {
	return r.update(ctx, func(state *ports.State) { state.Agent.Usage = nil })
}

func (r *AgentRuntime) update(ctx context.Context, mutate func(*ports.State)) error {
	_, err := r.store.Update(ctx, func(state *ports.State) error {
		mutate(state)
		return nil
	})
	return err
}

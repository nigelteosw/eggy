// /model: which alias a turn runs on, and the browsing that makes writing a new
// alias possible without copying an ID out of a vendor's web page. Listing a
// model does not enable it -- the models section still governs.
package commands

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/nigelteosw/eggy/internal/config"
	"github.com/nigelteosw/eggy/internal/core/services"
	"github.com/nigelteosw/eggy/internal/ports"
)

// ModelDiscoverer is the listing side of the configured providers, as /model
// needs it. It mirrors the web panel's interface of the same shape rather than
// sharing one: both are two-method views onto bootstrap's discovery, and a
// shared interface would only put internal/commands and internal/web in each
// other's import path to save four lines.
type ModelDiscoverer interface {
	DiscoverableProviders() []string
	DiscoverModels(ctx context.Context, provider string) ([]ports.CatalogModel, error)
}

func (s *CommandService) model(ctx context.Context, args []string) (string, bool, error) {
	if s.AgentRuntime == nil {
		return "Model selection is unavailable.", true, nil
	}
	if len(args) == 0 {
		selected, err := s.AgentRuntime.SelectedModel(ctx)
		if err != nil {
			return "", true, err
		}
		effort, err := s.AgentRuntime.ReasoningEffort(ctx)
		if err != nil {
			return "", true, err
		}
		if effort == "" {
			effort = "default (provider decides)"
		}
		return fmt.Sprintf("**Active model:** %s\n**Effort:** %s\n**Available:** %s\nSettings: /model effort, /model thinking", selected, effort, strings.Join(s.ModelAliases, ", ")), true, nil
	}
	// Adding or removing a shared model is an admin's; choosing among them
	// is everyone's.
	if args[0] == "add" || args[0] == "remove" {
		if refusal, ok := s.requireAdmin(ctx); !ok {
			return refusal, true, nil
		}
	}
	// The subcommand words are reserved as alias names (config refuses to
	// write one), so /model effort is always the setting -- one grammar.
	switch args[0] {
	case "effort", "thinking":
		return s.modelSetting(ctx, args)
	case "providers":
		if len(args) != 1 {
			return "Usage: /model providers", true, nil
		}
		return s.modelProviders(), true, nil
	case "available":
		return s.modelAvailable(ctx, args[1:]), true, nil
	case "add":
		return s.modelAdd(args[1:]), true, nil
	case "remove":
		return s.modelRemove(args[1:]), true, nil
	}
	if len(args) != 1 {
		return modelUsage, true, nil
	}
	return s.selectAlias(ctx, args[0]), true, nil
}

// selectAlias makes alias the account's model; "default" clears the choice.
// The settings menu's model buttons call it directly, so an alias that
// predates the reserved words and shares one is still one tap away.
// choice reads a typed model or effort choice: "default" clears the
// person's own choice, leaving the deployment's (or the provider's) in
// force. /model and the settings tool both read choices through this.
func choice(typed string) string {
	if typed == "default" {
		return ""
	}
	return typed
}

func (s *CommandService) selectAlias(ctx context.Context, alias string) string {
	alias = choice(alias)
	if err := s.AgentRuntime.SelectModel(ctx, alias); err != nil {
		if errors.Is(err, services.ErrModelPinned) {
			return err.Error()
		}
		return fmt.Sprintf("Could not select model: %v\n\nAvailable: %s", err, strings.Join(s.ModelAliases, ", "))
	}
	if alias == "" {
		alias = s.DefaultModel
	}
	return "Model set to " + alias + "."
}

// modelSetting delegates validation and persistence to the same runtime as web.
func (s *CommandService) modelSetting(ctx context.Context, args []string) (string, bool, error) {
	if len(args) == 0 || len(args) > 2 || (args[0] != "effort" && args[0] != "thinking") {
		return modelUsage, true, nil
	}
	if args[0] == "thinking" {
		if len(args) == 2 {
			if args[1] != "on" && args[1] != "off" {
				return "Usage: /model thinking [on|off]", true, nil
			}
			if err := s.AgentRuntime.SetShowThinking(ctx, args[1] == "on"); err != nil {
				return "", true, err
			}
		}
		show, err := s.AgentRuntime.ShowThinking(ctx)
		if err != nil {
			return "", true, err
		}
		value := "off"
		if show {
			value = "on"
		}
		return "Thinking visibility: " + value + ". Shows provider-supplied reasoning; does not enable reasoning.", true, nil
	}
	if len(args) == 2 {
		effort := choice(args[1])
		if err := s.AgentRuntime.SelectReasoningEffort(ctx, effort); err != nil {
			return "Could not set effort: " + err.Error(), true, nil
		}
	}
	selected, err := s.AgentRuntime.SelectedModel(ctx)
	if err != nil {
		return "", true, err
	}
	effort, err := s.AgentRuntime.ReasoningEffort(ctx)
	if err != nil {
		return "", true, err
	}
	if effort == "" {
		effort = "default (provider decides)"
	}
	choices := append([]string{"default"}, s.AgentRuntime.ReasoningEfforts(selected)...)
	return fmt.Sprintf("Effort for %s: %s.\nChoices: %s\nUse /model effort <value>.", selected, effort, strings.Join(choices, ", ")), true, nil
}

// modelProviders names the providers a catalog can be asked for. It reports
// the ones that cannot be browsed too, because "openrouter is missing from
// this list" is the question an owner actually has, and silence answers it
// badly.
func (s *CommandService) modelProviders() string {
	names, err := config.ProviderNames(s.ConfigPath)
	if err != nil {
		return fmt.Sprintf("Could not read providers: %v", err)
	}
	if len(names) == 0 {
		return "No providers configured."
	}
	browsable := map[string]bool{}
	if s.ModelDiscovery != nil {
		for _, name := range s.ModelDiscovery.DiscoverableProviders() {
			browsable[name] = true
		}
	}
	lines := make([]string, 0, len(names))
	for _, name := range names {
		note := "cannot be browsed"
		if browsable[name] {
			note = "browsable -- /model available " + name
		}
		lines = append(lines, fmt.Sprintf("- %s (%s)", name, note))
	}
	return "**Providers:**\n" + strings.Join(lines, "\n")
}

// modelAvailable browses one provider's catalog. The filter argument is not a
// convenience: OpenRouter answers with several hundred entries, and a chat
// surface that dumped all of them would be unusable, so an unfiltered listing
// is capped and says so rather than being silently cut.
func (s *CommandService) modelAvailable(ctx context.Context, args []string) string {
	if s.ModelDiscovery == nil {
		return "Model discovery is unavailable."
	}
	if len(args) == 0 {
		return "Usage: /model available <provider> [filter]\n\n" + s.modelProviders()
	}
	provider := args[0]
	filter := strings.ToLower(strings.Join(args[1:], " "))
	models, err := s.ModelDiscovery.DiscoverModels(ctx, provider)
	if err != nil {
		return fmt.Sprintf("Could not list %s models: %v", provider, err)
	}
	matched := make([]string, 0, len(models))
	for _, model := range models {
		if filter != "" && !strings.Contains(strings.ToLower(model.ID), filter) && !strings.Contains(strings.ToLower(model.Name), filter) {
			continue
		}
		line := model.ID
		if model.Reasoning != nil && len(model.Reasoning.Efforts) > 0 {
			line += "  (efforts: " + strings.Join(model.Reasoning.Efforts, ",") + ")"
		}
		matched = append(matched, line)
	}
	if len(matched) == 0 {
		if filter != "" {
			return fmt.Sprintf("No %s model matches %q.", provider, filter)
		}
		return provider + " reported no models."
	}
	slices.Sort(matched)
	const cap = 40
	header := fmt.Sprintf("**%s models** (%d", provider, len(matched))
	if filter != "" {
		header += fmt.Sprintf(" matching %q", filter)
	}
	header += ")"
	truncated := ""
	if len(matched) > cap {
		truncated = fmt.Sprintf("\n\n...and %d more. Narrow it with /model available %s <filter>.", len(matched)-cap, provider)
		matched = matched[:cap]
	}
	// The reminder is the point of the whole listing: seeing a model here is
	// not the same as being able to run it.
	return header + "\n" + strings.Join(matched, "\n") +
		truncated + "\n\nAdd one with /model add <alias> " + provider + " <model>."
}

const modelAddUsage = "Usage: /model add <alias> <provider> <model> [efforts] [openrouter_order=a,b] [openrouter_only=a] [openrouter_ignore=a] [openrouter_sort=price|throughput|latency] [openrouter_allow_fallbacks=false]\n\nefforts is an optional comma-separated list such as low,medium,high. The openrouter_* keys only apply to an OpenRouter provider."

// modelAdd writes an alias. It is the one command here that changes config,
// and it deliberately does not select the new alias: the running daemon is
// still holding the old catalog, so selecting it would fail on an alias the
// owner can see in config.yaml, which is worse than being told to restart.
func (s *CommandService) modelAdd(args []string) string {
	if len(args) < 3 {
		return modelAddUsage
	}
	alias, provider, modelID := args[0], args[1], args[2]
	input := config.ModelAliasInput{Alias: alias, Provider: provider, Model: modelID}
	// The fourth word is efforts by position, as it always was; anything
	// after it is key=value, which is where the OpenRouter routing keys go.
	rest := args[3:]
	if len(rest) > 0 && !strings.Contains(rest[0], "=") {
		input.ReasoningEfforts = config.SplitCommaList(rest[0])
		rest = rest[1:]
	}
	values := config.Values{}
	for _, arg := range rest {
		key, value, ok := strings.Cut(arg, "=")
		if !ok {
			return modelAddUsage
		}
		values[key] = value
	}
	routing, err := values.ModelAliasInput(alias)
	if err != nil {
		return fmt.Sprintf("Could not add %s: %v", alias, err)
	}
	input.OpenRouter = routing.OpenRouter
	if err := config.SetModelAlias(s.ConfigPath, input); err != nil {
		return fmt.Sprintf("Could not add %s: %v", alias, err)
	}
	return fmt.Sprintf("Added **%s** -> %s %s.\n\nRestart for it to become selectable: /restart", alias, provider, modelID)
}

func (s *CommandService) modelRemove(args []string) string {
	if len(args) != 1 {
		return "Usage: /model remove <alias>"
	}
	alias := args[0]
	if err := config.RemoveModelAlias(s.ConfigPath, alias); err != nil {
		return fmt.Sprintf("Could not remove %s: %v", alias, err)
	}
	return fmt.Sprintf("Removed **%s**.\n\nRestart for the change to take effect: /restart", alias)
}

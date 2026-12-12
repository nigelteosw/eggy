package commands

import (
	"context"
	"strings"

	"github.com/nigelteosw/eggy/internal/ports"
)

// One list supplies both the phone's autocomplete and the grouped overview.
// Dispatch stays explicit in Execute.
var telegramCommands = []struct {
	Name, Description, Group string
	NoArgs                   bool
	// AdminOnly refuses the whole command for anyone but an admin, before it
	// runs, and leaves it out of their /help and slash menu. Every entry
	// says so explicitly; a test fails on one that does not. A command open
	// to everyone with some admin-only subcommands (/mcp, /google, /model)
	// is false here and checks those inside its handler with requireAdmin.
	AdminOnly bool
}{
	{Name: "menu", Description: "Open Eggy's Telegram controls", Group: "Conversation", NoArgs: true, AdminOnly: false},
	{Name: "settings", Description: "Open your personal settings", Group: "Personal settings", NoArgs: true, AdminOnly: false},
	{Name: "help", Description: "Show commands or help for a topic", Group: "Conversation", AdminOnly: false},
	{Name: "status", Description: "Show brief operational status", Group: "Conversation", NoArgs: true, AdminOnly: false},
	{Name: "stop", Description: "Stop the turn in the current conversation", Group: "Conversation", NoArgs: true, AdminOnly: false},
	{Name: "clear", Description: "Clear recent history; preserve durable memory", Group: "Conversation", NoArgs: true, AdminOnly: false},
	{Name: "soul", Description: "Show Eggy's soul and how to change it", Group: "Conversation", NoArgs: true, AdminOnly: false},
	{Name: "model", Description: "Select your model, effort and thinking; browse shared models", Group: "Personal settings", AdminOnly: false},
	{Name: "mcp", Description: "Configure and authorize shared MCP servers", Group: "Shared administration", AdminOnly: false},
	{Name: "web", Description: "Send a one-tap sign-in link to the web panel", Group: "Conversation", NoArgs: true, AdminOnly: false},
	{Name: "google", Description: "Configure and authorize shared Google Workspace", Group: "Shared administration", AdminOnly: false},
	{Name: "mode", Description: "Set your approval mode: strict, normal or auto", Group: "Personal settings", AdminOnly: false},
	{Name: "heartbeat", Description: "Turn your check-ins on or off", Group: "Personal settings", AdminOnly: false},
	{Name: "plugin", Description: "Add marketplaces and install skills after review", Group: "Shared administration", AdminOnly: false},
	{Name: "restart", Description: "Reload shared config for everyone", Group: "Shared administration", NoArgs: true, AdminOnly: true},
	// /code exists only while the agent runner runs; Suggestions, /help and
	// CommandNames leave it out otherwise.
	{Name: "code", Description: codeDescription, Group: "Shared administration", AdminOnly: true},
}

const soulDescription = "Show Eggy's soul and how to change it"

const helpUsage = "Usage: /help [model|mode|checkins|admin|mcp|google]"
const modelUsage = "Usage:\n/model [alias|default]\n/model effort [value|default]\n/model thinking [on|off]\n/model providers\n/model available <provider> [filter]\n" + modelAddUsage
const modeUsage = "Usage: /mode [strict|normal|auto]"

// CommandNames is every command Telegram accepts when typed, including /code
// when the coding extension runs. The menu is a subset of it.
func CommandNames(code bool) map[string]bool {
	names := make(map[string]bool, len(telegramCommands))
	for _, command := range telegramCommands {
		if command.Name == "code" && !code {
			continue
		}
		names[command.Name] = true
	}
	return names
}

// commandAdminOnly reports whether the table marks name admin-only.
func commandAdminOnly(name string) bool {
	for _, command := range telegramCommands {
		if command.Name == name {
			return command.AdminOnly
		}
	}
	return false
}

// offered reports whether this deployment answers the command at all: /code
// needs the agent runner and /plugin the marketplace.
func (s *CommandService) offered(name string) bool {
	switch name {
	case "code":
		return s.Code != nil
	case "plugin":
		return s.Marketplace != nil
	}
	return true
}

// requireAdmin is the one role check for a command or subcommand. It returns
// the refusal to reply with, naming the admins, and false when the principal
// on ctx is not an admin.
func (s *CommandService) requireAdmin(ctx context.Context) (string, bool) {
	if ports.IsAdmin(ctx) {
		return "", true
	}
	var names []string
	if s.AdminNames != nil {
		names = s.AdminNames()
	}
	return ports.AdminRefusal(names), false
}

// HelpText is the short overview: what a person does most, in my voice, with
// the syntax for everything else one /help <topic> away.
func HelpText() string {
	return strings.Join([]string{
		"Just talk to me -- that's most of it. A few commands help:",
		"",
		"/menu -- my controls, as buttons",
		"/stop -- stop what I'm doing in the current conversation",
		"/clear -- forget recent messages; I keep durable memory",
		"/web -- a one-tap sign-in link to the web panel",
		"/settings -- your model, check-ins and when I ask",
		"/soul -- see or edit how I sound",
		"/plugin -- browse and manage marketplace skills",
		"/status -- how I'm running",
		"",
		"More: /help model, /help mode, /help checkins, /help admin",
	}, "\n")
}

func (s *CommandService) help(ctx context.Context, args []string) string {
	if len(args) == 0 {
		return HelpText()
	}
	if len(args) != 1 {
		return helpUsage
	}
	var text string
	switch args[0] {
	case "model":
		text = modelUsage + "\n\nModel, effort and thinking are personal. Adding models changes the shared catalog. Thinking shows provider-supplied reasoning; it does not enable reasoning.\nExample: /model available openrouter sonnet\nNext: /model add <alias> <provider> <model>, then /restart and /model <alias>."
		if s.AgentRuntime == nil {
			text += "\nModel selection is unavailable until a model is configured."
		}
		if s.ModelDiscovery == nil {
			text += "\nProvider browsing is unavailable in this runtime."
		}
	case "mcp":
		text = mcpUsage() + "\n\nMCP configuration and authorization are shared with everyone. Use environment variable names, never secret values.\nExample: /mcp add tools url=https://tools.example.com/mcp\nNext: /restart, then /mcp; use /mcp login tools if authorization is needed."
		if s.MCP == nil {
			text += "\nRuntime login/logout are unavailable until an enabled server is running."
		}
	case "google":
		text = googleUsage() + "\n\nGoogle configuration and its identity are shared with everyone. First set google.expected_email to Eggy's Workspace identity in the web panel (/web).\nExample: /google set client_id=YOUR_DESKTOP_CLIENT_ID products=gmail\nNext: /restart, then /google login and paste the failed redirect URL to finish."
		if s.Google == nil {
			text += "\nRuntime status/login/logout are unavailable until Google is configured and running."
		}
	case "mode":
		text = modeUsage + "\n\nWhen I ask is personal; other accounts keep their own.\n/mode strict -- " + ModeLabel("strict") + ". " + ports.ModeStrict.Describe() + "\n/mode normal -- " + ModeLabel("normal") + ". " + ports.ModeNormal.Describe() + "\n/mode auto -- " + ModeLabel("auto") + ". " + ports.ModeAuto.Describe() + "\nYour private memory never asks, and an MCP server follows its own approval policy.\nExample: /mode normal\nNext: /mode to check your setting; /web to review pending approvals."
	case "checkins", "heartbeat":
		text = heartbeatUsage + "\n\nCheck-ins are personal and off until you turn them on. When they're on, I look at your watch list on the deployment's cadence and message you only when something needs you. How often I check, and between which hours, is shared and set in the web panel (Settings → Check-ins).\nExample: /heartbeat on\nNext: tell me what you're waiting on, and I'll add it to your watch list."
	case "admin":
		lines := []string{"These change things for everyone who uses me:", ""}
		admin := ports.IsAdmin(ctx)
		for _, command := range telegramCommands {
			if command.Group == "Shared administration" && s.offered(command.Name) && (admin || !command.AdminOnly) {
				lines = append(lines, "/"+command.Name+" -- "+command.Description)
			}
		}
		text = strings.Join(lines, "\n") + "\n/soul -- " + soulDescription + "\n\nExample: /help mcp\nNext: /help mcp or /help google for their syntax."
	default:
		return helpUsage
	}
	return text
}

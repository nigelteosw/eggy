package commands

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/nigelteosw/eggy/internal/ports"
)

// Control renders personal controls and delegates all writes to Execute,
// which uses the same runtime services as slash commands and the web panel.
// Each action names one page; a "set:" action applies a choice and returns
// to the settings page.
func (s *CommandService) Control(ctx context.Context, action string) (ports.ControlPanel, error) {
	p := &controlPanel{service: s, ctx: ctx}
	var err error
	switch action {
	case "menu":
		p.menu()
	case "settings":
		err = p.settings()
	case "effort":
		err = p.effort()
	case "thinking":
		err = p.toggle("/model thinking")
	case "heartbeat":
		err = p.toggle("/heartbeat")
	case "mode":
		err = p.mode()
	case "confirm-auto":
		p.confirmAuto()
	case "status", "help", "web":
		if err = p.report("/" + action); err == nil {
			p.add("Back to menu", "menu")
		}
	case "models":
		err = p.models(0)
	default:
		offset, paged := strings.CutPrefix(action, "models:")
		if !paged {
			return s.applyControl(ctx, action)
		}
		// A page past the end is refused; the first page of an empty list is
		// still a page.
		page, parseErr := strconv.Atoi(offset)
		if parseErr != nil || page < 0 || page >= len(s.ModelAliases) {
			return p.panel, errors.New("invalid model page")
		}
		err = p.models(page)
	}
	return p.panel, err
}

// controlPanel is one page of personal controls being built.
type controlPanel struct {
	service *CommandService
	ctx     context.Context
	panel   ports.ControlPanel
}

func (p *controlPanel) add(label, action string) {
	p.panel.Options = append(p.panel.Options, ports.ControlOption{Label: label, Action: action})
}

// report shows a command's own answer as the page text, so a page says what
// the command would.
func (p *controlPanel) report(command string) error {
	text, _, err := p.service.Execute(p.ctx, command)
	p.panel.Text = text
	return err
}

func (p *controlPanel) menu() {
	p.panel.Text = "**Menu**\nJust talk to me, or pick a control below."
	p.add("Status", "status")
	p.add("Your settings", "settings")
	p.add("Help", "help")
	p.add("Open web panel", "web")
}

// settings lists each personal setting with its current value.
func (p *controlPanel) settings() error {
	p.panel.Text = "**Your settings**\nThese are yours alone, in Telegram and on the web."
	if runtime := p.service.AgentRuntime; runtime != nil {
		if err := p.runtimeSettings(runtime); err != nil {
			return err
		}
	}
	if approvals := p.service.Approvals; approvals != nil {
		mode, err := approvals.Mode(p.ctx)
		if err != nil {
			return err
		}
		p.add("When I ask · "+ModeLabel(mode), "mode")
	}
	p.add("Back to menu", "menu")
	return nil
}

func (p *controlPanel) runtimeSettings(runtime AgentSettings) error {
	alias, err := runtime.SelectedModel(p.ctx)
	if err != nil {
		return err
	}
	effort, err := runtime.ReasoningEffort(p.ctx)
	if err != nil {
		return err
	}
	if effort == "" {
		effort = "default"
	}
	thinking, err := runtime.ShowThinking(p.ctx)
	if err != nil {
		return err
	}
	heartbeat, err := runtime.Heartbeat(p.ctx)
	if err != nil {
		return err
	}
	p.add("Model · "+alias, "models")
	p.add("Reasoning effort · "+effort, "effort")
	p.add("Show thinking · "+onOff(thinking), "thinking")
	p.add("Check-ins · "+onOff(heartbeat), "heartbeat")
	return nil
}

// modelsPerPage keeps a model list inside what a chat keyboard shows well.
const modelsPerPage = 8

// models is one page of configured aliases, starting at page.
func (p *controlPanel) models(page int) error {
	aliases := p.service.ModelAliases
	if p.service.AgentRuntime == nil {
		return errors.New("model selection is unavailable")
	}
	selected, err := p.service.AgentRuntime.SelectedModel(p.ctx)
	if err != nil {
		return err
	}
	p.panel.Text = fmt.Sprintf("**Choose your model**\nCurrent: %s\nChoose a configured alias below.", selected)
	end := min(page+modelsPerPage, len(aliases))
	for _, alias := range aliases[page:end] {
		p.add(alias, "set:/model "+alias)
	}
	if end < len(aliases) {
		p.add("More models", fmt.Sprintf("models:%d", end))
	}
	if page > 0 {
		p.add("Previous models", fmt.Sprintf("models:%d", max(0, page-modelsPerPage)))
	}
	p.add("Use default model", "set:/model default")
	p.add("Back to settings", "settings")
	return nil
}

// effort offers the reasoning efforts the selected model accepts.
func (p *controlPanel) effort() error {
	if err := p.report("/model effort"); err != nil {
		return err
	}
	p.add("Default", "set:/model effort default")
	if runtime := p.service.AgentRuntime; runtime != nil {
		alias, err := runtime.SelectedModel(p.ctx)
		if err != nil {
			return err
		}
		for _, effort := range runtime.ReasoningEfforts(alias) {
			p.add(effort, "set:/model effort "+effort)
		}
	}
	p.add("Back to settings", "settings")
	return nil
}

// toggle is an on/off page for a command that takes "on" or "off".
func (p *controlPanel) toggle(command string) error {
	if err := p.report(command); err != nil {
		return err
	}
	p.add("On", "set:"+command+" on")
	p.add("Off", "set:"+command+" off")
	p.add("Back to settings", "settings")
	return nil
}

// mode offers the approval modes. Auto goes through a confirmation page,
// because it is the one choice that stops Eggy asking at all.
func (p *controlPanel) mode() error {
	if err := p.report("/mode"); err != nil {
		return err
	}
	p.add("Auto", "confirm-auto")
	p.add("Read", "set:/mode normal")
	p.add("Manual", "set:/mode strict")
	p.add("Back to settings", "settings")
	return nil
}

func (p *controlPanel) confirmAuto() {
	p.panel.Text = "**Switch to Auto?**\nI'll read, change and send things for you without asking first. This applies only to your account."
	p.add("Use Auto", "enable-auto")
	p.add("Keep asking", "mode")
}

// applyControl runs a "set:" choice, or the confirmed switch to Auto, and
// returns to the settings page with the result on one line above it.
func (s *CommandService) applyControl(ctx context.Context, action string) (ports.ControlPanel, error) {
	command, ok := strings.CutPrefix(action, "set:")
	if action == "enable-auto" {
		command, ok = "/mode auto", true
	} else if ok {
		ok = s.personalControlCommand(ctx, command)
	}
	if !ok {
		return ports.ControlPanel{}, errors.New("unknown personal control")
	}
	var text string
	if alias, isModel := strings.CutPrefix(command, "/model "); isModel && slices.Contains(s.ModelAliases, alias) && s.AgentRuntime != nil {
		text = s.selectAlias(ctx, alias)
	} else {
		var err error
		if text, _, err = s.Execute(ctx, command); err != nil {
			return ports.ControlPanel{}, err
		}
	}
	panel, err := s.Control(ctx, "settings")
	if err != nil {
		return panel, err
	}
	// The tap's result is one line above the menu. Pasting the whole reply
	// above it grew the message with every tap.
	panel.Text = "✓ " + firstLine(text) + "\n\n" + panel.Text
	return panel, nil
}

func onOff(value bool) string {
	if value {
		return "On"
	}
	return "Off"
}

func (s *CommandService) personalControlCommand(ctx context.Context, command string) bool {
	switch command {
	case "/mode normal", "/mode strict", "/heartbeat on", "/heartbeat off", "/model thinking on", "/model thinking off", "/model effort default", "/model default":
		return true
	}
	for _, alias := range s.ModelAliases {
		if command == "/model "+alias {
			return true
		}
	}
	if s.AgentRuntime != nil {
		alias, err := s.AgentRuntime.SelectedModel(ctx)
		if err == nil {
			for _, effort := range s.AgentRuntime.ReasoningEfforts(alias) {
				if command == "/model effort "+effort {
					return true
				}
			}
		}
	}
	return false
}

// firstLine is the first line of a reply, trimmed, for a one-line confirmation.
func firstLine(text string) string {
	line, _, _ := strings.Cut(strings.TrimSpace(text), "\n")
	return strings.TrimSpace(line)
}

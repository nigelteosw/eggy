package panel

import (
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/nigelteosw/eggy/internal/config"
)

// configSection is one settings card that reads and writes one config.yaml
// section: how its saved state is shown, and how a submitted form is saved.
type configSection struct {
	read  func(cfg config.Config, web WebUIConfig) webResult
	write func(configPath string, named map[string]string, web WebUIConfig) (title string, err error)
}

// configSections is every such card, by the name its routes use. The routes
// are mounted from this table, so a card cannot have a read without a write,
// and a name with neither has no route rather than an empty answer.
var configSections = map[string]configSection{
	"providers":    {readProviders, writeProvider},
	"models":       {readModels, writeModels},
	"google":       {readGoogle, writeGoogle},
	"heartbeat":    {readHeartbeat, writeHeartbeat},
	"tracing":      {readTracing, writeTracing},
	"appearance":   {readAppearance, writeAppearance},
	"agent_runner": {readAgentRunner, writeAgentRunner},
	"terminal":     {readTerminal, writeTerminal},
	"marketplace":  {readMarketplace, writeMarketplace},
	"finance":      {readFinance, writeFinance},
	"eggyflow":     {readEggyFlow, writeEggyFlow},
}

// savedOrOff titles a save for a section that can be switched off, since
// "saved" alone would not say which way the switch went.
func savedOrOff(enabled bool, saved, off string) string {
	if enabled {
		return saved
	}
	return off
}

func enabledField(enabled bool) webField {
	return webField{Label: "enabled", Value: strconv.FormatBool(enabled)}
}

func readProviders(cfg config.Config, _ WebUIConfig) webResult {
	result := webResult{State: webSuccess, TableHeaders: []string{"Provider", "Adapter", "Base URL", "API key env", "Discover models"}}
	for _, name := range slices.Sorted(maps.Keys(cfg.Providers)) {
		provider := cfg.Providers[name]
		discover := "no"
		if provider.DiscoversModels() {
			discover = "yes"
		}
		result.TableRows = append(result.TableRows, []string{name, provider.Adapter, provider.BaseURL, provider.APIKeyEnv, discover})
	}
	return result
}

func writeProvider(configPath string, named map[string]string, _ WebUIConfig) (string, error) {
	input := config.ProviderInput{
		Name: named["name"], Adapter: named["adapter"],
		BaseURL: named["base_url"], APIKeyEnv: named["api_key_env"],
	}
	// Absent leaves the key out and takes the default; only a form that
	// actually carried the control writes a choice down.
	if sent, ok := named["discover_models"]; ok {
		discover := sent != "false"
		input.DiscoverModels = &discover
	}
	return "Set provider " + named["name"] + ".", config.SetProvider(configPath, input)
}

func readModels(cfg config.Config, web WebUIConfig) webResult {
	result := webResult{State: webSuccess, TableHeaders: []string{"Alias", "Provider", "Model", "Reasoning efforts", "Routing"}}
	for _, alias := range slices.Sorted(maps.Keys(cfg.ModelAliases)) {
		model := cfg.ModelAliases[alias]
		result.TableRows = append(result.TableRows, []string{alias, model.Provider, model.Model, strings.Join(model.ReasoningEfforts, ", "), config.DescribeOpenRouterRouting(model.OpenRouter)})
	}
	// Which providers can be browsed rides along with the section the card
	// already fetches, rather than costing a second round trip to answer a
	// question that only changes when config does.
	if web.ModelDiscovery != nil {
		result.Lines = web.ModelDiscovery.DiscoverableProviders()
	}
	// Which providers are OpenRouter rides along the same way, so the card can
	// show OpenRouter-only alias settings for exactly those.
	var openRouter []string
	for _, name := range slices.Sorted(maps.Keys(cfg.Providers)) {
		if cfg.Providers[name].IsOpenRouter() {
			openRouter = append(openRouter, name)
		}
	}
	result.Fields = []webField{
		{Label: "openrouter_providers", Value: strings.Join(openRouter, ",")},
		{Label: "default_model", Value: cfg.Agent.DefaultModel},
		{Label: "image_model", Value: cfg.Agent.ImageModel},
		{Label: "voice_model", Value: cfg.EggyFlow.Model},
		{Label: "voice_provider", Value: cfg.EggyFlow.Provider},
	}
	return result
}

func writeModels(configPath string, named map[string]string, _ WebUIConfig) (string, error) {
	// Each default model is a single choice saved from the same card rather
	// than a section of its own.
	if defaultModel, sent := named["default_model"]; sent {
		return "Saved the default text model.", config.SetDefaultModel(configPath, defaultModel)
	}
	if imageModel, sent := named["image_model"]; sent {
		return "Saved the image model.", config.SetImageModel(configPath, imageModel)
	}
	if voiceModel, sent := named["voice_model"]; sent {
		return "Saved the voice model.", config.SetVoiceModel(configPath, voiceModel)
	}
	input, err := config.Values(named).ModelAliasInput(named["alias"])
	if err != nil {
		return "", err
	}
	return "Set model " + named["alias"] + ".", config.SetModelAlias(configPath, input)
}

// readGoogle is one row, because there is one grant. A second row would
// suggest per-product configuration that does not exist.
func readGoogle(cfg config.Config, web WebUIConfig) webResult {
	state := "disabled"
	if cfg.Google.Enabled {
		state = "enabled"
	}
	result := webResult{
		State:        webSuccess,
		TableHeaders: []string{"State", "Client ID", "Client secret env", "Products", "Connected as", "Expected email"},
		TableRows: [][]string{{
			state, cfg.Google.ClientID, cfg.Google.ClientSecretEnv, strings.Join(cfg.Google.Products, ", "),
			googleConnectedAs(web), cfg.Google.ExpectedEmail,
		}},
	}
	clientType := cfg.Google.ClientType
	if clientType == "" {
		clientType = config.GoogleClientDesktop
	}
	result.Fields = append(googleApprovalFields(cfg, web.GoogleActions),
		webField{Label: "client_type", Value: clientType},
		webField{Label: "callback_url", Value: strings.TrimRight(cfg.Server.PublicBaseURL, "/") + GoogleCallbackPath})
	// Offered only when the running adapter's login comes back here. The
	// stored client type alone would offer it before the restart that makes
	// it true.
	if web.GoogleLogin != nil {
		result.Fields = append(result.Fields, webField{Label: "connect_url", Value: googleLoginPath})
	}
	return result
}

// googleConnectedAs is the grant's verified identity. Which account the grant
// is for, beside the one it is supposed to be for, is what a user needs to
// notice a personal account connected by mistake.
func googleConnectedAs(web WebUIConfig) string {
	if web.GoogleConnection == nil {
		return "not connected"
	}
	connection, err := web.GoogleConnection.Connection()
	if err != nil || !connection.Authorized {
		return "not connected"
	}
	if connection.Email == "" {
		return "unverified"
	}
	return connection.Email
}

func writeGoogle(configPath string, named map[string]string, web WebUIConfig) (string, error) {
	// Decoded by internal/config, not mapped field by field here: the chat
	// surface decodes the same keys through the same function, so neither
	// surface can grow a field the other does not know about.
	input, err := config.Values(named).GoogleInput()
	if err != nil {
		return "", err
	}
	// Three states through one pointer, the same distinction the setting
	// itself turns on: absent leaves the stored list alone, a pointer to nil
	// restores the default by removing the key, and a pointer to a list --
	// empty included -- replaces it.
	if mode, sent := named["require_approval_mode"]; sent {
		entries := config.SplitCommaList(named["require_approval"])
		if mode == "default" {
			entries = nil
		} else if entries == nil {
			entries = []string{}
		}
		if err := checkGoogleApprovals(entries, web.GoogleActions); err != nil {
			return "", err
		}
		input.RequireApproval = &entries
	}
	return "Saved Google Workspace.", config.SetGoogle(configPath, input)
}

// readHeartbeat is one row, like Google: there is one heartbeat.
func readHeartbeat(cfg config.Config, _ WebUIConfig) webResult {
	// A zero interval is "off" rather than "0s": off is the state the owner
	// is looking for, and a duration that means off reads like a
	// misconfiguration.
	interval := "off"
	if cfg.Heartbeat.Interval.Value() > 0 {
		interval = cfg.Heartbeat.Interval.Value().String()
	}
	instruction := cfg.Heartbeat.Instruction
	if strings.TrimSpace(instruction) == "" {
		instruction = "(built-in default)"
	}
	// The window and the history relaxation are reported even though only the
	// window is settable here: a setting the panel hides is one the owner
	// cannot discover is on.
	window := "any hour"
	if hours := cfg.Heartbeat.ActiveHours; hours.Configured() {
		window = hours.Start + "-" + hours.End
	}
	history := "isolated"
	if cfg.Heartbeat.IncludeRecentHistory {
		history = "recent history (config.yaml only)"
	}
	return webResult{
		State:        webSuccess,
		TableHeaders: []string{"Interval", "Instruction", "Active hours", "Context"},
		TableRows:    [][]string{{interval, instruction, window, history}},
	}
}

func writeHeartbeat(configPath string, named map[string]string, _ WebUIConfig) (string, error) {
	err := config.SetHeartbeat(configPath, named["interval"], named["instruction"], named["active_start"], named["active_end"])
	return savedOrOff(strings.TrimSpace(named["interval"]) != "", "Saved heartbeat.", "Heartbeat turned off."), err
}

// readTracing is one row: there is one trace recorder. Off is reported as
// off rather than as limits that never apply.
func readTracing(cfg config.Config, _ WebUIConfig) webResult {
	state := "on"
	if !cfg.Tracing.Active() {
		state = "off"
	}
	return webResult{
		State:        webSuccess,
		TableHeaders: []string{"Tracing", "Turns kept", "Kept for", "Max body"},
		TableRows: [][]string{{
			state,
			strconv.Itoa(cfg.Tracing.KeepTurns),
			cfg.Tracing.Retention.Value().String(),
			strconv.FormatInt(cfg.Tracing.MaxBodyBytes, 10),
		}},
	}
}

func writeTracing(configPath string, named map[string]string, _ WebUIConfig) (string, error) {
	err := config.SetTracing(configPath, named["enabled"], named["keep_turns"], named["retention"], named["max_body_bytes"])
	return savedOrOff(named["enabled"] != "false", "Saved tracing.", "Tracing turned off."), err
}

func readAppearance(cfg config.Config, _ WebUIConfig) webResult {
	return webResult{State: webSuccess, Fields: []webField{{Label: "theme", Value: cfg.Appearance.ResolvedTheme()}}}
}

func writeAppearance(configPath string, named map[string]string, _ WebUIConfig) (string, error) {
	return "Saved appearance.", config.SetAppearance(configPath, named["theme"])
}

// The extension cards below report the saved state. Whether the extension is
// running comes from the session's feature list, and each card compares the
// two to say "restart to apply".

// readAgentRunner sends skills as name=true pairs, in the order the config
// lists them.
func readAgentRunner(cfg config.Config, web WebUIConfig) webResult {
	return webResult{State: webSuccess, Fields: []webField{
		enabledField(cfg.AgentRunner.Enabled),
		{Label: "model", Value: cfg.AgentRunner.Model},
		{Label: "skills", Value: agentSkillPairs(cfg.AgentRunner.Skills)},
		{Label: "running", Value: strconv.FormatBool(web.AgentRunner != nil)},
	}}
}

func writeAgentRunner(configPath string, named map[string]string, _ WebUIConfig) (string, error) {
	enabled := named["enabled"] == "true"
	err := config.SetAgentRunner(configPath, enabled, named["model"], parseAgentSkillPairs(named["skills"]))
	return savedOrOff(enabled, "Saved Agent Runner.", "Agent Runner turned off."), err
}

func readTerminal(cfg config.Config, _ WebUIConfig) webResult {
	return webResult{State: webSuccess, Fields: []webField{enabledField(cfg.Terminal.Enabled)}}
}

func writeTerminal(configPath string, named map[string]string, _ WebUIConfig) (string, error) {
	enabled := named["enabled"] == "true"
	return savedOrOff(enabled, "Saved the terminal.", "Terminal turned off."), config.SetTerminalEnabled(configPath, enabled)
}

func readMarketplace(cfg config.Config, _ WebUIConfig) webResult {
	return webResult{State: webSuccess, Fields: []webField{enabledField(cfg.Marketplace.Enabled)}}
}

func writeMarketplace(configPath string, named map[string]string, _ WebUIConfig) (string, error) {
	enabled := named["enabled"] == "true"
	return savedOrOff(enabled, "Saved the marketplace.", "Marketplace turned off."), config.SetMarketplaceEnabled(configPath, enabled)
}

// readFinance sends the currency list along, so the dropdown is built from
// the one list the service validates against.
func readFinance(cfg config.Config, _ WebUIConfig) webResult {
	return webResult{State: webSuccess, Fields: []webField{
		enabledField(cfg.Finance.Enabled),
		{Label: "currency", Value: cfg.Finance.Currency},
		{Label: "currencies", Value: strings.Join(config.FinanceCurrencies, ",")},
	}}
}

func writeFinance(configPath string, named map[string]string, _ WebUIConfig) (string, error) {
	enabled := named["enabled"] == "true"
	return savedOrOff(enabled, "Saved finance.", "Finance turned off."), config.SetFinance(configPath, enabled, named["currency"])
}

func readEggyFlow(cfg config.Config, _ WebUIConfig) webResult {
	return webResult{State: webSuccess, Fields: []webField{
		enabledField(cfg.EggyFlow.Enabled),
		{Label: "provider", Value: cfg.EggyFlow.Provider},
		{Label: "model", Value: cfg.EggyFlow.Model},
		{Label: "language", Value: cfg.EggyFlow.Language},
		{Label: "openrouter_providers", Value: strings.Join(cfg.OpenRouterProviders(), ",")},
	}}
}

func writeEggyFlow(configPath string, named map[string]string, _ WebUIConfig) (string, error) {
	enabled := named["enabled"] == "true"
	return savedOrOff(enabled, "Saved EggyFlow.", "EggyFlow turned off."), config.SetEggyFlow(configPath, enabled, named["provider"], named["model"], named["language"])
}

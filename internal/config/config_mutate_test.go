package config

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestSetProviderAddsEntryAndRejectsInvalidURL(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte(validConfig()), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := SetProvider(path, ProviderInput{Name: "openrouter", Adapter: "openai_compatible", BaseURL: "https://openrouter.ai/api/v1", APIKeyEnv: "OPENROUTER_API_KEY"}); err != nil {
		t.Fatal(err)
	}
	reloaded, _, err := LoadConfig(path, mapEnv(testSecrets()))
	if err != nil {
		t.Fatal(err)
	}
	provider, ok := reloaded.Providers["openrouter"]
	if !ok || provider.BaseURL != "https://openrouter.ai/api/v1" || provider.APIKeyEnv != "OPENROUTER_API_KEY" {
		t.Fatalf("openrouter provider = %#v, ok=%v", provider, ok)
	}
	if _, ok := reloaded.Providers["deepseek"]; !ok {
		t.Fatal("existing deepseek provider was dropped")
	}

	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	err = SetProvider(path, ProviderInput{Name: "broken", Adapter: "openai_compatible", BaseURL: "not-a-url", APIKeyEnv: "BROKEN_API_KEY"})
	if err == nil || !strings.Contains(err.Error(), "base_url") {
		t.Fatalf("error = %v", err)
	}
	assertFileBytes(t, path, before)
}

func TestSetModelAliasAddsEntryAndRejectsUnknownProvider(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte(validConfig()), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := SetModelAlias(path, ModelAliasInput{Alias: "deepseek-fast", Provider: "deepseek", Model: "deepseek-v4-flash"}); err != nil {
		t.Fatal(err)
	}
	reloaded, _, err := LoadConfig(path, mapEnv(testSecrets()))
	if err != nil {
		t.Fatal(err)
	}
	model, ok := reloaded.ModelAliases["deepseek-fast"]
	if !ok || model.Provider != "deepseek" || model.Model != "deepseek-v4-flash" || len(model.ReasoningEfforts) != 0 {
		t.Fatalf("deepseek-fast model = %#v, ok=%v", model, ok)
	}

	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	err = SetModelAlias(path, ModelAliasInput{Alias: "orphan", Provider: "does-not-exist", Model: "some-model"})
	if err == nil || !strings.Contains(err.Error(), "unknown provider") {
		t.Fatalf("error = %v", err)
	}
	assertFileBytes(t, path, before)
}

func TestSetModelAliasAcceptsAndRejectsReasoningEfforts(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte(validConfig()), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := SetModelAlias(path, ModelAliasInput{Alias: "deepseek-pro", Provider: "deepseek", Model: "deepseek-v4-pro", ReasoningEfforts: []string{"low", "medium", "high", "max"}}); err != nil {
		t.Fatal(err)
	}
	reloaded, _, err := LoadConfig(path, mapEnv(testSecrets()))
	if err != nil {
		t.Fatal(err)
	}
	model, ok := reloaded.ModelAliases["deepseek-pro"]
	if !ok || strings.Join(model.ReasoningEfforts, ",") != "low,medium,high,max" {
		t.Fatalf("deepseek-pro model = %#v, ok=%v", model, ok)
	}

	err = SetModelAlias(path, ModelAliasInput{Alias: "deepseek-pro", Provider: "deepseek", Model: "deepseek-v4-pro", ReasoningEfforts: []string{"extreme"}})
	if err == nil || !strings.Contains(err.Error(), "invalid reasoning effort") {
		t.Fatalf("error = %v", err)
	}
}

func TestSetModelAliasWritesOpenRouterRoutingOnlyForOpenRouter(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte(validConfig()), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := SetProvider(path, ProviderInput{Name: "openrouter", Adapter: "openai_compatible", BaseURL: "https://openrouter.ai/api/v1", APIKeyEnv: "OPENROUTER_API_KEY"}); err != nil {
		t.Fatal(err)
	}
	off := false
	routing := &OpenRouterRoutingConfig{Order: []string{"anthropic", "amazon-bedrock"}, Ignore: []string{"deepinfra"}, AllowFallbacks: &off, Sort: "price"}
	if err := SetModelAlias(path, ModelAliasInput{Alias: "sonnet", Provider: "openrouter", Model: "anthropic/claude-sonnet-5", OpenRouter: routing}); err != nil {
		t.Fatal(err)
	}
	secrets := testSecrets()
	secrets["OPENROUTER_API_KEY"] = "openrouter-key"
	reloaded, _, err := LoadConfig(path, mapEnv(secrets))
	if err != nil {
		t.Fatal(err)
	}
	got := reloaded.ModelAliases["sonnet"].OpenRouter
	if got == nil || strings.Join(got.Order, ",") != "anthropic,amazon-bedrock" || got.Sort != "price" || got.AllowFallbacks == nil || *got.AllowFallbacks {
		t.Fatalf("routing=%#v", got)
	}
	if line, _ := GetModelAliasesConfigText(path); !strings.Contains(line, "openrouter=order:anthropic,amazon-bedrock ignore:deepinfra allow_fallbacks:false sort:price") {
		t.Fatalf("describe=%q", line)
	}

	// An all-blank block is the same as none: no openrouter key is written.
	if err := SetModelAlias(path, ModelAliasInput{Alias: "sonnet", Provider: "openrouter", Model: "anthropic/claude-sonnet-5", OpenRouter: &OpenRouterRoutingConfig{}}); err != nil {
		t.Fatal(err)
	}
	if reloaded, _, err = LoadConfig(path, mapEnv(secrets)); err != nil || reloaded.ModelAliases["sonnet"].OpenRouter != nil {
		t.Fatalf("routing=%#v err=%v, want an all-blank block written as none", reloaded.ModelAliases["sonnet"].OpenRouter, err)
	}

	for _, bad := range []ModelAliasInput{
		{Alias: "routed", Provider: "deepseek", Model: "deepseek-v4-pro", OpenRouter: &OpenRouterRoutingConfig{Sort: "price"}},
		{Alias: "sonnet", Provider: "openrouter", Model: "m", OpenRouter: &OpenRouterRoutingConfig{Sort: "cheapest"}},
		{Alias: "sonnet", Provider: "openrouter", Model: "m", OpenRouter: &OpenRouterRoutingConfig{Only: []string{"anthropic"}, Ignore: []string{"anthropic"}}},
	} {
		if err := SetModelAlias(path, bad); err == nil {
			t.Fatalf("input %#v was accepted", bad)
		}
	}
}

func TestValuesDecodeModelAliasInput(t *testing.T) {
	input, err := (Values{"provider": "openrouter", "model": "m", "reasoning_efforts": "low, high", "openrouter_ignore": "deepinfra, ", "openrouter_allow_fallbacks": "true"}).ModelAliasInput("a")
	if err != nil {
		t.Fatal(err)
	}
	if input.Alias != "a" || strings.Join(input.ReasoningEfforts, ",") != "low,high" || input.OpenRouter == nil ||
		strings.Join(input.OpenRouter.Ignore, ",") != "deepinfra" || input.OpenRouter.AllowFallbacks == nil || !*input.OpenRouter.AllowFallbacks {
		t.Fatalf("input=%#v", input)
	}
	plain, err := (Values{"provider": "deepseek", "model": "m", "openrouter_order": "", "openrouter_allow_fallbacks": ""}).ModelAliasInput("b")
	if err != nil || plain.OpenRouter != nil {
		t.Fatalf("input=%#v err=%v, want no routing block from blank fields", plain, err)
	}
	if _, err := (Values{"openrouter_allow_fallbacks": "maybe"}).ModelAliasInput("c"); err == nil {
		t.Fatal("want a boolean field error")
	}
}

func TestRemoveModelAliasDeletesAnAliasButRefusesTheDefault(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte(validConfig()), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := SetModelAlias(path, ModelAliasInput{Alias: "deepseek-fast", Provider: "deepseek", Model: "deepseek-v4-flash"}); err != nil {
		t.Fatal(err)
	}
	if err := RemoveModelAlias(path, "deepseek-fast"); err != nil {
		t.Fatal(err)
	}
	reloaded, err := LoadDocument(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, exists := reloaded.ModelAliases["deepseek-fast"]; exists {
		t.Fatal("removed model alias is still configured")
	}

	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := RemoveModelAlias(path, "deepseek-pro"); err == nil || !strings.Contains(err.Error(), "default_model") {
		t.Fatalf("removing default model error = %v", err)
	}
	assertFileBytes(t, path, before)
}

func TestSetMCPServerAddsNewServerWithSaneDefaults(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte(validConfig()), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := SetMCPServer(path, MCPServerInput{Name: "railway", URL: "https://mcp.railway.com", Auth: "oauth", BearerTokenEnv: "", Enabled: true}); err != nil {
		t.Fatal(err)
	}
	env := testSecrets()
	env["RAILWAY_MCP_TOKEN"] = "unused"
	reloaded, _, err := LoadConfig(path, mapEnv(env))
	if err != nil {
		t.Fatal(err)
	}
	server, ok := reloaded.MCP.Servers["railway"]
	if !ok || server.URL != "https://mcp.railway.com" || server.Auth != "oauth" || !server.Enabled {
		t.Fatalf("railway server = %#v, ok=%v", server, ok)
	}
	if server.Transport != "streamable-http" {
		t.Fatalf("transport = %q, want streamable-http", server.Transport)
	}
	if server.ConnectTimeout.Value() != 10*time.Second || server.Timeout.Value() != time.Minute || server.MaxOutputBytes != 128<<10 {
		t.Fatalf("defaults not applied: %#v", server)
	}
}

func TestSetMCPServerRefusesStdioServer(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	body := validConfig() + `
mcp:
  servers:
    filesystem:
      transport: stdio
      auth: none
      command: npx
      enabled: true
`
	before := []byte(body)
	if err := os.WriteFile(path, before, 0o600); err != nil {
		t.Fatal(err)
	}
	err := SetMCPServer(path, MCPServerInput{Name: "filesystem", URL: "https://mcp.example.com", Auth: "none", BearerTokenEnv: "", Enabled: true})
	if err == nil || !strings.Contains(err.Error(), "stdio transport") {
		t.Fatalf("error = %v", err)
	}
	assertFileBytes(t, path, before)
}

func TestSetMCPServerPreservesToolFilterWhenEditingEssentialsOnly(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	body := validConfig() + `
mcp:
  servers:
    railway:
      url: https://mcp.railway.com
      transport: streamable-http
      auth: bearer-env
      bearer_token_env: RAILWAY_MCP_TOKEN
      enabled: true
      tool_filter:
        include: [list-projects, get-logs]
`
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	// Only flip "enabled" through the essentials-only web form; tool_filter,
	// transport, and timeouts must survive untouched.
	if err := SetMCPServer(path, MCPServerInput{Name: "railway", URL: "https://mcp.railway.com", Auth: "bearer-env", BearerTokenEnv: "RAILWAY_MCP_TOKEN", Enabled: false}); err != nil {
		t.Fatal(err)
	}
	env := testSecrets()
	env["RAILWAY_MCP_TOKEN"] = "unused"
	reloaded, _, err := LoadConfig(path, mapEnv(env))
	if err != nil {
		t.Fatal(err)
	}
	server := reloaded.MCP.Servers["railway"]
	if server.Enabled {
		t.Fatal("expected enabled=false after edit")
	}
	if strings.Join(server.ToolFilter.Include, ",") != "list-projects,get-logs" {
		t.Fatalf("tool_filter.include was not preserved: %#v", server.ToolFilter)
	}
}

func TestSetMCPServerRejectsNonHTTPSURL(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	before := []byte(validConfig())
	if err := os.WriteFile(path, before, 0o600); err != nil {
		t.Fatal(err)
	}
	err := SetMCPServer(path, MCPServerInput{Name: "railway", URL: "http://mcp.railway.com", Auth: "oauth", BearerTokenEnv: "", Enabled: true})
	if err == nil || !strings.Contains(err.Error(), "HTTPS") {
		t.Fatalf("error = %v", err)
	}
	assertFileBytes(t, path, before)
}

func TestRemoveMCPServerDeletesEntry(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte(validConfig()), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := SetMCPServer(path, MCPServerInput{Name: "railway", URL: "https://mcp.railway.com", Auth: "oauth", BearerTokenEnv: "", Enabled: true}); err != nil {
		t.Fatal(err)
	}
	if err := RemoveMCPServer(path, "railway"); err != nil {
		t.Fatal(err)
	}
	reloaded, _, err := LoadConfig(path, mapEnv(testSecrets()))
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := reloaded.MCP.Servers["railway"]; ok {
		t.Fatal("expected railway server to be removed")
	}
}

func TestRemoveMCPServerRejectsUnknownName(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	before := []byte(validConfig())
	if err := os.WriteFile(path, before, 0o600); err != nil {
		t.Fatal(err)
	}
	err := RemoveMCPServer(path, "does-not-exist")
	if err == nil || !strings.Contains(err.Error(), "not configured") {
		t.Fatalf("error = %v", err)
	}
	assertFileBytes(t, path, before)
}

func TestGetMCPServersConfigListsServers(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte(validConfig()), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := SetMCPServer(path, MCPServerInput{Name: "railway", URL: "https://mcp.railway.com", Auth: "oauth", BearerTokenEnv: "", Enabled: true}); err != nil {
		t.Fatal(err)
	}
	servers, err := GetMCPServersConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(servers) != 1 || servers["railway"].URL != "https://mcp.railway.com" {
		t.Fatalf("servers = %#v", servers)
	}
}

func TestGetConfigTextFormatsEachSection(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte(validConfig()), 0o600); err != nil {
		t.Fatal(err)
	}
	providers, err := GetProvidersConfigText(path)
	if err != nil || providers != "deepseek  adapter=openai_compatible  base_url=https://api.deepseek.com  api_key_env=DEEPSEEK_API_KEY" {
		t.Fatalf("providers text = %q, err=%v", providers, err)
	}
	models, err := GetModelAliasesConfigText(path)
	if err != nil || models != "deepseek-pro  provider=deepseek  model=deepseek-v4-pro" {
		t.Fatalf("models text = %q, err=%v", models, err)
	}
}

func TestShowConfigTextDumpsWholeFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte(validConfig()), 0o600); err != nil {
		t.Fatal(err)
	}
	text, err := ShowConfigText(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"deepseek", "public_base_url"} {
		if !strings.Contains(text, want) {
			t.Fatalf("show text missing %q: %s", want, text)
		}
	}
}

// A hand-registered OAuth client is the only way to authorize against a server
// without dynamic client registration, so a surface must be able to set one --
// and must not drop it when a later edit changes something else.
func TestSetMCPServerKeepsPreRegisteredOAuthClientAcrossEdits(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte(validConfig()), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := SetMCPServer(path, MCPServerInput{
		Name: "calendar", URL: "https://calendarmcp.googleapis.com/mcp/v1", Auth: "oauth",
		OAuthClientID: "eggy.apps.googleusercontent.com", OAuthClientSecretEnv: "GOOGLE_CLIENT_SECRET", Enabled: true,
	}); err != nil {
		t.Fatal(err)
	}
	servers, err := GetMCPServersConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	if servers["calendar"].OAuthClientID != "eggy.apps.googleusercontent.com" || servers["calendar"].OAuthClientSecretEnv != "GOOGLE_CLIENT_SECRET" {
		t.Fatalf("server=%#v", servers["calendar"])
	}

	if err := SetMCPServer(path, MCPServerInput{
		Name: "calendar", URL: "https://calendarmcp.googleapis.com/mcp/v2", Auth: "oauth", Enabled: true,
	}); err != nil {
		t.Fatal(err)
	}
	servers, _ = GetMCPServersConfig(path)
	if servers["calendar"].OAuthClientID == "" || servers["calendar"].OAuthClientSecretEnv == "" {
		t.Fatalf("editing the url dropped the registered client: %#v", servers["calendar"])
	}
	if servers["calendar"].URL != "https://calendarmcp.googleapis.com/mcp/v2" {
		t.Fatalf("server=%#v", servers["calendar"])
	}
}

// The client secret is named, never stored: a secret value in config.yaml is
// the one thing Eggy's configuration rules forbid outright.
func TestSetMCPServerRejectsOAuthClientCredentialsWithoutOAuth(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte(validConfig()), 0o600); err != nil {
		t.Fatal(err)
	}
	err := SetMCPServer(path, MCPServerInput{
		Name: "tickets", URL: "https://mcp.example.com", Auth: "none",
		OAuthClientID: "some-client", Enabled: true,
	})
	if err == nil {
		t.Fatal("oauth client credentials were accepted on a non-oauth server")
	}
	err = SetMCPServer(path, MCPServerInput{
		Name: "tickets", URL: "https://mcp.example.com", Auth: "oauth",
		OAuthClientSecretEnv: "not a variable name", OAuthClientID: "some-client", Enabled: true,
	})
	if err == nil {
		t.Fatal("an invalid environment variable name was accepted")
	}
}

// A stored oauth_client_secret_env that no longer validates must not make
// every later edit fail: the owner cannot see or clear that field from any
// surface, so an unusable value is dropped rather than carried forward.
func TestSetMCPServerRecoversFromAnUnusableStoredSecretEnv(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	body := validConfig() + `mcp:
  servers:
    calendar:
      url: "https://calendarmcp.googleapis.com/mcp/v1"
      transport: "streamable-http"
      auth: "oauth"
      oauth_client_id: "eggy.apps.googleusercontent.com"
      oauth_client_secret_env: "GOCSPX-not-a-variable-name"
      enabled: true
`
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	// Editing something unrelated must succeed rather than fail on the stored
	// field the owner never sees.
	if err := SetMCPServer(path, MCPServerInput{
		Name: "calendar", URL: "https://calendarmcp.googleapis.com/mcp/v1", Auth: "oauth", Enabled: true,
	}); err != nil {
		t.Fatalf("edit blocked by an unusable stored value: %v", err)
	}
	servers, err := GetMCPServersConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	if servers["calendar"].OAuthClientSecretEnv != "" {
		t.Fatalf("unusable value survived: %#v", servers["calendar"])
	}

	// And supplying a good one still works.
	if err := SetMCPServer(path, MCPServerInput{
		Name: "calendar", URL: "https://calendarmcp.googleapis.com/mcp/v1", Auth: "oauth",
		OAuthClientID: "eggy.apps.googleusercontent.com", OAuthClientSecretEnv: "GOOGLE_CLIENT_SECRET", Enabled: true,
	}); err != nil {
		t.Fatal(err)
	}
	servers, _ = GetMCPServersConfig(path)
	if servers["calendar"].OAuthClientSecretEnv != "GOOGLE_CLIENT_SECRET" {
		t.Fatalf("server=%#v", servers["calendar"])
	}
}

func TestSetGooglePreservesWhatASurfaceCannotSee(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	body := validConfig() + `
google:
  enabled: true
  client_id: "old.apps.googleusercontent.com"
  client_secret_env: "GOOGLE_CLIENT_SECRET"
  products: ["calendar"]
  scopes: ["https://www.googleapis.com/auth/calendar.readonly"]
  max_output_bytes: 4096
`
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := SetGoogle(path, GoogleInput{Enabled: true, Products: []string{"gmail", "calendar"}}); err != nil {
		t.Fatal(err)
	}
	env := testSecrets()
	env["GOOGLE_CLIENT_SECRET"] = "secret"
	reloaded, _, err := LoadConfig(path, mapEnv(env))
	if err != nil {
		t.Fatal(err)
	}
	google := reloaded.Google
	// A surface edit that blanked the client id, the narrowed scopes, or the
	// output bound would be a config the owner never asked for.
	if google.ClientID != "old.apps.googleusercontent.com" || google.ClientSecretEnv != "GOOGLE_CLIENT_SECRET" {
		t.Fatalf("client fields lost: %#v", google)
	}
	if len(google.Scopes) != 1 || google.MaxOutputBytes != 4096 {
		t.Fatalf("advanced fields lost: %#v", google)
	}
	if len(google.Products) != 2 || google.Products[0] != "calendar" || google.Products[1] != "gmail" {
		t.Fatalf("products=%v, want the new set sorted", google.Products)
	}
}

// A client id copied out of Google's console often carries a space or newline,
// and Google answers the padded id with "OAuth client was not found".
func TestSetGoogleTrimsThePastedClientID(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte(validConfig()), 0o600); err != nil {
		t.Fatal(err)
	}
	input := GoogleInput{Enabled: true, ClientID: " new.apps.googleusercontent.com\n", ClientSecretEnv: "GOOGLE_CLIENT_SECRET", Products: []string{"gmail"}}
	if err := SetGoogle(path, input); err != nil {
		t.Fatal(err)
	}
	env := testSecrets()
	env["GOOGLE_CLIENT_SECRET"] = "secret"
	reloaded, _, err := LoadConfig(path, mapEnv(env))
	if err != nil {
		t.Fatal(err)
	}
	if reloaded.Google.ClientID != "new.apps.googleusercontent.com" {
		t.Fatalf("client_id=%q, want it trimmed", reloaded.Google.ClientID)
	}
}

// A config saved before the trim, or edited by hand, already holds the padded
// id; loading it must heal it rather than keep sending it to Google.
func TestLoadConfigTrimsAStoredGoogleClientID(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	body := validConfig() + `
google:
  enabled: true
  client_id: " padded.apps.googleusercontent.com"
  client_secret_env: "GOOGLE_CLIENT_SECRET"
  products: ["gmail"]
`
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	env := testSecrets()
	env["GOOGLE_CLIENT_SECRET"] = "secret"
	loaded, _, err := LoadConfig(path, mapEnv(env))
	if err != nil {
		t.Fatal(err)
	}
	if loaded.Google.ClientID != "padded.apps.googleusercontent.com" {
		t.Fatalf("client_id=%q, want it trimmed on load", loaded.Google.ClientID)
	}
}

// require_approval has three states and a surface has to be able to reach all
// of them: leave it alone, restore the default by removing the key, or replace
// it -- including with an empty list, which is the owner saying nothing should
// ask. Collapsing any two silently changes what stops.
func TestSetGoogleCarriesAllThreeApprovalStates(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	body := validConfig() + `
google:
  enabled: true
  client_id: "old.apps.googleusercontent.com"
  client_secret_env: "GOOGLE_CLIENT_SECRET"
  products: ["gmail"]
  require_approval: ["gmail.send"]
`
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	env := testSecrets()
	env["GOOGLE_CLIENT_SECRET"] = "secret"
	reload := func() GoogleConfig {
		t.Helper()
		reloaded, _, err := LoadConfig(path, mapEnv(env))
		if err != nil {
			t.Fatal(err)
		}
		return reloaded.Google
	}

	// Absent: an edit to another field leaves the stored list alone.
	if err := SetGoogle(path, GoogleInput{Enabled: true, Products: []string{"gmail", "calendar"}}); err != nil {
		t.Fatal(err)
	}
	if got := reload().RequireApproval; got == nil || len(*got) != 1 || (*got)[0] != "gmail.send" {
		t.Fatalf("require_approval=%v, want the stored list untouched", got)
	}

	// Replaced, with an empty list. It has to survive as an empty list rather
	// than reading back as absent, or "ask me about nothing" silently becomes
	// "ask me about everything that writes".
	empty := []string{}
	if err := SetGoogle(path, GoogleInput{Enabled: true, RequireApproval: &empty}); err != nil {
		t.Fatal(err)
	}
	if got := reload().RequireApproval; got == nil || len(*got) != 0 {
		t.Fatalf("require_approval=%#v, want an empty list rather than none", got)
	}

	// Restored to the default by removing the key, which is what lets an
	// action added by a later version be gated without another edit.
	var cleared []string
	if err := SetGoogle(path, GoogleInput{Enabled: true, RequireApproval: &cleared}); err != nil {
		t.Fatal(err)
	}
	if got := reload().RequireApproval; got != nil {
		t.Fatalf("require_approval=%#v, want the key gone", got)
	}
}

// A rejected config is never written: the owner still has the file they had.
func TestSetGoogleRejectsAnUnknownProduct(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte(validConfig()), 0o600); err != nil {
		t.Fatal(err)
	}
	err := SetGoogle(path, GoogleInput{Enabled: true, ClientID: "x.apps.googleusercontent.com", Products: []string{"gmial"}})
	if err == nil || !strings.Contains(err.Error(), "unknown google product") {
		t.Fatalf("error=%v", err)
	}
	stored, err := storedGoogle(path)
	if err != nil || stored.Enabled {
		t.Fatalf("a rejected write reached the file: %#v err=%v", stored, err)
	}
}

// Disabling must not require re-sending the client, or an owner turning Google
// off from a phone would erase the configuration needed to turn it back on.
func TestSetGoogleDisablesWithoutErasing(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte(validConfig()), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := SetGoogle(path, GoogleInput{Enabled: true, ClientID: "x.apps.googleusercontent.com", Products: []string{"calendar"}}); err != nil {
		t.Fatal(err)
	}
	if err := SetGoogle(path, GoogleInput{Enabled: false}); err != nil {
		t.Fatal(err)
	}
	stored, err := storedGoogle(path)
	if err != nil {
		t.Fatal(err)
	}
	if stored.Enabled || stored.ClientID != "x.apps.googleusercontent.com" || len(stored.Products) != 1 {
		t.Fatalf("stored=%#v", stored)
	}
}

// storedGoogle reads the section back through the loader production uses, so a
// test cannot pass against a shape only the test knows how to read.
func storedGoogle(path string) (GoogleConfig, error) {
	cfg, err := LoadDocument(path)
	return cfg.Google, err
}

func TestSetHeartbeatRoundTripsAnInterval(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte(validConfig()), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := SetHeartbeat(path, "3h", "watch the deploy", "", ""); err != nil {
		t.Fatal(err)
	}
	reloaded, _, err := LoadConfig(path, mapEnv(testSecrets()))
	if err != nil {
		t.Fatal(err)
	}
	if got := reloaded.Heartbeat.Interval.Value(); got != 3*time.Hour {
		t.Fatalf("interval=%v, want 3h", got)
	}
	if reloaded.Heartbeat.Instruction != "watch the deploy" {
		t.Fatalf("instruction=%q", reloaded.Heartbeat.Instruction)
	}
}

// Turning it off is the likeliest reason to open this form, so a blank
// interval must mean off rather than "leave what was there".
func TestSetHeartbeatWithABlankIntervalTurnsItOff(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte(validConfig()+"heartbeat:\n  interval: 3h\n  instruction: watch the deploy\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := SetHeartbeat(path, "", "", "", ""); err != nil {
		t.Fatal(err)
	}
	reloaded, _, err := LoadConfig(path, mapEnv(testSecrets()))
	if err != nil {
		t.Fatal(err)
	}
	if got := reloaded.Heartbeat.Interval.Value(); got != 0 {
		t.Fatalf("interval=%v, want 0 (off)", got)
	}
	// The wording survives, so turning it back on does not mean retyping it.
	if reloaded.Heartbeat.Instruction != "watch the deploy" {
		t.Fatalf("instruction=%q, want the configured wording preserved", reloaded.Heartbeat.Instruction)
	}
}

func TestSetHeartbeatRejectsAnUnparseableInterval(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte(validConfig()), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := SetHeartbeat(path, "every 3 hours", "", "", ""); err == nil || !strings.Contains(err.Error(), "heartbeat.interval") {
		t.Fatalf("error=%v", err)
	}
}

// A web-only deployment has nowhere to deliver unprompted output, so the
// refusal happens at the form rather than in a startup log the owner will
// never read.
func TestSetHeartbeatRefusesWithoutATelegramChannel(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	webOnly := strings.Replace(validConfig(), "telegram:\n  owner_id: 42\n", "owner:\n  id: '42'\n", 1)
	if err := os.WriteFile(path, []byte(webOnly), 0o600); err != nil {
		t.Fatal(err)
	}
	err := SetHeartbeat(path, "3h", "", "", "")
	if err == nil || !strings.Contains(err.Error(), "telegram") {
		t.Fatalf("error=%v", err)
	}
	// Rejected before the file was touched.
	body, readErr := os.ReadFile(path)
	if readErr != nil {
		t.Fatal(readErr)
	}
	if strings.Contains(string(body), "heartbeat") {
		t.Fatal("a refused heartbeat was written to config.yaml anyway")
	}
}

func TestSetAppearanceRoundTripsATheme(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte(validConfig()), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := SetAppearance(path, ThemeLight); err != nil {
		t.Fatal(err)
	}
	reloaded, _, err := LoadConfig(path, mapEnv(testSecrets()))
	if err != nil {
		t.Fatal(err)
	}
	if got := reloaded.Appearance.ResolvedTheme(); got != ThemeLight {
		t.Fatalf("theme=%q, want %q", got, ThemeLight)
	}
}

// An absent section is the common case -- every config written before this
// field existed has one -- and it must resolve to charcoal rather than to "".
func TestAppearanceDefaultsToMatchingTheSystem(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte(validConfig()), 0o600); err != nil {
		t.Fatal(err)
	}
	loaded, _, err := LoadConfig(path, mapEnv(testSecrets()))
	if err != nil {
		t.Fatal(err)
	}
	if got := loaded.Appearance.ResolvedTheme(); got != ThemeSystem {
		t.Fatalf("theme=%q, want %q", got, ThemeSystem)
	}
}

// An unknown theme names no stylesheet, so it would render as neither. It is
// refused at the write rather than stored and discovered at paint time.
func TestSetAppearanceRefusesAnUnknownTheme(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	original := validConfig()
	if err := os.WriteFile(path, []byte(original), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := SetAppearance(path, "solarized"); err == nil {
		t.Fatal("an unknown theme was accepted")
	}
	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(after) != original {
		t.Fatal("a refused theme was written to config.yaml anyway")
	}
}

func TestSetHeartbeatRoundTripsAnActiveHoursWindow(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte(validConfig()), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := SetHeartbeat(path, "3h", "", "08:00", "22:00"); err != nil {
		t.Fatalf("SetHeartbeat: %v", err)
	}
	reloaded, err := LoadDocument(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := reloaded.Heartbeat.ActiveHours; got.Start != "08:00" || got.End != "22:00" {
		t.Fatalf("active_hours=%+v", got)
	}
}

func TestSetHeartbeatRejectsAMalformedWindow(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte(validConfig()), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := SetHeartbeat(path, "3h", "", "8am", "22:00"); err == nil {
		t.Fatal("a malformed window was saved")
	}
}

// include_recent_history relaxes a safety invariant, so no surface writes it:
// a panel save must leave whatever config.yaml says alone.
func TestSetHeartbeatPreservesIncludeRecentHistory(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	body := validConfig() + "heartbeat:\n  interval: 3h\n  include_recent_history: true\n"
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := SetHeartbeat(path, "1h", "", "", ""); err != nil {
		t.Fatalf("SetHeartbeat: %v", err)
	}
	reloaded, err := LoadDocument(path)
	if err != nil {
		t.Fatal(err)
	}
	if !reloaded.Heartbeat.IncludeRecentHistory {
		t.Fatal("a panel save cleared include_recent_history")
	}
}

// discover_models defaults to on, and the default is written as an absent key
// rather than an explicit true: every config that predates the field has to
// keep behaving the same way, and a provider nobody opted out of is browsable.
func TestProviderDiscoveryDefaultsOnAndRoundTripsAnOptOut(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte(validConfig()), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := SetProvider(path, ProviderInput{Name: "quiet", Adapter: "openai_compatible", BaseURL: "https://api.example/v1", APIKeyEnv: "DEEPSEEK_API_KEY"}); err != nil {
		t.Fatal(err)
	}
	reloaded, _, err := LoadConfig(path, mapEnv(testSecrets()))
	if err != nil {
		t.Fatal(err)
	}
	if !reloaded.Providers["quiet"].DiscoversModels() || !reloaded.Providers["deepseek"].DiscoversModels() {
		t.Fatal("an unset discover_models must mean discovery is on")
	}
	body, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(body), "discover_models") {
		t.Fatalf("the default must not be written out:\n%s", body)
	}

	off := false
	if err := SetProvider(path, ProviderInput{Name: "quiet", Adapter: "openai_compatible", BaseURL: "https://api.example/v1", APIKeyEnv: "DEEPSEEK_API_KEY", DiscoverModels: &off}); err != nil {
		t.Fatal(err)
	}
	reloaded, _, err = LoadConfig(path, mapEnv(testSecrets()))
	if err != nil {
		t.Fatal(err)
	}
	if reloaded.Providers["quiet"].DiscoversModels() {
		t.Fatal("an explicit discover_models: false must survive a round trip")
	}
	if !reloaded.Providers["deepseek"].DiscoversModels() {
		t.Fatal("one provider opting out must not opt the others out")
	}
}

func TestAddMCPServerDisabled(t *testing.T) {
	path := marketplaceConfigPath(t, "")
	if err := AddMCPServerDisabled(path, "deploy-tools-api", "https://mcp.example.com/mcp"); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadDocument(path)
	if err != nil {
		t.Fatal(err)
	}
	server, ok := cfg.MCP.Servers["deploy-tools-api"]
	if !ok {
		t.Fatal("server not written")
	}
	if server.Enabled || server.Auth != "oauth" || server.Transport != "streamable-http" || server.URL != "https://mcp.example.com/mcp" {
		t.Fatalf("server = %+v, want disabled oauth streamable-http", server)
	}
	if err := AddMCPServerDisabled(path, "deploy-tools-api", "https://other.example.com/mcp"); err == nil {
		t.Fatal("re-added an existing server name")
	}
}

func TestSetMCPServerApproval(t *testing.T) {
	path := marketplaceConfigPath(t, "")
	if err := AddMCPServerDisabled(path, "deploy-tools-api", "https://mcp.example.com/mcp"); err != nil {
		t.Fatal(err)
	}
	if err := SetMCPServerApproval(path, "deploy-tools-api", true, []string{"search"}, []string{"search", "read"}); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadDocument(path)
	if err != nil {
		t.Fatal(err)
	}
	server := cfg.MCP.Servers["deploy-tools-api"]
	if !server.Enabled || !slices.Equal(server.RequireApproval, []string{"search"}) {
		t.Fatalf("server = %+v, want enabled with require_approval [search]", server)
	}
	if !slices.Equal(server.ToolFilter.Include, []string{"search", "read"}) {
		t.Fatalf("tool_filter.include = %v, want the reviewed tools pinned", server.ToolFilter.Include)
	}
	if err := SetMCPServerApproval(path, "deploy-tools-api", true, nil, nil); err == nil {
		t.Fatal("enabled a server with no reviewed tools, which would allow every tool")
	}
	if err := SetMCPServerApproval(path, "deploy-tools-api", true, []string{"upload"}, []string{"read"}); err == nil {
		t.Fatal("require_approval named a tool that was not reviewed")
	}
	if err := SetMCPServerApproval(path, "missing", true, nil, []string{"read"}); err == nil {
		t.Fatal("set approval on an unconfigured server")
	}
}

func TestSetMCPServerApprovalRefusesStdio(t *testing.T) {
	path := marketplaceConfigPath(t, "\nmcp:\n  servers:\n    local:\n      transport: stdio\n      command: /usr/bin/true\n      auth: none\n      enabled: false\n")
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := SetMCPServerApproval(path, "local", true, nil, []string{"read"}); err == nil || !strings.Contains(err.Error(), "stdio") {
		t.Fatalf("err = %v, want a stdio refusal", err)
	}
	after, _ := os.ReadFile(path)
	if string(before) != string(after) {
		t.Fatal("a refused approval changed the file")
	}
}

func TestCatalogMCPServerEnablesOnlyThroughReview(t *testing.T) {
	path := marketplaceConfigPath(t, "")
	if err := AddMCPServerDisabled(path, "plugin-api", "https://mcp.example.com/mcp"); err != nil {
		t.Fatal(err)
	}
	if err := SetMCPServerEnabled(path, "plugin-api", true); err == nil || !strings.Contains(err.Error(), "Review and enable") {
		t.Fatalf("plain enable err = %v, want a refusal pointing at the review", err)
	}
	if err := SetMCPServer(path, MCPServerInput{Name: "plugin-api", URL: "https://mcp.example.com/mcp", Auth: "oauth", Enabled: true}); err == nil {
		t.Fatal("the add form enabled a catalog server without its review")
	}
	if err := SetMCPServerApproval(path, "plugin-api", true, []string{"write"}, []string{"read", "write"}); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadDocument(path)
	if err != nil {
		t.Fatal(err)
	}
	server := cfg.MCP.Servers["plugin-api"]
	if !server.Enabled || server.ReviewRequired {
		t.Fatalf("server = %+v, want enabled and reviewed", server)
	}
	if err := SetMCPServerEnabled(path, "plugin-api", false); err != nil {
		t.Fatal(err)
	}
	if err := SetMCPServerEnabled(path, "plugin-api", true); err != nil {
		t.Fatalf("re-enabling a reviewed server: %v", err)
	}
}

func TestApprovalNeverWidensAnOwnerFilter(t *testing.T) {
	path := marketplaceConfigPath(t, "\nmcp:\n  servers:\n    hand:\n      transport: streamable-http\n      url: https://mcp.example.com/mcp\n      auth: oauth\n      enabled: false\n      tool_filter:\n        include: [read, search]\n        exclude: [search]\n")
	if err := SetMCPServerApproval(path, "hand", true, []string{"search", "read"}, []string{"read", "search", "write"}); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadDocument(path)
	if err != nil {
		t.Fatal(err)
	}
	server := cfg.MCP.Servers["hand"]
	if !slices.Equal(server.ToolFilter.Include, []string{"read"}) {
		t.Fatalf("include = %v, want only read: within the owner's filter and not excluded", server.ToolFilter.Include)
	}
	if !slices.Equal(server.RequireApproval, []string{"read"}) {
		t.Fatalf("require_approval = %v, want the excluded tool dropped", server.RequireApproval)
	}
}

// The client type is what the owner created in Google's console, and the
// panel is where they say which. A write that does not name it must keep the
// stored one, like every other field a surface may leave out.
func TestSetGoogleCarriesTheClientType(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte(validConfig()), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := SetGoogle(path, GoogleInput{Enabled: true, ClientID: "x.apps.googleusercontent.com", ClientType: "web", Products: []string{"gmail"}}); err != nil {
		t.Fatal(err)
	}
	if err := SetGoogle(path, GoogleInput{Enabled: true, Products: []string{"calendar"}}); err != nil {
		t.Fatal(err)
	}
	stored, err := storedGoogle(path)
	if err != nil || stored.ClientType != "web" {
		t.Fatalf("client_type=%q err=%v, want web kept", stored.ClientType, err)
	}
}

// A Web client sends Google's redirect to Eggy's public address, which Google
// accepts only over HTTPS. Refusing it here is the difference between a
// config error at save and a redirect_uri_mismatch in someone's browser.
func TestGoogleClientTypeIsValidated(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte(validConfig()), 0o600); err != nil {
		t.Fatal(err)
	}
	err := SetGoogle(path, GoogleInput{Enabled: true, ClientID: "x.apps.googleusercontent.com", ClientType: "installed", Products: []string{"gmail"}})
	if err == nil || !strings.Contains(err.Error(), "google.client_type") {
		t.Fatalf("error=%v, want an unknown client type refused", err)
	}

	insecure := strings.Replace(validConfig(), "https://eggy.example", "http://eggy.example", 1)
	if err := os.WriteFile(path, []byte(insecure), 0o600); err != nil {
		t.Fatal(err)
	}
	err = SetGoogle(path, GoogleInput{Enabled: true, ClientID: "x.apps.googleusercontent.com", ClientType: "web", Products: []string{"gmail"}})
	if err == nil || !strings.Contains(err.Error(), "https") {
		t.Fatalf("error=%v, want a web client on plain http refused", err)
	}
}

// System is a stored choice like the other two, so the owner can ask for it
// back after choosing dark or light.
func TestSetAppearanceRoundTripsSystem(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte(validConfig()), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := SetAppearance(path, ThemeDark); err != nil {
		t.Fatal(err)
	}
	if err := SetAppearance(path, ThemeSystem); err != nil {
		t.Fatal(err)
	}
	reloaded, _, err := LoadConfig(path, mapEnv(testSecrets()))
	if err != nil {
		t.Fatal(err)
	}
	if got := reloaded.Appearance.ResolvedTheme(); got != ThemeSystem {
		t.Fatalf("theme=%q, want %q", got, ThemeSystem)
	}
}

// The image model is one of the OpenRouter aliases, and cannot be removed out
// from under the tool that draws with it.
func TestSetImageModelAcceptsOnlyAnOpenRouterAlias(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte(validConfig()), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := SetProvider(path, ProviderInput{Name: "openrouter", Adapter: "openai_compatible", BaseURL: "https://openrouter.ai/api/v1", APIKeyEnv: "OPENROUTER_API_KEY"}); err != nil {
		t.Fatal(err)
	}
	if err := SetModelAlias(path, ModelAliasInput{Alias: "painter", Provider: "openrouter", Model: "google/gemini-2.5-flash-image"}); err != nil {
		t.Fatal(err)
	}
	document, err := LoadDocument(path)
	if err != nil {
		t.Fatal(err)
	}
	for alias, model := range document.ModelAliases {
		if model.Provider != "openrouter" {
			if err := SetImageModel(path, alias); err == nil || !strings.Contains(err.Error(), "OpenRouter") {
				t.Fatalf("non-OpenRouter alias %q accepted: %v", alias, err)
			}
		}
	}
	if err := SetImageModel(path, "missing"); err == nil {
		t.Fatal("unknown alias accepted")
	}
	if err := SetImageModel(path, "painter"); err != nil {
		t.Fatal(err)
	}
	if document, _ = LoadDocument(path); document.Agent.ImageModel != "painter" {
		t.Fatalf("image_model=%q", document.Agent.ImageModel)
	}
	if err := RemoveModelAlias(path, "painter"); err == nil || !strings.Contains(err.Error(), "image model") {
		t.Fatalf("removed the image model: %v", err)
	}
	if err := SetImageModel(path, ""); err != nil {
		t.Fatal(err)
	}
	if body, _ := os.ReadFile(path); strings.Contains(string(body), "image_model") {
		t.Fatalf("cleared image_model still written:\n%s", body)
	}
}

package config

import (
	"bytes"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/nigelteosw/eggy/internal/fsutil/filelock"
	"github.com/nigelteosw/eggy/internal/themes"
	"gopkg.in/yaml.v3"
)

// LoadDocument reads the config file as written and applies defaults, without
// the environment and secret overrides LoadConfig layers on top. Callers that
// display or mutate the stored document want this; callers that need the
// effective runtime configuration want LoadConfig.
func LoadDocument(path string) (Config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return Config{}, fmt.Errorf("open config: %w", err)
	}
	if err := requireLocalLoginShape(data); err != nil {
		return Config{}, err
	}
	var cfg Config
	if err := decodeKnownYAML(data, &cfg); err != nil {
		return Config{}, fmt.Errorf("decode config: %w", err)
	}
	cfg.defaultDataDir(path)
	if err := cfg.applyDefaults(); err != nil {
		return Config{}, err
	}
	return cfg, nil
}

// writeConfigUnlocked persists cfg atomically. Callers must hold the path's
// filelock for the whole load-mutate-write sequence, not just this step, or
// concurrent writers can race: both read the old file, both mutate their own
// copy, and the second write silently discards the first writer's change.
func writeConfigUnlocked(path string, cfg Config) error {
	body, err := yaml.Marshal(cfg)
	if err != nil {
		return fmt.Errorf("marshal config: %w", err)
	}
	return writeFileAtomic(path, body)
}

// writeFileAtomic replaces path with body through a same-directory temporary
// file, so a crash mid-write leaves the previous config intact rather than a
// truncated one the next start cannot parse.
func writeFileAtomic(path string, body []byte) error {
	temporary, err := os.CreateTemp(filepath.Dir(path), ".config-*.tmp")
	if err != nil {
		return fmt.Errorf("persist config: %w", err)
	}
	temporaryPath := temporary.Name()
	defer os.Remove(temporaryPath)
	if err := temporary.Chmod(0o600); err != nil {
		temporary.Close()
		return fmt.Errorf("persist config: %w", err)
	}
	if _, err := temporary.Write(body); err != nil {
		temporary.Close()
		return fmt.Errorf("persist config: %w", err)
	}
	if err := temporary.Sync(); err != nil {
		temporary.Close()
		return fmt.Errorf("persist config: %w", err)
	}
	if err := temporary.Close(); err != nil {
		return fmt.Errorf("persist config: %w", err)
	}
	return os.Rename(temporaryPath, path)
}

// errNoConfigChange tells mutate the document is already what it should be, so
// the write is skipped entirely. Skipped rather than made idempotent: a write
// re-marshals Config, which discards the owner's comments and key order, so a
// migration that finds nothing to migrate must not touch the file at all.
var errNoConfigChange = errors.New("config unchanged")

// editYAMLDocument opens path's document, hands its mapping root to edit, and
// rewrites the file only when edit reports it changed something.
//
// It is the counterpart to mutate for the two callers that must not go through
// Config at all: re-marshalling would discard the owner's comments and key
// order, so the retired-field sweep and the defaults backfill edit the node
// tree in place. Both spelled out the same read-parse-guard preamble, and both
// have to keep the "no change, no write" rule -- a rewrite that changed nothing
// would still reformat the file.
func editYAMLDocument(path string, edit func(root *yaml.Node) (bool, error)) error {
	return filelock.With(path, func() error {
		data, err := os.ReadFile(path)
		if err != nil {
			return fmt.Errorf("open config: %w", err)
		}
		var document yaml.Node
		if err := yaml.Unmarshal(data, &document); err != nil {
			return fmt.Errorf("decode config: %w", err)
		}
		if len(document.Content) == 0 {
			return nil
		}
		root := document.Content[0]
		if root.Kind != yaml.MappingNode {
			return nil
		}
		changed, err := edit(root)
		if err != nil || !changed {
			return err
		}
		return writeYAMLDocument(path, &document)
	})
}

// writeYAMLDocument replaces path with an edited node tree, at the two-space
// indentation the rest of the file already uses.
//
// It is separate from writeConfigUnlocked because these callers edit the
// owner's own document in place rather than re-marshalling a Config: the
// retired-field sweep and the defaults backfill both have to preserve the
// comments and key order re-marshalling would discard.
func writeYAMLDocument(path string, document *yaml.Node) error {
	var body bytes.Buffer
	encoder := yaml.NewEncoder(&body)
	encoder.SetIndent(2)
	if err := encoder.Encode(document); err != nil {
		return fmt.Errorf("marshal config: %w", err)
	}
	if err := encoder.Close(); err != nil {
		return fmt.Errorf("marshal config: %w", err)
	}
	return writeFileAtomic(path, body.Bytes())
}

// mutate is the one config write path: it takes the file lock, loads the
// stored document, hands it to apply, validates the result, and writes it
// atomically. Every Set* helper below is its apply body and nothing else.
//
// It exists because "every config write goes through internal/config under one
// file lock with the same validation" was a rule nine functions each spelled
// out by hand. All nine held it; the tenth is where it breaks, and it breaks
// silently -- a setter that forgets Validate writes a config.yaml the owner
// only discovers at the next restart, in safe mode. This makes the invariant
// the mechanism rather than the convention.
//
// apply may return an error to refuse the write, which is how a setter
// rejects input it can check before validation sees it, or errNoConfigChange
// to say there was nothing to do.
// RefusedError is a config write refused because of what was asked: the change
// or the config it would produce is invalid. Its message is written for the
// owner and safe to show. Any other error from a write (reading, locking,
// writing the file) is an internal failure, whose detail belongs in the log.
type RefusedError struct{ Err error }

func (e RefusedError) Error() string { return e.Err.Error() }

func (e RefusedError) Unwrap() error { return e.Err }

// Refusal returns the owner-facing message when err is a refusal.
func Refusal(err error) (string, bool) {
	var refused RefusedError
	if errors.As(err, &refused) {
		return refused.Error(), true
	}
	return "", false
}

func mutate(path string, apply func(cfg *Config) error) error {
	return filelock.With(path, func() error {
		cfg, err := LoadDocument(path)
		if err != nil {
			return err
		}
		if err := apply(&cfg); err != nil {
			if errors.Is(err, errNoConfigChange) {
				return nil
			}
			return RefusedError{err}
		}
		if err := cfg.Validate(); err != nil {
			return RefusedError{err}
		}
		return writeConfigUnlocked(path, cfg)
	})
}

// ReplaceConfig writes body over the config file, but only once body has been
// proved loadable. Validation runs against a temporary file through LoadConfig
// itself rather than a reimplementation of it, so what is accepted here is
// exactly what the next start accepts -- including the environment overrides
// and required secrets, which a plain decode would not catch.
//
// The owner's bytes are written verbatim: this is the repair path for a config
// the daemon could not parse, and re-marshalling would throw away the comments
// and ordering of the file they are trying to fix.
func ReplaceConfig(path string, body []byte, getenv func(string) string) error {
	return filelock.With(path, func() error {
		candidate, err := os.CreateTemp(filepath.Dir(path), ".config-candidate-*.tmp")
		if err != nil {
			return fmt.Errorf("stage config: %w", err)
		}
		candidatePath := candidate.Name()
		defer os.Remove(candidatePath)
		if err := candidate.Chmod(0o600); err != nil {
			candidate.Close()
			return fmt.Errorf("stage config: %w", err)
		}
		if _, err := candidate.Write(body); err != nil {
			candidate.Close()
			return fmt.Errorf("stage config: %w", err)
		}
		if err := candidate.Close(); err != nil {
			return fmt.Errorf("stage config: %w", err)
		}
		if _, _, err := LoadConfig(candidatePath, getenv); err != nil {
			return err
		}
		return writeFileAtomic(path, body)
	})
}

// ProviderInput is the set of provider fields a surface can set. It is a
// struct for the same reason MCPServerInput is: adding discovery made this the
// fifth positional string, and a run of same-typed strings is how a base URL
// ends up in the api_key_env field.
type ProviderInput struct {
	Name      string
	Adapter   string
	BaseURL   string
	APIKeyEnv string
	// DiscoverModels carries the same three states the field itself has:
	// nil leaves the key out entirely and takes the default (on), and a
	// pointer writes the owner's explicit choice down.
	DiscoverModels *bool
}

func SetProvider(path string, input ProviderInput) error {
	return mutate(path, func(cfg *Config) error {
		if cfg.Providers == nil {
			cfg.Providers = map[string]ProviderConfig{}
		}
		cfg.Providers[input.Name] = ProviderConfig{
			Adapter: input.Adapter, BaseURL: input.BaseURL, APIKeyEnv: input.APIKeyEnv,
			DiscoverModels: input.DiscoverModels,
		}
		return nil
	})
}

// ModelAliasInput is the set of alias fields a surface can set. Routing is
// nil when no field of it was given, so the alias is written without an
// `openrouter:` key rather than with an empty one.
type ModelAliasInput struct {
	Alias            string
	Provider         string
	Model            string
	ReasoningEfforts []string
	OpenRouter       *OpenRouterRoutingConfig
}

// SetModelAlias adds or replaces one alias. Passing no reasoning efforts
// writes an alias without a reasoning-effort option.
// ReservedModelAliases are the words /model reads as its own subcommands, so an
// alias with one of these names could not be selected by typing it. A new alias
// may not take one; an existing one stays selectable from the web panel.
var ReservedModelAliases = []string{"default", "effort", "thinking", "providers", "available", "add"}

func SetModelAlias(path string, input ModelAliasInput) error {
	if slices.Contains(ReservedModelAliases, input.Alias) {
		return fmt.Errorf("%q is a /model command word; choose another alias", input.Alias)
	}
	return mutate(path, func(cfg *Config) error {
		if cfg.ModelAliases == nil {
			cfg.ModelAliases = map[string]ModelAliasConfig{}
		}
		routing := input.OpenRouter
		if routing != nil && routing.IsZero() {
			routing = nil
		}
		cfg.ModelAliases[input.Alias] = ModelAliasConfig{Provider: input.Provider, Model: input.Model, ReasoningEfforts: input.ReasoningEfforts, OpenRouter: routing}
		return nil
	})
}

// SetImageModel names the alias generate_image draws with; empty removes the
// tool. Validation, under the same lock, refuses an alias that is not an
// OpenRouter one.
func SetImageModel(path, alias string) error {
	return mutate(path, func(cfg *Config) error {
		cfg.Agent.ImageModel = strings.TrimSpace(alias)
		return nil
	})
}

func RemoveModelAlias(path, alias string) error {
	alias = strings.TrimSpace(alias)
	return mutate(path, func(cfg *Config) error {
		if _, exists := cfg.ModelAliases[alias]; !exists {
			return fmt.Errorf("model alias %q is not configured", alias)
		}
		if cfg.Agent.ImageModel == alias {
			return fmt.Errorf("model alias %q is the image model; choose another image model first", alias)
		}
		delete(cfg.ModelAliases, alias)
		return nil
	})
}

// MCPServerInput is the set of MCP server fields an owner can set from a
// surface -- the web settings panel or the Telegram /mcp command. It is a
// struct rather than a parameter list because transport made it the seventh
// positional string, and a run of same-typed positional strings is how a URL
// ends up in the auth field.
type MCPServerInput struct {
	Name                 string
	URL                  string
	Transport            string
	Auth                 string
	BearerTokenEnv       string
	OAuthClientID        string
	OAuthClientSecretEnv string
	Enabled              bool
}

// SetMCPServer upserts one MCP server definition from the fields a surface can
// set. An empty Transport keeps whatever the server already had and defaults a
// new server to streamable-http. A stdio server is a local subprocess with a
// command line and an environment allowlist, which belongs in reviewed
// configuration rather than a chat message or a web form: writing one is
// refused here in either direction rather than silently rewritten into an HTTP
// server. Advanced fields no surface exposes (oauth_scopes, tool_filter,
// timeouts) are preserved untouched when editing an existing server; a
// brand-new server gets the same sane defaults Config.applyDefaults would give
// it, so it validates immediately instead of only becoming valid after the
// next config load.
func SetMCPServer(path string, input MCPServerInput) error {
	name := input.Name
	return mutate(path, func(cfg *Config) error {
		if cfg.MCP.Servers == nil {
			cfg.MCP.Servers = map[string]MCPServerConfig{}
		}
		server := cfg.MCP.Servers[name]
		if server.Transport == "stdio" || input.Transport == "stdio" {
			return fmt.Errorf("MCP server %q uses the stdio transport; edit it in config.yaml", name)
		}
		server.URL = input.URL
		if input.Transport != "" {
			server.Transport = input.Transport
		}
		if server.Transport == "" {
			server.Transport = "streamable-http"
		}
		server.Auth = input.Auth
		server.BearerTokenEnv = input.BearerTokenEnv
		// An omitted client id keeps whatever the server already had, so
		// editing a URL does not silently drop a hand-registered client. A
		// stored value that no longer validates is the exception: keeping it
		// would make every later edit fail on a field the owner cannot see or
		// clear from any surface, so an unusable one is dropped instead.
		if input.OAuthClientID != "" {
			server.OAuthClientID = input.OAuthClientID
		}
		switch {
		case input.OAuthClientSecretEnv != "":
			server.OAuthClientSecretEnv = input.OAuthClientSecretEnv
		case !environmentNamePattern.MatchString(server.OAuthClientSecretEnv):
			server.OAuthClientSecretEnv = ""
		}
		if server.OAuthClientID == "" {
			// The secret env is meaningless without the client it belongs to,
			// and validation rejects the pair, so clearing one clears both.
			server.OAuthClientSecretEnv = ""
		}
		if input.Enabled && server.ReviewRequired {
			return errReviewRequired(name)
		}
		server.Enabled = input.Enabled
		cfg.MCP.Servers[name] = server
		// A brand-new server needs the defaults applyDefaults would give it on
		// the next load, so it validates now rather than only after a restart.
		// Taken from there rather than restated here: this copy had drifted
		// already, setting three of the five and leaving failure_threshold and
		// cooldown at zero.
		return cfg.applyDefaults()
	})
}

// SetMCPServerEnabled flips one server's enabled flag without touching
// anything else about it. It is the one MCP edit a stdio server also accepts:
// turning a subprocess server off needs no knowledge of its command or args,
// so refusing it here would force a file edit for the safest possible change.
func SetMCPServerEnabled(path, name string, enabled bool) error {
	return mutate(path, func(cfg *Config) error {
		server, ok := cfg.MCP.Servers[name]
		if !ok {
			return fmt.Errorf("MCP server %q is not configured", name)
		}
		if enabled && server.ReviewRequired {
			return errReviewRequired(name)
		}
		server.Enabled = enabled
		cfg.MCP.Servers[name] = server
		return nil
	})
}

// errReviewRequired refuses a plain enable of a catalog server. Its tools have not
// been reviewed, so enabling it here would let every tool run unasked.
func errReviewRequired(name string) error {
	return fmt.Errorf("MCP server %q came from a marketplace plugin; enable it with Review and enable in Customize → Connectors", name)
}

// RemoveMCPServer deletes one MCP server's config entry. Persisted OAuth
// credentials are retained so re-adding the server does not silently revoke
// its authorization.
func RemoveMCPServer(path, name string) error {
	return mutate(path, func(cfg *Config) error {
		if _, ok := cfg.MCP.Servers[name]; !ok {
			return fmt.Errorf("MCP server %q is not configured", name)
		}
		delete(cfg.MCP.Servers, name)
		return nil
	})
}

// GetMCPServersConfig returns the configured MCP servers keyed by name.
func GetMCPServersConfig(path string) (map[string]MCPServerConfig, error) {
	cfg, err := LoadDocument(path)
	if err != nil {
		return nil, err
	}
	return cfg.MCP.Servers, nil
}

// GoogleInput is the set of Google fields a surface can set. Scopes, timeout,
// and max_output_bytes are deliberately absent: narrowing a consent screen and
// bounding a response are reviewed decisions, and both are preserved untouched
// when a surface edits the rest.
type GoogleInput struct {
	Enabled         bool
	ClientID        string
	ClientSecretEnv string
	ClientType      string
	// ExpectedEmail names Eggy's own Workspace identity; empty leaves the
	// stored one alone. SetExpectedGoogleEmail is how it is cleared.
	ExpectedEmail string
	Products      []string
	// RequireApproval carries three states through one pointer, because the
	// setting itself has three and collapsing any two would silently change
	// what asks. Nil leaves the stored list alone, like every other field
	// here. A pointer to a nil slice removes the key, so each tool's own
	// classification decides -- including actions a later version adds. A
	// pointer to a list replaces it, and a pointer to an empty list is the
	// owner saying nothing should ask.
	RequireApproval *[]string
}

// SetGoogle writes the Google section from the fields a surface can set.
//
// It is upsert-shaped like SetMCPServer for the same reason: the owner editing
// from a phone or a browser is amending one integration, not authoring the
// section, so anything they cannot see must survive the write. Validation runs
// before the file is touched, so an unknown product name or a client id left
// blank is rejected with the existing config still in place.
func SetGoogle(path string, input GoogleInput) error {
	expected, err := expectedGoogleEmail(input.ExpectedEmail)
	if err != nil {
		return err
	}
	return mutate(path, func(cfg *Config) error {
		google := cfg.Google
		google.Enabled = input.Enabled
		if expected != "" {
			google.ExpectedEmail = expected
		}
		// Trimmed because it is pasted from Google's console, and Google
		// reports a padded id as a client that does not exist.
		if clientID := strings.TrimSpace(input.ClientID); clientID != "" {
			google.ClientID = clientID
		}
		if input.ClientSecretEnv != "" {
			google.ClientSecretEnv = input.ClientSecretEnv
		}
		if input.ClientType != "" {
			google.ClientType = input.ClientType
		}
		if len(input.Products) > 0 {
			// Sorted on the way in so the written file has a stable order a
			// surface can round-trip; the spelling rule itself is shared.
			products := normalizeProducts(input.Products)
			slices.Sort(products)
			google.Products = products
		}
		if input.RequireApproval != nil {
			// A pointer to a nil slice is the request to remove the key, so it
			// is stored as no pointer at all rather than as an empty list.
			if *input.RequireApproval == nil {
				google.RequireApproval = nil
			} else {
				google.RequireApproval = input.RequireApproval
			}
		}
		cfg.Google = google
		return nil
	})
}

// SetAppearance writes the owner's web panel theme.
//
// The theme is validated against the names the stylesheet defines rather
// than stored as free text: an unrecognised value would render as no theme,
// and the failure would surface as an unstyled page instead of as a rejected
// form.
func SetAppearance(path, theme string) error {
	trimmed := strings.TrimSpace(theme)
	if !themes.ValidScheme(trimmed) {
		return fmt.Errorf("appearance.theme must be %q, %q or %q", ThemeSystem, ThemeDark, ThemeLight)
	}
	return mutate(path, func(cfg *Config) error {
		cfg.Appearance.Theme = trimmed
		return nil
	})
}

// SetHeartbeat writes the heartbeat section from the fields a surface can set.
//
// include_recent_history is deliberately not among them. It relaxes the
// standing rule that an unprompted turn carries no ambient history, and a
// safety invariant should cost more than a tap on a phone to relax: it stays
// file-only, for the same reason a stdio MCP server's command line does.
//
// Blank active-hours bounds clear the window, following interval rather than
// instruction: turning quiet hours off is a likely reason to open this form,
// and a blank field that silently preserved the old window would be wrong in
// exactly that case.
//
// An empty Interval means off, and off is spelled by writing a zero interval
// rather than by leaving the section as it was: turning the heartbeat off is
// the single most likely reason an owner opens this form, so a blank field
// that silently preserved the old interval would be the wrong default in
// exactly the case that matters. Instruction keeps the upsert shape the other
// setters use -- blank leaves the configured wording alone, since clearing it
// falls back to the built-in prompt anyway.
func SetHeartbeat(path, interval, instruction, activeStart, activeEnd string) error {
	parsed := Duration(0)
	if trimmed := strings.TrimSpace(interval); trimmed != "" {
		value, err := time.ParseDuration(trimmed)
		if err != nil {
			return fmt.Errorf("heartbeat.interval: %w", err)
		}
		parsed = Duration(value)
	}
	return mutate(path, func(cfg *Config) error {
		cfg.Heartbeat.Interval = parsed
		if trimmed := strings.TrimSpace(instruction); trimmed != "" {
			cfg.Heartbeat.Instruction = trimmed
		}
		cfg.Heartbeat.ActiveHours = ActiveHours{Start: strings.TrimSpace(activeStart), End: strings.TrimSpace(activeEnd)}
		if err := cfg.Heartbeat.ActiveHours.Validate(); err != nil {
			return err
		}
		// A heartbeat with nowhere to deliver is refused here rather than
		// saved and ignored, so the owner learns it at the form instead of
		// from a warning in a log they will not read.
		if parsed > 0 && cfg.ProactiveChannel() == "" {
			return errors.New("heartbeat needs a channel for unprompted output, and telegram is the only one today; turn telegram on first")
		}
		return nil
	})
}

func SetTelegramEnabled(path string, enabled bool) error {
	return mutate(path, func(cfg *Config) error {
		cfg.Telegram.Enabled = &enabled
		return nil
	})
}

func LinkTelegramAccount(path, accountID string, telegramUserID int64) error {
	if telegramUserID <= 0 {
		return errors.New("telegram user id must be positive")
	}
	return mutate(path, func(cfg *Config) error {
		if !cfg.TelegramEnabled() {
			return errors.New("Telegram is not enabled")
		}
		index := -1
		for i := range cfg.Accounts {
			if cfg.Accounts[i].ID == accountID {
				index = i
			}
		}
		if index < 0 {
			return fmt.Errorf("account %q is not configured", accountID)
		}
		if existing, ok := cfg.AccountForTelegram(telegramUserID); ok && existing.ID != accountID {
			return fmt.Errorf("telegram user id %d is already linked to another account", telegramUserID)
		}
		if cfg.Accounts[index].TelegramUserID != 0 && cfg.Accounts[index].TelegramUserID != telegramUserID {
			return fmt.Errorf("account %q is already linked; unlink it first", accountID)
		}
		cfg.Accounts[index].TelegramUserID = telegramUserID
		return nil
	})
}

func UnlinkTelegramAccount(path, accountID string) error {
	return mutate(path, func(cfg *Config) error {
		for i := range cfg.Accounts {
			if cfg.Accounts[i].ID == accountID {
				if cfg.Accounts[i].TelegramUserID == 0 {
					return errNoConfigChange
				}
				cfg.Accounts[i].TelegramUserID = 0
				return nil
			}
		}
		return fmt.Errorf("account %q is not configured", accountID)
	})
}

// SetTracing saves the tracing section from the panel's form. Every field
// arrives as the text the owner typed, and a blank one means "leave the
// default in place" rather than zero -- a blank retention box must not be a
// request to keep traces for no time at all.
//
// There is no separate reset entry point: restoring defaults is this function
// called with blanks, which is what the card's button sends. A second path
// that wrote defaults could disagree with this one about what a default is.
func SetTracing(path, enabled, keepTurns, retention, maxBodyBytes string) error {
	parsedKeep := 0
	if trimmed := strings.TrimSpace(keepTurns); trimmed != "" {
		value, err := strconv.Atoi(trimmed)
		if err != nil {
			return fmt.Errorf("tracing.keep_turns: %w", err)
		}
		parsedKeep = value
	}
	parsedRetention := Duration(0)
	if trimmed := strings.TrimSpace(retention); trimmed != "" {
		value, err := time.ParseDuration(trimmed)
		if err != nil {
			return fmt.Errorf("tracing.retention: %w", err)
		}
		parsedRetention = Duration(value)
	}
	parsedBytes := int64(0)
	if trimmed := strings.TrimSpace(maxBodyBytes); trimmed != "" {
		value, err := strconv.ParseInt(trimmed, 10, 64)
		if err != nil {
			return fmt.Errorf("tracing.max_body_bytes: %w", err)
		}
		parsedBytes = value
	}
	return mutate(path, func(cfg *Config) error {
		// Written out rather than left absent, so the file says what the
		// owner chose. Absent and true mean the same thing to the loader, but
		// only one of them survives the owner reading their own config later.
		on := strings.TrimSpace(enabled) != "false"
		cfg.Tracing.Enabled = &on
		cfg.Tracing.KeepTurns = parsedKeep
		cfg.Tracing.Retention = parsedRetention
		cfg.Tracing.MaxBodyBytes = parsedBytes
		// A blank field is a request for the default, and applyDefaults is
		// where every default already lives, so the zeroes left above are
		// filled in by the one function that knows them. It runs before
		// mutate's Validate rather than after it, which is strictly stronger:
		// a value the owner actually typed is never zero, so defaulting can
		// only fill in blanks, and what gets written is then what was checked.
		return cfg.applyDefaults()
	})
}

func GetProvidersConfigText(path string) (string, error) {
	cfg, err := LoadDocument(path)
	if err != nil {
		return "", err
	}
	names := slices.Sorted(maps.Keys(cfg.Providers))
	if len(names) == 0 {
		return "No providers configured.", nil
	}
	lines := make([]string, 0, len(names))
	for _, name := range names {
		provider := cfg.Providers[name]
		lines = append(lines, fmt.Sprintf("%s  adapter=%s  base_url=%s  api_key_env=%s", name, provider.Adapter, provider.BaseURL, provider.APIKeyEnv))
	}
	return strings.Join(lines, "\n"), nil
}

// ProviderNames is the configured provider names, sorted. It exists so a
// surface can offer the owner a choice among them without re-deriving the
// sort or holding a second copy of the config.
func ProviderNames(path string) ([]string, error) {
	cfg, err := LoadDocument(path)
	if err != nil {
		return nil, err
	}
	names := slices.Sorted(maps.Keys(cfg.Providers))
	return names, nil
}

func GetModelAliasesConfigText(path string) (string, error) {
	cfg, err := LoadDocument(path)
	if err != nil {
		return "", err
	}
	aliases := slices.Sorted(maps.Keys(cfg.ModelAliases))
	if len(aliases) == 0 {
		return "No models configured.", nil
	}
	lines := make([]string, 0, len(aliases))
	for _, alias := range aliases {
		model := cfg.ModelAliases[alias]
		line := fmt.Sprintf("%s  provider=%s  model=%s", alias, model.Provider, model.Model)
		if len(model.ReasoningEfforts) > 0 {
			line += "  reasoning_efforts=" + strings.Join(model.ReasoningEfforts, ",")
		}
		if model.OpenRouter != nil {
			line += "  openrouter=" + DescribeOpenRouterRouting(model.OpenRouter)
		}
		lines = append(lines, line)
	}
	return strings.Join(lines, "\n"), nil
}

// ReadConfigText returns the config file exactly as stored, comments and all.
// Safe to expose to the authenticated owner for the same reason ShowConfigText
// is: config.yaml holds environment-variable names, never secret values.
func ReadConfigText(path string) (string, error) {
	body, err := os.ReadFile(path)
	if err != nil {
		return "", fmt.Errorf("open config: %w", err)
	}
	return string(body), nil
}

// ShowConfigText re-marshals the whole config as YAML. Safe to expose in
// full: config.yaml never holds secret values, only environment-variable
// names (api_key_env, credential_env).
func ShowConfigText(path string) (string, error) {
	cfg, err := LoadDocument(path)
	if err != nil {
		return "", err
	}
	body, err := yaml.Marshal(cfg)
	if err != nil {
		return "", fmt.Errorf("marshal config: %w", err)
	}
	return string(body), nil
}

// DescribeOpenRouterRouting renders a routing block as one line, or "" for
// none, in the same spelling on the chat and web surfaces.
func DescribeOpenRouterRouting(routing *OpenRouterRoutingConfig) string {
	if routing == nil {
		return ""
	}
	var parts []string
	if len(routing.Order) > 0 {
		parts = append(parts, "order:"+strings.Join(routing.Order, ","))
	}
	if len(routing.Only) > 0 {
		parts = append(parts, "only:"+strings.Join(routing.Only, ","))
	}
	if len(routing.Ignore) > 0 {
		parts = append(parts, "ignore:"+strings.Join(routing.Ignore, ","))
	}
	if routing.AllowFallbacks != nil {
		parts = append(parts, fmt.Sprintf("allow_fallbacks:%t", *routing.AllowFallbacks))
	}
	if routing.Sort != "" {
		parts = append(parts, "sort:"+routing.Sort)
	}
	return strings.Join(parts, " ")
}

// AddMCPServerDisabled adds a remote MCP server a plugin brought, disabled and
// with OAuth auth, so the owner decides when it runs. An existing name is
// refused rather than overwritten, so a hand-configured server is never replaced.
func AddMCPServerDisabled(path, name, url string) error {
	return mutate(path, func(cfg *Config) error {
		if cfg.MCP.Servers == nil {
			cfg.MCP.Servers = map[string]MCPServerConfig{}
		}
		if _, ok := cfg.MCP.Servers[name]; ok {
			return fmt.Errorf("MCP server %q is already configured", name)
		}
		cfg.MCP.Servers[name] = MCPServerConfig{URL: url, Transport: "streamable-http", Auth: "oauth", ReviewRequired: true}
		return cfg.applyDefaults()
	})
}

// RetargetMCPServer points a catalog server at a new URL in one locked write.
// A new URL is a new server to trust, so it is disabled and marked for review
// again; the owner's tuning of the entry (OAuth client, timeouts, filters) is
// kept, since re-adding it would lose all of that.
func RetargetMCPServer(path, name, url string) error {
	return mutate(path, func(cfg *Config) error {
		server, ok := cfg.MCP.Servers[name]
		if !ok {
			return fmt.Errorf("MCP server %q is not configured", name)
		}
		server.URL = url
		server.Enabled = false
		server.ReviewRequired = true
		cfg.MCP.Servers[name] = server
		return cfg.applyDefaults()
	})
}

// RestoreMCPServer puts one MCP entry back exactly as a snapshot held it, or
// removes it when the snapshot recorded its absence. It is the marketplace's
// rollback, so nothing about the entry is re-derived.
func RestoreMCPServer(path, name string, server MCPServerConfig, existed bool) error {
	return mutate(path, func(cfg *Config) error {
		if !existed {
			delete(cfg.MCP.Servers, name)
			return nil
		}
		if cfg.MCP.Servers == nil {
			cfg.MCP.Servers = map[string]MCPServerConfig{}
		}
		cfg.MCP.Servers[name] = server
		return nil
	})
}

// SetMCPServerApproval enables or disables one server, sets require_approval,
// and pins tool_filter.include to the tools the owner reviewed, all in one locked
// write. The pin is what keeps the review meaningful: require_approval names only
// the tools it protects, so a tool the server adds later would otherwise run
// unasked. With the pin, a new tool stays off until the server is reviewed again.
// Enabling with no reviewed tools is refused, since an empty include allows all.
func SetMCPServerApproval(path, name string, enabled bool, requireApproval, reviewedTools []string) error {
	return mutate(path, func(cfg *Config) error {
		server, ok := cfg.MCP.Servers[name]
		if !ok {
			return fmt.Errorf("MCP server %q is not configured", name)
		}
		// A stdio server is a local program and belongs in reviewed config, the
		// same rule SetMCPServer holds.
		if server.Transport == "stdio" {
			return fmt.Errorf("MCP server %q uses the stdio transport; edit it in config.yaml", name)
		}
		for _, tool := range requireApproval {
			if !slices.Contains(reviewedTools, tool) {
				return fmt.Errorf("MCP server %q require_approval names %q, which was not reviewed", name, tool)
			}
		}
		// Allowed is what was reviewed, never wider than a filter the owner already
		// wrote, and never a tool the exclude list blocks.
		var allowed []string
		for _, tool := range reviewedTools {
			if slices.Contains(server.ToolFilter.Exclude, tool) {
				continue
			}
			if len(server.ToolFilter.Include) > 0 && !slices.Contains(server.ToolFilter.Include, tool) {
				continue
			}
			allowed = append(allowed, tool)
		}
		if enabled && len(allowed) == 0 {
			return fmt.Errorf("MCP server %q has no reviewed tools to allow", name)
		}
		var gated []string
		for _, tool := range requireApproval {
			if slices.Contains(allowed, tool) {
				gated = append(gated, tool)
			}
		}
		server.Enabled = enabled
		server.RequireApproval = gated
		if enabled {
			server.ToolFilter.Include = allowed
			server.ReviewRequired = false
		}
		cfg.MCP.Servers[name] = server
		return nil
	})
}

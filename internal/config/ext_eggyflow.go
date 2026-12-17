package config

import (
	"errors"
	"fmt"
	"regexp"
	"slices"
	"sort"
	"strings"
)

// EggyFlowConfig switches the EggyFlow recording/transcription extension on and
// names the OpenRouter speech-to-text model it uses. It is startup
// configuration: a change applies on restart, and disabled the extension has
// no worker, routes, store reads or panel feature.
type EggyFlowConfig struct {
	Enabled bool `yaml:"enabled"`
	// Provider names the configured OpenRouter provider entry to use. Empty is
	// allowed when the deployment configures exactly one OpenRouter provider.
	Provider string `yaml:"provider,omitempty"`
	// Model is the OpenRouter speech-to-text model id, for example
	// "openai/gpt-4o-transcribe-diarize".
	Model string `yaml:"model,omitempty"`
	// Language is an optional ISO-639-1/2 code; empty lets the model detect it.
	Language string `yaml:"language,omitempty"`
}

var eggyFlowLanguagePattern = regexp.MustCompile(`^[A-Za-z]{2,3}$`)

// EggyFlowProvider resolves the provider entry EggyFlow uses. Validation and
// bootstrap call this one function so they cannot disagree about which
// OpenRouter provider is selected.
func (c Config) EggyFlowProvider() (string, ProviderConfig, error) {
	if name := strings.TrimSpace(c.EggyFlow.Provider); name != "" {
		provider, ok := c.Providers[name]
		if !ok {
			return "", ProviderConfig{}, fmt.Errorf("eggyflow.provider %q is not configured", name)
		}
		if !provider.IsOpenRouter() {
			return "", ProviderConfig{}, fmt.Errorf("eggyflow.provider %q must be an OpenRouter provider", name)
		}
		return name, provider, nil
	}
	var names []string
	for name, provider := range c.Providers {
		if provider.IsOpenRouter() {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	switch len(names) {
	case 0:
		return "", ProviderConfig{}, errors.New("eggyflow needs a configured OpenRouter provider")
	case 1:
		return names[0], c.Providers[names[0]], nil
	default:
		return "", ProviderConfig{}, fmt.Errorf("more than one OpenRouter provider is configured (%s); set eggyflow.provider", strings.Join(names, ", "))
	}
}

func (c Config) validateEggyFlow() error {
	if !c.EggyFlow.Enabled {
		// Fields may stay while the extension is off; validate them only for
		// shape so a disabled section cannot hide a typo that fails on enable.
		if c.EggyFlow.Provider != "" || c.EggyFlow.Model != "" || c.EggyFlow.Language != "" {
			if _, _, err := c.EggyFlowProvider(); err != nil {
				return err
			}
			if lang := strings.TrimSpace(c.EggyFlow.Language); lang != "" && !eggyFlowLanguagePattern.MatchString(lang) {
				return fmt.Errorf("eggyflow.language %q must be a 2-3 letter language code", c.EggyFlow.Language)
			}
		}
		return nil
	}
	if _, _, err := c.EggyFlowProvider(); err != nil {
		return err
	}
	if strings.TrimSpace(c.EggyFlow.Model) == "" {
		return errors.New("eggyflow.model is required when EggyFlow is enabled")
	}
	if lang := strings.TrimSpace(c.EggyFlow.Language); lang != "" && !eggyFlowLanguagePattern.MatchString(lang) {
		return fmt.Errorf("eggyflow.language %q must be a 2-3 letter language code", c.EggyFlow.Language)
	}
	return nil
}

func normalizeEggyFlow(c *Config) {
	c.EggyFlow.Provider = strings.TrimSpace(c.EggyFlow.Provider)
	c.EggyFlow.Model = strings.TrimSpace(c.EggyFlow.Model)
	c.EggyFlow.Language = strings.ToLower(strings.TrimSpace(c.EggyFlow.Language))
}

// SetEggyFlow saves the EggyFlow section under the config lock with the same
// validation as every other write.
func SetEggyFlow(path string, enabled bool, provider, model, language string) error {
	return mutate(path, func(cfg *Config) error {
		cfg.EggyFlow = EggyFlowConfig{Enabled: enabled, Provider: provider, Model: model, Language: language}
		return cfg.applyDefaults()
	})
}

// SetDefaultModel changes the deployment's default text-model alias. Existing
// per-account choices are untouched; accounts without a valid choice fall back
// to this alias.
func SetDefaultModel(path, alias string) error {
	return mutate(path, func(cfg *Config) error {
		cfg.Agent.DefaultModel = strings.TrimSpace(alias)
		return nil
	})
}

// SetVoiceModel changes the OpenRouter speech-to-text model EggyFlow uses.
func SetVoiceModel(path, model string) error {
	return mutate(path, func(cfg *Config) error {
		cfg.EggyFlow.Model = strings.TrimSpace(model)
		return nil
	})
}

// OpenRouterProviders lists the configured OpenRouter provider names, sorted.
func (c Config) OpenRouterProviders() []string {
	var names []string
	for name, provider := range c.Providers {
		if provider.IsOpenRouter() {
			names = append(names, name)
		}
	}
	slices.Sort(names)
	return names
}

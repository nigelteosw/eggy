package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func eggyFlowConfigBody(flow string) string {
	body := strings.Replace(validConfig(), "providers:\n  deepseek:", `providers:
  openrouter:
    adapter: openai_compatible
    base_url: https://openrouter.ai/api/v1
    api_key_env: OPENROUTER_API_KEY
  deepseek:`, 1)
	return body + "\neggyflow:\n" + flow
}

func TestEggyFlowIsOffUntilEnabled(t *testing.T) {
	cfg, _, err := loadText(t, validConfig(), testSecrets())
	if err != nil {
		t.Fatal(err)
	}
	if cfg.EggyFlow.Enabled {
		t.Fatal("eggyflow must be off by default")
	}
}

func TestEggyFlowValidationRequiresOpenRouterProviderAndModel(t *testing.T) {
	env := testSecrets()
	env["OPENROUTER_API_KEY"] = "key"
	if _, _, err := loadText(t, eggyFlowConfigBody("  enabled: true\n"), env); err == nil || !strings.Contains(err.Error(), "eggyflow.model") {
		t.Fatalf("enabled without model err = %v, want eggyflow.model", err)
	}
	body := strings.Replace(validConfig(), "models:", `eggyflow:
  enabled: true
  model: openai/whisper-1
models:`, 1)
	if _, _, err := loadText(t, body, env); err == nil || !strings.Contains(err.Error(), "OpenRouter") {
		t.Fatalf("enabled without OpenRouter provider err = %v", err)
	}
	cfg, _, err := loadText(t, eggyFlowConfigBody("  enabled: true\n  model: openai/whisper-1\n"), env)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.EggyFlow.Model != "openai/whisper-1" || cfg.EggyFlow.Provider != "" {
		t.Fatalf("eggyflow=%+v", cfg.EggyFlow)
	}
	if name, _, err := cfg.EggyFlowProvider(); err != nil || name != "openrouter" {
		t.Fatalf("provider=%q err=%v", name, err)
	}
}

func TestEggyFlowRejectsBadLanguageAndNonOpenRouterProvider(t *testing.T) {
	env := testSecrets()
	env["OPENROUTER_API_KEY"] = "key"
	cfg := strings.Replace(eggyFlowConfigBody("  enabled: true\n  model: m\n  language: english\n"), "models:", `eggyflow:
  enabled: true
  model: m
  language: english
models:`, 1)
	// Above duplicates eggyflow; build a clean one instead.
	_ = cfg
	body := eggyFlowConfigBody("  enabled: true\n  model: m\n  language: english\n")
	if _, _, err := loadText(t, body, env); err == nil || !strings.Contains(err.Error(), "eggyflow.language") {
		t.Fatalf("bad language err = %v", err)
	}
	body = strings.Replace(body, "language: english", "provider: deepseek", 1)
	if _, _, err := loadText(t, body, env); err == nil || !strings.Contains(err.Error(), "OpenRouter") {
		t.Fatalf("non-OpenRouter provider err = %v", err)
	}
}

func TestEggyFlowSecretIsRequiredOnlyWhenEnabled(t *testing.T) {
	env := testSecrets()
	delete(env, "OPENROUTER_API_KEY")
	if _, _, err := loadText(t, eggyFlowConfigBody("  enabled: true\n  model: m\n"), env); err == nil || !strings.Contains(err.Error(), "OPENROUTER_API_KEY") {
		t.Fatalf("missing key err = %v", err)
	}
	if _, _, err := loadText(t, eggyFlowConfigBody("  enabled: false\n  model: m\n"), env); err != nil {
		t.Fatalf("disabled eggyflow must not require its key: %v", err)
	}
}

func TestSetEggyFlowAndModelSelectorsWriteWithoutBreakingValidation(t *testing.T) {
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
	if err := SetDefaultModel(path, "painter"); err != nil {
		t.Fatal(err)
	}
	if err := SetVoiceModel(path, "openai/whisper-1"); err != nil {
		t.Fatal(err)
	}
	if err := SetEggyFlow(path, true, "openrouter", "openai/gpt-4o-transcribe-diarize", "en"); err != nil {
		t.Fatal(err)
	}
	doc, err := LoadDocument(path)
	if err != nil {
		t.Fatal(err)
	}
	if doc.Agent.DefaultModel != "painter" || doc.EggyFlow.Model != "openai/gpt-4o-transcribe-diarize" || doc.EggyFlow.Provider != "openrouter" || doc.EggyFlow.Language != "en" {
		t.Fatalf("saved config = %+v", doc)
	}
	if err := SetDefaultModel(path, "missing"); err == nil {
		t.Fatal("unknown default text model accepted")
	}
	if err := SetEggyFlow(path, true, "openrouter", "", ""); err == nil {
		t.Fatal("enabled eggyflow without voice model accepted")
	}
}

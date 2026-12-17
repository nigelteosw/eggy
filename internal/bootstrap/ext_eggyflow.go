package bootstrap

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/nigelteosw/eggy/internal/config"
	"github.com/nigelteosw/eggy/internal/core/services"
	"github.com/nigelteosw/eggy/internal/extensions/eggyflow"
	"github.com/nigelteosw/eggy/internal/home"
	"github.com/nigelteosw/eggy/internal/panel"
	"github.com/nigelteosw/eggy/internal/ports"
	"github.com/nigelteosw/eggy/internal/speech/openrouter"
)

// newEggyFlow builds the EggyFlow extension, or nothing when disabled.
func newEggyFlow(cfg config.Config, secrets config.Secrets, store ports.EggyFlowStore, layout home.Layout, options AppOptions, runtime *services.AgentRuntime, catalog modelCatalog) (*eggyflow.Service, *openrouter.Adapter, error) {
	if !cfg.EggyFlow.Enabled {
		return nil, nil, nil
	}
	providerName, _, err := cfg.EggyFlowProvider()
	if err != nil {
		return nil, nil, err
	}
	baseURL := providerBaseURL(cfg, options, providerName)
	adapter := openrouter.New(baseURL, secrets.ProviderAPIKeys[providerName], options.HTTPClient)
	var splitter eggyflow.Splitter = eggyflow.NewFFmpegSplitter()
	if options.FakeAdapters {
		// Tests need no local ffmpeg but still exercise the real adapter over
		// an httptest server (provider base URL override) and the real files.
		splitter = singlePartSplitter{}
	}
	completer := &modelCompleter{runtime: runtime, catalog: catalog}
	service, err := eggyflow.New(eggyflow.Options{
		Store: store, Transcriber: adapter, Splitter: splitter, Completer: completer,
		Dir:      layout.EggyFlowDir,
		Provider: providerName, Model: cfg.EggyFlow.Model, Language: cfg.EggyFlow.Language,
		Now: options.Now, Logger: options.Logger,
	})
	if err != nil {
		return nil, nil, err
	}
	return service, adapter, nil
}

// modelCompleter calls the calling account's selected text model with no
// tools, for prep and summary notes.
type modelCompleter struct {
	runtime *services.AgentRuntime
	catalog modelCatalog
}

func (c *modelCompleter) Complete(ctx context.Context, system, prompt string) (string, string, float64, error) {
	alias, err := c.runtime.SelectedModel(ctx)
	if err != nil {
		return "", "", 0, err
	}
	target, ok := c.catalog.targets[alias]
	if !ok || target.Model == nil {
		return "", alias, 0, fmt.Errorf("selected model alias %q is unavailable", alias)
	}
	resp, err := target.Model.Generate(ctx, ports.ModelRequest{
		Model: target.ModelID,
		Messages: []ports.Message{
			{Role: ports.RoleSystem, Content: system},
			{Role: ports.RoleUser, Content: prompt},
		},
		ProviderRouting: target.ProviderRouting,
	})
	if err != nil {
		return "", alias, 0, err
	}
	return resp.Message.Content, alias, resp.Usage.CostUSD, nil
}

var _ eggyflow.Completer = (*modelCompleter)(nil)

// singlePartSplitter is only used under FakeAdapters: it copies the saved
// recording into the deterministic WAV part path without decoding it, so
// service and panel tests run without ffmpeg installed.
type singlePartSplitter struct{}

func (singlePartSplitter) Available() bool { return true }

func (singlePartSplitter) Split(_ context.Context, inputPath, outDir string, _ int) ([]eggyflow.AudioPart, error) {
	if err := os.MkdirAll(outDir, 0o700); err != nil {
		return nil, err
	}
	in, err := os.Open(inputPath)
	if err != nil {
		return nil, err
	}
	defer in.Close()
	out, err := os.OpenFile(filepath.Join(outDir, "part-0000.wav"), os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return nil, err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return nil, err
	}
	if err := out.Close(); err != nil {
		return nil, err
	}
	return []eggyflow.AudioPart{{Index: 0, StartMS: 0, EndMS: 120000}}, nil
}

// voiceModelCatalog adapts OpenRouter's transcription model discovery to the
// panel's Models card, one adapter per configured OpenRouter provider.
type voiceModelCatalog struct {
	adapters map[string]*openrouter.Adapter
	order    []string
}

func newVoiceModelCatalog(cfg config.Config, secrets config.Secrets, options AppOptions) *voiceModelCatalog {
	catalog := &voiceModelCatalog{adapters: map[string]*openrouter.Adapter{}}
	for _, name := range cfg.OpenRouterProviders() {
		catalog.adapters[name] = openrouter.New(providerBaseURL(cfg, options, name), secrets.ProviderAPIKeys[name], options.HTTPClient)
		catalog.order = append(catalog.order, name)
	}
	if len(catalog.order) == 0 {
		return nil
	}
	return catalog
}

func (v *voiceModelCatalog) VoiceModels(ctx context.Context, provider string) ([]panel.VoiceModelInfo, error) {
	name := provider
	if name == "" {
		if len(v.order) == 1 {
			name = v.order[0]
		} else {
			return nil, errors.New("more than one OpenRouter provider is configured; name one")
		}
	}
	adapter, ok := v.adapters[name]
	if !ok {
		return nil, fmt.Errorf("%q is not a configured OpenRouter provider", name)
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	models, err := adapter.ListTranscriptionModels(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]panel.VoiceModelInfo, 0, len(models))
	for _, m := range models {
		out = append(out, panel.VoiceModelInfo{ID: m.ID, Name: m.Name, Diarize: m.Diarize, Timestamps: m.Timestamps, Keyterms: m.Keyterms})
	}
	return out, nil
}

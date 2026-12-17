import { useState } from "react";
import { useConfigSection } from "../../settings/useConfigSection";
import { CardHeader } from "../../components/ui/card-header";
import { ErrorBanner } from "../../components/ui/error-banner";
import { buttonVariants } from "../../components/ui/button";
import { SaveBar } from "../../components/ui/save-bar";
import { Switch } from "../../components/ui/switch";
import { Input } from "../../components/ui/input";
import { Select } from "../../components/ui/select";

export const EGGYFLOW_COPY =
  "Record a lecture or meeting in the browser, keep the audio, and transcribe it with an OpenRouter speech-to-text model. Speaker labels, prep briefs and summary notes are included. Audio is saved per account and stays until deleted.";

export function EggyFlowSettingsView({
  enabled,
  provider,
  model,
  language,
  providers,
  running,
  saving,
  error,
  onEnabledChange,
  onProviderChange,
  onModelChange,
  onLanguageChange,
  onSave,
}: {
  enabled: boolean;
  provider: string;
  model: string;
  language: string;
  providers: string[];
  running: boolean;
  saving: boolean;
  error: string | null;
  onEnabledChange: (enabled: boolean) => void;
  onProviderChange: (provider: string) => void;
  onModelChange: (model: string) => void;
  onLanguageChange: (language: string) => void;
  onSave: () => void;
}) {
  return (
    <section className="flex flex-col gap-3">
      <CardHeader
        title={
          <span className="flex flex-wrap items-center gap-2">
            <span>EggyFlow</span>
            <span role="status" aria-label="EggyFlow extension status" className="rounded-full bg-neutral-100 px-2 py-0.5 text-caption font-medium text-neutral-700">
              {running ? "Running" : "Not running"}
            </span>
          </span>
        }
        description={EGGYFLOW_COPY}
      />
      <form
        onSubmit={(event) => { event.preventDefault(); onSave(); }}
        className="flex flex-col gap-3 rounded-control bg-neutral-100 p-4"
      >
        <Switch checked={enabled} onCheckedChange={onEnabledChange} label="Enable EggyFlow" description={<>Needs an OpenRouter provider and a speech-to-text model. Transcription also needs ffmpeg on the server; recording and saving audio still work without it.</>} />
        <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
          <label className="flex flex-col gap-1.5 text-caption text-neutral-700">
            OpenRouter provider {providers.length > 1 ? "(required when more than one exists)" : "(optional if one exists)"}
            <Select value={provider} onChange={(event) => onProviderChange(event.target.value)}>
              <option value="">Auto — the only OpenRouter provider</option>
              {providers.map((name) => <option key={name} value={name}>{name}</option>)}
            </Select>
          </label>
          <label className="flex flex-col gap-1.5 text-caption text-neutral-700">
            Speech-to-text model
            <Input value={model} onChange={(event) => onModelChange(event.target.value)} placeholder="openai/gpt-4o-transcribe-diarize" className="font-mono" />
          </label>
          <label className="flex flex-col gap-1.5 text-caption text-neutral-700">
            Language (optional)
            <Input value={language} onChange={(event) => onLanguageChange(event.target.value)} placeholder="Auto-detect" maxLength={3} />
          </label>
        </div>
        <p className="text-caption text-neutral-700">Pick the voice model from Settings → Models as well; both places write the same value.</p>
        <div>
          <button type="submit" disabled={saving} className={buttonVariants()}>{saving ? "Saving..." : "Save"}</button>
        </div>
        <SaveBar label="Save EggyFlow" />
      </form>
      {error && <ErrorBanner>{error}</ErrorBanner>}
    </section>
  );
}

export function EggyFlowCard({ running }: { running: boolean }) {
  const { result, error, saving, save } = useConfigSection("eggyflow");
  const fields = Object.fromEntries((result?.fields ?? []).map((field) => [field.label, field.value]));
  const [enabled, setEnabled] = useState<boolean | null>(null);
  const [provider, setProvider] = useState<string | null>(null);
  const [model, setModel] = useState<string | null>(null);
  const [language, setLanguage] = useState<string | null>(null);
  const providers = (fields.openrouter_providers ?? "").split(",").filter(Boolean);
  const savedEnabled = fields.enabled === "true";

  return (
    <EggyFlowSettingsView
      enabled={enabled ?? savedEnabled}
      provider={provider ?? fields.provider ?? ""}
      model={model ?? fields.model ?? ""}
      language={language ?? fields.language ?? ""}
      providers={providers}
      running={running}
      saving={saving}
      error={error}
      onEnabledChange={setEnabled}
      onProviderChange={setProvider}
      onModelChange={setModel}
      onLanguageChange={setLanguage}
      onSave={async () => {
        const saved = await save({
          enabled: String(enabled ?? savedEnabled),
          provider: provider ?? fields.provider ?? "",
          model: model ?? fields.model ?? "",
          language: language ?? fields.language ?? "",
        });
        if (saved) {
          setEnabled(null);
          setProvider(null);
          setModel(null);
          setLanguage(null);
        }
      }}
    />
  );
}

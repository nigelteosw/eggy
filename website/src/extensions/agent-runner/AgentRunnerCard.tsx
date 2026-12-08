import { SaveBar } from "../../components/ui/save-bar";
import { useState } from "react";
import { useConfigSection } from "../../settings/useConfigSection";
import { CardHeader } from "../../components/ui/card-header";
import { ErrorBanner } from "../../components/ui/error-banner";
import { FIELD_LABEL, FIELD } from "../../components/ui/form";
import { buttonVariants } from "../../components/ui/button";
import { Input } from "../../components/ui/input";
import { Group, GroupRow } from "../../components/ui/group";
import { Switch } from "../../components/ui/switch";
import { cn } from "../../lib/utils";
import { AGENT_SKILLS, EXTENSION_COPY, skillsFromField, skillsToField } from "./agent-runner";

// The presentational half, so the copy can be tested without a server. running
// is what this process started with; a saved change waiting on a restart is the
// restart bar's to say.
export function AgentRunnerSettingsView({
  enabled,
  model,
  skills,
  running,
  saving,
  error,
  onEnabledChange,
  onModelChange,
  onSkillChange,
  onSave,
}: {
  enabled: boolean;
  model: string;
  skills: Record<string, boolean>;
  running: boolean;
  saving: boolean;
  error: string | null;
  onEnabledChange: (enabled: boolean) => void;
  onModelChange: (model: string) => void;
  onSkillChange: (skill: string, on: boolean) => void;
  onSave: () => void;
}) {
  return (
    <section className="flex flex-col gap-3">
      <CardHeader
        title={
          <span className="flex flex-wrap items-center gap-2">
            <span>Agent Runner</span>
            <span role="status" aria-label="Agent Runner status" className="rounded-full bg-neutral-100 px-2 py-0.5 text-caption font-medium text-neutral-700">
              {running ? "Running" : "Not running"}
            </span>
          </span>
        }
        description={`Eggy can change repositories you allow and open a pull request for review. ${EXTENSION_COPY}`}
      />
      <form
        onSubmit={(event) => {
          event.preventDefault();
          onSave();
        }}
        className="flex flex-col gap-3 rounded-control bg-neutral-100 p-4"
      >
        <Switch checked={enabled} onCheckedChange={onEnabledChange} label="Enable Agent Runner" />
        {/* What follows only matters once the runner is on, so it waits for the switch. */}
        <fieldset disabled={!enabled} className="flex flex-col gap-3 disabled:opacity-50">
        <label className="flex max-w-md flex-col gap-1.5 text-caption text-neutral-700">
          Coding model
          <Input
            className={FIELD}
            value={model}
            onChange={(event) => onModelChange(event.target.value)}
            aria-label="Coding model"
            placeholder="A model from Settings → Models"
          />
        </label>
        <p className={FIELD_LABEL}>Coding runs always use this model, whatever you chose for chat.</p>
        <fieldset className="mt-2">
          <legend className={cn(FIELD_LABEL, "pb-1.5")}>Skills for coding runs</legend>
          <Group className="bg-background">
            {AGENT_SKILLS.map((skill) => (
              <GroupRow key={skill} className="min-h-11 py-0">
                <Switch trailing checked={skills[skill] ?? true} onCheckedChange={(on) => onSkillChange(skill, on)} label={skill} />
              </GroupRow>
            ))}
          </Group>
        </fieldset>
        </fieldset>
        <div>
          <button type="submit" disabled={saving} className={buttonVariants()}>
            {saving ? "Saving..." : "Save"}
          </button>
        </div>
        <SaveBar label="Save Agent Runner" />
      </form>
      {error && <ErrorBanner>{error}</ErrorBanner>}
    </section>
  );
}

export function AgentRunnerCard({ onSessionExpired, running }: { onSessionExpired: () => void; running: boolean }) {
  const { result, error, saving, save } = useConfigSection("agent_runner", onSessionExpired);
  const [draftEnabled, setDraftEnabled] = useState<boolean | null>(null);
  const [draftModel, setDraftModel] = useState<string | null>(null);
  const [draftSkills, setDraftSkills] = useState<Record<string, boolean> | null>(null);

  const fields = Object.fromEntries((result?.fields ?? []).map((field) => [field.label, field.value]));
  const savedEnabled = fields.enabled === "true";
  const savedSkills = skillsFromField(fields.skills ?? "");
  const skills = draftSkills ?? savedSkills;

  async function handleSave() {
    const saved = await save({
      enabled: String(draftEnabled ?? savedEnabled),
      model: draftModel ?? fields.model ?? "",
      skills: skillsToField(skills),
    });
    if (saved) {
      setDraftEnabled(null);
      setDraftModel(null);
      setDraftSkills(null);
    }
  }

  return (
    <AgentRunnerSettingsView
      enabled={draftEnabled ?? savedEnabled}
      model={draftModel ?? fields.model ?? ""}
      skills={skills}
      running={running}
      saving={saving}
      error={error}
      onEnabledChange={setDraftEnabled}
      onModelChange={setDraftModel}
      onSkillChange={(skill, on) => setDraftSkills({ ...skills, [skill]: on })}
      onSave={handleSave}
    />
  );
}

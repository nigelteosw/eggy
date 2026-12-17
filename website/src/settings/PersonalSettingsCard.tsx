import { Select } from "../components/ui/select";
import { useCallback, useEffect, useState } from "react";
import { getAgent, setAgentEffort, setAgentMemoryNotes, setAgentModel, setAgentThinking, setApprovalMode, type AgentSelection } from "../lib/api";
import { CardHeader } from "../components/ui/card-header";
import { ErrorBanner } from "../components/ui/error-banner";
import { Label } from "../components/ui/label";
import { Switch } from "../components/ui/switch";
import { GROUP_ROW, Group, GroupRow } from "../components/ui/group";
import { FIELD_LABEL } from "../components/ui/form";
import { cn, errorMessage } from "../lib/utils";
import { GitHubTokenField } from "./GitHubTokenField";

// PersonalSettingsCard is the signed-in person's own runtime settings: the
// model and effort behind /model, thinking visibility, and the approval
// mode behind /mode. Every control here reads and writes the same
// per-account state the chat commands do, so a choice made in Telegram is
// what the panel shows and vice versa -- and none of it is anyone else's.
// Shared deployment settings (providers, connections, tracing) live under
// their own heading and are deliberately not mixed in here.


// chip is how the composer names the mode in force: the mode's name alone
// ("Read") said nothing about what it does to someone who had not opened the
// menu, so the chip says the behaviour instead.
export const APPROVAL_MODES: { value: string; label: string; chip: string; hint: string }[] = [
  { value: "strict", label: "Ask before everything", chip: "Asks before everything", hint: "Safest. I ask before every tool I use, even to look something up." },
  { value: "normal", label: "Ask before changing things", chip: "Asks before changing things", hint: "I look things up on my own, and check with you before I send or change anything." },
  { value: "auto", label: "Just do it", chip: "Never asks", hint: "I never ask. Only for people comfortable undoing a mistake." },
];

// PinnedModel is the model row when an admin has chosen it for this person: the
// alias, read-only, and no way back to the deployment default.
export function PinnedModel({ model }: { model: string }) {
  return (
    <div className="flex flex-col gap-1.5">
      <span className={FIELD_LABEL}>Model</span>
      <p className="text-small">{model}</p>
      <p className="text-caption text-neutral-700">Set by an admin.</p>
    </div>
  );
}

export function PersonalSettingsCard() {
  const [selection, setSelection] = useState<AgentSelection | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);

  const fail = useCallback(
    (err: unknown, fallback: string) => {
      setError(errorMessage(err, fallback));
    },
    [],
  );

  useEffect(() => {
    getAgent()
      .then(setSelection)
      .catch((err) => fail(err, "Could not load your settings"));
  }, [fail]);

  async function apply(action: () => Promise<AgentSelection>) {
    setBusy(true);
    setError(null);
    try {
      setSelection(await action());
    } catch (err) {
      fail(err, "Could not save");
    } finally {
      setBusy(false);
    }
  }

  async function chooseMode(mode: string) {
    setBusy(true);
    setError(null);
    try {
      await setApprovalMode(mode);
      setSelection(await getAgent());
    } catch (err) {
      fail(err, "Could not change when Eggy asks");
    } finally {
      setBusy(false);
    }
  }

  return (
    <div className="flex flex-col gap-5">
      <CardHeader
        title="Model and when Eggy asks"
        description="These are yours alone; nobody else's choices change them. They're the same settings /model and /mode change in Telegram."
      />
      {error && <ErrorBanner>{error}</ErrorBanner>}
      {selection && (
        <div className="flex flex-col gap-6">
          {selection.model_pinned ? (
            <PinnedModel model={selection.model} />
          ) : (
            <div className="flex flex-col gap-1.5">
              {/* The way back to the default sits on the label's line, beside
                  what it resets, rather than under the field where a finger's
                  44 px row left it floating. */}
              <div className="flex items-center justify-between gap-3">
                <Label htmlFor="personal-model" className={FIELD_LABEL}>Model</Label>
                <button type="button" disabled={busy} onClick={() => apply(() => setAgentModel("default"))} className="text-caption text-neutral-700 underline-offset-4 hover:underline">
                  Use the deployment default
                </button>
              </div>
              <Select
                id="personal-model"
                aria-label="Model"
                value={selection.model}
                disabled={busy}
                onChange={(event) => apply(() => setAgentModel(event.target.value))}
              >
                {selection.models.map((alias) => (
                  <option key={alias} value={alias}>{alias}</option>
                ))}
              </Select>
            </div>
          )}
          {selection.efforts.length > 0 && (
            <div className="flex flex-col gap-1.5">
              <Label htmlFor="personal-effort" className={FIELD_LABEL}>Reasoning effort</Label>
              <Select
                id="personal-effort"
                aria-label="Reasoning effort"
                value={selection.effort}
                disabled={busy}
                onChange={(event) => apply(() => setAgentEffort(event.target.value))}
              >
                {selection.efforts.map((effort) => (
                  <option key={effort} value={effort}>{effort}</option>
                ))}
              </Select>
            </div>
          )}
          <Group>
            <GroupRow>
              <Switch
                trailing
                label="Show thinking"
                description="Deliver the model's reasoning as a separate message before its reply."
                checked={selection.show_thinking !== false}
                disabled={busy}
                onCheckedChange={(checked) => apply(() => setAgentThinking(checked))}
              />
            </GroupRow>
            <GroupRow>
              <Switch
                trailing
                label="Say what Eggy noted"
                description={<>When Eggy saves something about you to memory, end that reply with a short &ldquo;📝 Noted&rdquo; line saying what.</>}
                checked={selection.show_memory_notes !== false}
                disabled={busy}
                onCheckedChange={(checked) => apply(() => setAgentMemoryNotes(checked))}
              />
            </GroupRow>
          </Group>
          <fieldset>
            <legend className={cn(FIELD_LABEL, "pb-1.5")}>When Eggy asks</legend>
            <Group>
              {APPROVAL_MODES.map((mode) => (
                <label key={mode.value} className={cn(GROUP_ROW, "cursor-pointer items-start py-3 text-small")}>
                  <input
                    type="radio"
                    name="personal-approval-mode"
                    value={mode.value}
                    checked={selection.approval_mode === mode.value}
                    disabled={busy}
                    onChange={() => chooseMode(mode.value)}
                    className="mt-0.5 shrink-0"
                  />
                  <span className="flex flex-col gap-0.5">
                    <span className="font-medium">{mode.label}</span>
                    <span className="text-caption text-neutral-700">{selection.approval_summaries?.[mode.value] ?? mode.hint}</span>
                  </span>
                </label>
              ))}
            </Group>
          </fieldset>
        </div>
      )}
      <GitHubTokenField />
    </div>
  );
}

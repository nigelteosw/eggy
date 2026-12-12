import { useEffect, useState } from "react";
import { getSoul, saveSoul } from "../lib/api";
import { CardHeader } from "../components/ui/card-header";
import { ErrorBanner } from "../components/ui/error-banner";
import { buttonVariants } from "../components/ui/button";
import { SaveBar } from "../components/ui/save-bar";
import { useConfirm } from "../components/ui/confirm";
import { errorMessage } from "../lib/utils";
import { CodeEditor } from "../components/ui/code-editor";

// SOUL.md, Eggy's identity, as a setting rather than a file on a volume. It
// is shared: every turn for every person starts from it. Eggy rewrites it too
// when someone asks it to change how it behaves, so the textarea is seeded on
// load and written back only on Save.
export function SoulCard() {
  const [soul, setSoul] = useState("");
  const [loading, setLoading] = useState(true);
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [status, setStatus] = useState<string | null>(null);
  // The text last read from or written to the server, so the bar knows whether
  // there is anything to save.
  const [savedSoul, setSavedSoul] = useState("");
  const [confirm, confirmDialog] = useConfirm();

  useEffect(() => {
    getSoul()
      .then((result) => {
        const loaded = result.fields?.find((field) => field.label === "soul")?.value ?? "";
        setSoul(loaded);
        setSavedSoul(loaded);
      })
      .catch((err) => {
        setError(errorMessage(err, "Could not read the soul"));
      })
      .finally(() => setLoading(false));
  }, []);

  async function save(content: string) {
    setSaving(true);
    setError(null);
    setStatus(null);
    try {
      const result = await saveSoul(content);
      if (content.trim() === "") {
        // A reset shows the built-in soul the server now serves, not what was typed.
        const reloaded = await getSoul();
        const builtIn = reloaded.fields?.find((field) => field.label === "soul")?.value ?? "";
        setSoul(builtIn);
        setSavedSoul(builtIn);
      } else {
        setSavedSoul(content);
      }
      setStatus(result.detail ?? "Saved. The next message uses it — no restart needed.");
    } catch (err) {
      setError(errorMessage(err, "Could not save the soul"));
    } finally {
      setSaving(false);
    }
  }

  return (
    <div className="mb-2">
      <CardHeader
        title="Soul"
        className="mb-3"
        description={
          <>
            Who Eggy is and how it sounds — tone, directness, personality. It applies to everyone who uses this Eggy.
            You can also just tell Eggy how you would like it to behave, and it rewrites this itself.
          </>
        }
      />
      <div className="flex items-baseline justify-between gap-3 px-0.5 pb-2">
        <span className="text-small font-medium">SOUL.md</span>
        <span className="text-caption text-neutral-700">Up to 4 KB</span>
      </div>
      <CodeEditor
        language="markdown"
        label="SOUL.md"
        value={soul}
        onChange={(next) => {
          setSoul(next);
          setStatus(null);
        }}
        disabled={loading}
      />
      <div className="mt-3 flex flex-wrap gap-2">
        <button type="button" onClick={() => save(soul)} disabled={loading || saving} className={buttonVariants()}>
          {saving ? "Saving..." : "Save soul"}
        </button>
        <button
          type="button"
          onClick={async () => {
            if (await confirm({ title: "Reset SOUL.md?", body: "This replaces everyone's shared soul with Eggy's built-in default.", confirmLabel: "Reset soul", destructive: true })) {
              void save("");
            }
          }}
          disabled={loading || saving}
          className="text-caption text-neutral-700 underline-offset-4 hover:underline"
        >
          Reset to built-in soul
        </button>
      </div>
      {confirmDialog}
      <SaveBar dirty={!loading && soul !== savedSoul} saving={saving} label="Save soul" onSave={() => save(soul)} />
      {status && (
        <p className="mt-3 text-caption text-neutral-700" role="status">
          {status}
        </p>
      )}
      {error && <ErrorBanner className="mt-3">{error}</ErrorBanner>}
    </div>
  );
}

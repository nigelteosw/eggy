import { useEffect, useState } from "react";
import { getMemoryDocuments, saveMemoryDocument } from "../lib/api";
import { CardHeader } from "../components/ui/card-header";
import { ErrorBanner } from "../components/ui/error-banner";
import { buttonVariants } from "../components/ui/button";
import { CodeEditor } from "../components/ui/code-editor";
import { SaveBar } from "../components/ui/save-bar";
import { errorMessage } from "../lib/utils";

type DocKey = "user" | "memory";

function MemoryDocEditor({
  docKey,
  filename,
  title,
  description,
  placeholder,
  initialValue,
  loading,
}: {
  docKey: DocKey;
  filename: string;
  title: string;
  description: string;
  placeholder: string;
  initialValue: string;
  loading: boolean;
}) {
  const [value, setValue] = useState(initialValue);
  const [savedValue, setSavedValue] = useState(initialValue);
  const [saving, setSaving] = useState(false);
  const [saved, setSaved] = useState(false);
  const [error, setError] = useState<string | null>(null);

  useEffect(() => {
    setValue(initialValue);
    setSavedValue(initialValue);
  }, [initialValue]);

  const dirty = value !== savedValue;

  async function handleSave() {
    setSaving(true);
    setError(null);
    setSaved(false);
    try {
      await saveMemoryDocument(docKey, value);
      setSavedValue(value);
      setSaved(true);
    } catch (err) {
      setError(errorMessage(err, `Could not save ${filename}`));
    } finally {
      setSaving(false);
    }
  }

  return (
    <div>
      <CardHeader title={title} description={description} className="mb-3" />
      <div className="flex items-baseline justify-between gap-3 px-0.5 pb-2">
        <span className="text-small font-medium">{filename}</span>
        <span className="text-caption text-neutral-700">Applies on the next turn — no restart needed</span>
      </div>
      <CodeEditor
        language="markdown"
        label={filename}
        value={value}
        placeholder={placeholder}
        onChange={(next) => {
          setValue(next);
          setSaved(false);
        }}
        disabled={loading}
      />
      <div className="mt-3 flex flex-wrap gap-2">
        <button
          type="button"
          onClick={handleSave}
          disabled={loading || saving || !dirty}
          className={buttonVariants()}
        >
          {saving ? "Saving..." : `Save ${filename}`}
        </button>
      </div>
      {saved && (
        <p className="mt-3 text-caption text-neutral-700" role="status">
          Saved. The next turn reads it — no restart needed.
        </p>
      )}
      {error && <ErrorBanner className="mt-3">{error}</ErrorBanner>}
      <SaveBar dirty={dirty} saving={saving} label={`Save ${filename}`} onSave={handleSave} />
    </div>
  );
}

export function MemoryCard() {
  const [userDoc, setUserDoc] = useState("");
  const [memoryDoc, setMemoryDoc] = useState("");
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState<string | null>(null);

  useEffect(() => {
    getMemoryDocuments()
      .then((docs) => {
        setUserDoc(docs.user ?? "");
        setMemoryDoc(docs.memory ?? "");
      })
      .catch((err) => setError(errorMessage(err, "Could not load your memory documents")))
      .finally(() => setLoading(false));
  }, []);

  return (
    <div className="flex flex-col gap-10">
      {error && <ErrorBanner>{error}</ErrorBanner>}
      <MemoryDocEditor
        docKey="user"
        filename="USER.md"
        title="About you"
        description="Facts and preferences Eggy keeps about you across every conversation. Only you can see or change this."
        placeholder={"# User\n\n- Prefers concise answers\n- Timezone: Asia/Singapore"}
        initialValue={userDoc}
        loading={loading}
      />
      <MemoryDocEditor
        docKey="memory"
        filename="MEMORY.md"
        title="Ongoing memory"
        description="Working notes and durable context Eggy has noted during your conversations. Edit or prune anything outdated."
        placeholder={"# Memory\n\n- Ongoing projects and decisions"}
        initialValue={memoryDoc}
        loading={loading}
      />
    </div>
  );
}

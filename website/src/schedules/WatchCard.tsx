import { useEffect, useState } from "react";
import { getWatchList, saveWatchList } from "../lib/api";
import { CardHeader } from "../components/ui/card-header";
import { ErrorBanner } from "../components/ui/error-banner";
import { buttonVariants } from "../components/ui/button";
import { SaveBar } from "../components/ui/save-bar";
import { CodeEditor } from "../components/ui/code-editor";
import { FIELD_COMPACT } from "../components/ui/form";
import { TrashIcon } from "../components/ui/icons";
import { rewriteWatch, watchItems, type WatchItem } from "../chat/watch-edit";
import { errorMessage } from "../lib/utils";

const watchText = (result: { fields?: { label: string; value: string }[] }) =>
  result.fields?.find((field) => field.label === "watch")?.value ?? "";

const TRASH_BUTTON =
  "flex h-8 w-8 shrink-0 items-center justify-center rounded-control text-neutral-700 transition-colors hover:bg-tomato-soft hover:text-tomato disabled:pointer-events-none disabled:opacity-50";

// Unified WATCH.md editor: uses the same structured bullet list and conflict
// check as Home, with a raw Markdown fallback for power edits.
export function WatchCard() {
  const [watchDoc, setWatchDoc] = useState("");
  const [items, setItems] = useState<WatchItem[]>([]);
  const [rawMode, setRawMode] = useState(false);
  const [rawDraft, setRawDraft] = useState("");
  const [loading, setLoading] = useState(true);
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [detail, setDetail] = useState<string | null>(null);
  const [saved, setSaved] = useState(false);

  useEffect(() => {
    getWatchList()
      .then((result) => {
        const doc = watchText(result);
        setWatchDoc(doc);
        setItems(watchItems(doc));
        setRawDraft(doc);
      })
      .catch((err) => {
        setError(errorMessage(err, "Could not read the watch list"));
      })
      .finally(() => setLoading(false));
  }, []);

  const nextDoc = rawMode ? rawDraft : rewriteWatch(watchDoc, items);
  const dirty = !loading && nextDoc !== watchDoc;

  async function handleSave() {
    setSaving(true);
    setError(null);
    setDetail(null);
    setSaved(false);
    try {
      const current = watchText(await getWatchList());
      if (current !== watchDoc) {
        setWatchDoc(current);
        setItems(watchItems(current));
        setRawDraft(current);
        setError("Eggy updated the watch list while you were editing. It has been reloaded; make your change again.");
        return;
      }
      const result = await saveWatchList(nextDoc);
      setWatchDoc(nextDoc);
      setItems(watchItems(nextDoc));
      setRawDraft(nextDoc);
      setDetail(result.detail ?? null);
      setSaved(true);
    } catch (err) {
      setError(errorMessage(err, "Could not save the watch list"));
    } finally {
      setSaving(false);
    }
  }

  function toggleRawMode() {
    if (rawMode) {
      setItems(watchItems(rawDraft));
      setRawMode(false);
    } else {
      setRawDraft(rewriteWatch(watchDoc, items));
      setRawMode(true);
    }
  }

  return (
    <div className="mb-2">
      <CardHeader
        title="Watch list"
        className="mb-3"
        description={
          <>
            What Eggy looks at on each check-in. One thing to look at per line — an item that wants a time of
            its own is a schedule, not a watch entry. Eggy edits this too, noting what it has already told you so a
            later check-in does not repeat itself. An empty list means every beat is skipped.
          </>
        }
      />

      <div className="flex items-baseline justify-between gap-3 px-0.5 pb-2">
        <span className="text-small font-medium">WATCH.md</span>
        <button
          type="button"
          onClick={toggleRawMode}
          disabled={loading || saving}
          className="text-caption font-medium text-neutral-700 underline-offset-2 hover:underline disabled:opacity-50"
        >
          {rawMode ? "Edit as list" : "Edit raw markdown"}
        </button>
      </div>

      {rawMode ? (
        <CodeEditor
          language="markdown"
          label="WATCH.md"
          value={rawDraft}
          placeholder={"# Watch\n\n- Unread mail from real people older than a day\n- Calendar events in the next 12 hours I have not accepted"}
          onChange={(next) => {
            setRawDraft(next);
            setSaved(false);
            setDetail(null);
          }}
          disabled={loading}
        />
      ) : (
        <ul className="flex flex-col">
          {items.map((item, index) => (
            <li key={item.line ?? `new-${index}`} className="flex items-center gap-2 py-1.5 shadow-[inset_0_1px_0_var(--hairline)]">
              <input
                aria-label={`Watch item ${index + 1}`}
                value={item.text}
                placeholder="Something for Eggy to keep an eye on"
                onChange={(event) => {
                  const text = event.target.value;
                  setItems((prev) => prev.map((entry, at) => (at === index ? { ...entry, text } : entry)));
                  setSaved(false);
                  setDetail(null);
                }}
                disabled={loading || saving}
                className={FIELD_COMPACT}
              />
              <button
                type="button"
                aria-label="Delete this item"
                title="Delete"
                disabled={loading || saving}
                onClick={() => {
                  setItems((prev) => prev.filter((_, at) => at !== index));
                  setSaved(false);
                  setDetail(null);
                }}
                className={TRASH_BUTTON}
              >
                <TrashIcon />
              </button>
            </li>
          ))}
          <li className="pt-2">
            <button
              type="button"
              disabled={loading || saving}
              onClick={() => {
                setItems((prev) => [...prev, { line: null, text: "" }]);
                setSaved(false);
                setDetail(null);
              }}
              className="inline-flex min-w-11 items-center justify-center text-caption font-medium text-neutral-700 underline-offset-2 hover:underline disabled:opacity-50"
            >
              Add an item
            </button>
          </li>
        </ul>
      )}

      <div className="mt-3 flex flex-wrap gap-2">
        <button
          type="button"
          onClick={handleSave}
          disabled={loading || saving || !dirty}
          className={buttonVariants()}
        >
          {saving ? "Saving..." : "Save watch list"}
        </button>
      </div>
      {saved && !detail && (
        <p className="mt-3 text-caption text-neutral-700" role="status">
          Saved. The next check-in reads it — no restart needed.
        </p>
      )}
      {detail && (
        <p className="mt-3 text-caption text-neutral-700" role="status">
          {detail}
        </p>
      )}
      {error && (
        <ErrorBanner className="mt-3">
          {error}
        </ErrorBanner>
      )}
      <SaveBar dirty={dirty} saving={saving} label="Save watch list" onSave={handleSave} />
    </div>
  );
}

import { useCallback, useEffect, useRef, useState } from "react";
import { PageShell } from "../../components/ui/page-shell";
import { PageHeader } from "../../components/ui/page-header";
import { Button, buttonVariants } from "../../components/ui/button";
import { Input } from "../../components/ui/input";
import { Select } from "../../components/ui/select";
import { ErrorBanner } from "../../components/ui/error-banner";
import { CardHeader } from "../../components/ui/card-header";
import { CloseIcon } from "../../components/ui/icons";
import {
  deleteEggyFlowRecording,
  finishEggyFlowRecording,
  generateEggyFlowPrep,
  generateEggyFlowSummary,
  getEggyFlowDetail,
  heartbeatEggyFlow,
  listEggyFlowRecordings,
  transcribeEggyFlowRecording,
  updateEggyFlowSpeakers,
  createEggyFlowRecording,
  type EggyFlowDetail,
  type EggyFlowRecording,
  type EggyFlowSpeaker,
} from "../../lib/api";
import {
  ContinuousRecorder,
  baseDurationLabel,
  baseMediaType,
  deleteCaptureParts,
  listCaptureParts,
  pickMimeType,
  recordingSupported,
  uploadStoredPart,
} from "./recorder";
import { cn, errorMessage } from "../../lib/utils";

const TEMPLATE_LABELS: Record<string, string> = { lecture: "Lecture notes", meeting: "Meeting minutes", study: "Study guide" };
const STATUS_LABELS: Record<string, string> = {
  draft: "Not recorded",
  recording: "Interrupted",
  interrupted: "Interrupted",
  finalizing: "Finalizing",
  queued: "Queued",
  transcribing: "Transcribing",
  summarizing: "Summarizing",
  ready: "Ready",
  failed: "Needs attention",
};

function stamp(ms: number): string {
  return baseDurationLabel(ms / 1000);
}

function when(iso: string): string {
  const date = new Date(iso);
  if (Number.isNaN(date.getTime())) return "";
  return date.toLocaleString(undefined, { month: "short", day: "numeric", hour: "2-digit", minute: "2-digit" });
}

type View = { kind: "list" } | { kind: "detail"; id: string };

export function EggyFlowPage({ onClose, onOpenSidebar }: { onClose: () => void; onOpenSidebar?: () => void }) {
  const [view, setView] = useState<View>({ kind: "list" });
  const [recordings, setRecordings] = useState<EggyFlowRecording[] | null>(null);
  const [error, setError] = useState<string | null>(null);

  const load = useCallback(async () => {
    try {
      const result = await listEggyFlowRecordings();
      setRecordings(result.recordings);
      setError(null);
    } catch (err) {
      setError(errorMessage(err, "Could not load recordings"));
    }
  }, []);

  useEffect(() => {
    void load();
  }, [load]);

  const refresh = useCallback(() => {
    void load();
  }, [load]);

  return (
    <PageShell as="div">
      <PageHeader
        title="EggyFlow"
        onOpenSidebar={onOpenSidebar}
        description="Record a lecture or meeting in this browser, keep the audio, and turn it into a speaker-labelled transcript with notes."
        action={
          view.kind === "list" ? (
            <div className="flex items-center gap-1">
              <button type="button" onClick={onClose} aria-label="Close" title="Close" className="flex h-11 w-11 items-center justify-center rounded-control text-neutral-700 hover:bg-neutral-100">
                <CloseIcon />
              </button>
            </div>
          ) : (
            <div className="flex items-center gap-1">
              <Button type="button" variant="ghost" size="sm" onClick={() => { setView({ kind: "list" }); refresh(); }}>
                All recordings
              </Button>
              <button type="button" onClick={onClose} aria-label="Close" title="Close" className="flex h-11 w-11 items-center justify-center rounded-control text-neutral-700 hover:bg-neutral-100">
                <CloseIcon />
              </button>
            </div>
          )
        }
      />
      {error && <ErrorBanner>{error}</ErrorBanner>}
      {view.kind === "list" ? (
        <RecordingsList
          recordings={recordings}
          onOpen={(id) => setView({ kind: "detail", id })}
          onCreated={(rec) => {
            refresh();
            setView({ kind: "detail", id: rec.id });
          }}
        />
      ) : (
        <RecordingDetail
          key={view.id}
          id={view.id}
          onBack={() => { setView({ kind: "list" }); refresh(); }}
          onDeleted={() => { setView({ kind: "list" }); refresh(); }}
        />
      )}
    </PageShell>
  );
}

function RecordingsList({
  recordings,
  onOpen,
  onCreated,
}: {
  recordings: EggyFlowRecording[] | null;
  onOpen: (id: string) => void;
  onCreated: (rec: EggyFlowRecording) => void;
}) {
  const [title, setTitle] = useState("");
  const [context, setContext] = useState("");
  const [template, setTemplate] = useState("lecture");
  const [language, setLanguage] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [showNew, setShowNew] = useState(false);

  async function create() {
    if (!title.trim()) {
      setError("Give the recording a title first.");
      return;
    }
    setBusy(true);
    setError(null);
    try {
      const rec = await createEggyFlowRecording({ title: title.trim(), context: context.trim(), template, language: language.trim() });
      setTitle("");
      setContext("");
      setLanguage("");
      setShowNew(false);
      onCreated(rec);
    } catch (err) {
      setError(errorMessage(err, "Could not create the recording"));
    } finally {
      setBusy(false);
    }
  }

  const supported = recordingSupported();

  return (
    <>
      {!supported && (
        <p className="rounded-control bg-neutral-100 p-3.5 text-small text-neutral-700">
          This browser does not expose audio recording (getUserMedia/MediaRecorder). Use a desktop browser such as Chrome, Firefox or
          Safari, or a mobile browser where recording is available.
        </p>
      )}
      <section className="flex flex-col gap-3">
        <div className="flex items-center justify-between gap-2">
          <CardHeader title="Recordings" description="Each recording is private to your account. Audio is kept until you delete it." />
          <Button type="button" onClick={() => setShowNew((v) => !v)}>
            {showNew ? "Cancel" : "+ New recording"}
          </Button>
        </div>
        {showNew && (
          <form
            onSubmit={(event) => { event.preventDefault(); void create(); }}
            className="flex flex-col gap-3 rounded-control bg-neutral-100 p-4"
          >
            <label className="flex flex-col gap-1.5 text-caption text-neutral-700">
              Title
              <Input value={title} onChange={(event) => setTitle(event.target.value)} placeholder="Organic Chemistry — Lecture 7" required />
            </label>
            <label className="flex flex-col gap-1.5 text-caption text-neutral-700">
              Context or what to listen for (optional)
              <textarea
                value={context}
                onChange={(event) => setContext(event.target.value)}
                rows={3}
                className="w-full rounded-control border border-input bg-card px-3 py-2 text-small placeholder:text-muted-foreground/70 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring/25"
                placeholder="Course, topic, names, terms or questions you care about"
              />
            </label>
            <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
              <label className="flex flex-col gap-1.5 text-caption text-neutral-700">
                Note style
                <Select value={template} onChange={(event) => setTemplate(event.target.value)}>
                  {Object.entries(TEMPLATE_LABELS).map(([value, label]) => (
                    <option key={value} value={value}>{label}</option>
                  ))}
                </Select>
              </label>
              <label className="flex flex-col gap-1.5 text-caption text-neutral-700">
                Language (optional)
                <Input value={language} onChange={(event) => setLanguage(event.target.value)} placeholder="Auto-detect" maxLength={3} />
              </label>
            </div>
            {error && <ErrorBanner>{error}</ErrorBanner>}
            <div>
              <Button type="submit" disabled={busy}>{busy ? "Creating..." : "Create and open recorder"}</Button>
            </div>
          </form>
        )}
        {recordings === null ? (
          <p className="text-small text-neutral-700">Loading...</p>
        ) : recordings.length === 0 ? (
          <p className="rounded-control bg-neutral-100 p-4 text-small text-neutral-700">No recordings yet. Create one above, then start recording from the recording page.</p>
        ) : (
          <ul className="flex flex-col gap-2">
            {recordings.map((rec) => (
              <li key={rec.id}>
                <button
                  type="button"
                  onClick={() => onOpen(rec.id)}
                  className="flex w-full items-center gap-3 rounded-control bg-neutral-100 p-3.5 text-left transition-colors hover:bg-neutral-200/70"
                >
                  <span className="min-w-0 flex-1">
                    <span className="block truncate text-small font-medium text-foreground">{rec.title}</span>
                    <span className="block text-caption text-neutral-700">
                      {when(rec.created_at)}
                      {rec.audio_seconds > 0 ? ` · ${baseDurationLabel(rec.audio_seconds)}` : ""}
                      {rec.audio_bytes > 0 ? " · audio saved" : ""}
                    </span>
                  </span>
                  <span className="rounded-full bg-background px-2 py-0.5 text-caption font-medium text-neutral-700">
                    {STATUS_LABELS[rec.status] ?? rec.status}
                  </span>
                </button>
              </li>
            ))}
          </ul>
        )}
      </section>
    </>
  );
}

function RecordingDetail({ id, onBack, onDeleted }: { id: string; onBack: () => void; onDeleted: () => void }) {
  const [detail, setDetail] = useState<EggyFlowDetail | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);
  const [recording, setRecording] = useState(false);
  const [elapsed, setElapsed] = useState(0);
  const recorderRef = useRef<ContinuousRecorder | null>(null);
  const startedAtRef = useRef<number>(0);
  const heartbeatRef = useRef<number | null>(null);
  const elapsedRef = useRef<number | null>(null);
  const [uploadWarning, setUploadWarning] = useState<string | null>(null);
  const [speakerDrafts, setSpeakerDrafts] = useState<Record<string, string>>({});
  const [savingSpeakers, setSavingSpeakers] = useState(false);

  const load = useCallback(async () => {
    try {
      const next = await getEggyFlowDetail(id);
      setDetail(next);
      setError(null);
      setSpeakerDrafts((current) => {
        const out: Record<string, string> = {};
        for (const sp of next.speakers) {
          const key = `${sp.part_index}:${sp.local_speaker}`;
          out[key] = current[key] ?? sp.display_name;
        }
        return out;
      });
    } catch (err) {
      setError(errorMessage(err, "Could not load the recording"));
    }
  }, [id]);

  useEffect(() => {
    void load();
  }, [load]);

  const status = detail?.recording.status;
  const active = status === "queued" || status === "transcribing" || status === "summarizing" || status === "finalizing";
  useEffect(() => {
    if (!active) return;
    const timer = window.setInterval(() => void load(), 3000);
    return () => window.clearInterval(timer);
  }, [active, load]);

  useEffect(() => {
    return () => {
      if (heartbeatRef.current) window.clearInterval(heartbeatRef.current);
      if (elapsedRef.current) window.clearInterval(elapsedRef.current);
    };
  }, []);

  async function startRecording() {
    setError(null);
    setUploadWarning(null);
    const mime = pickMimeType();
    if (!mime) {
      setError("This browser cannot record audio.");
      return;
    }
    if (mime === "") {
      setError("This browser cannot record any supported audio format.");
      return;
    }
    try {
      const recorder = new ContinuousRecorder(id, mime);
      recorder.onUploadError = (err) => setUploadWarning(`Audio is still saved locally, but an upload failed: ${errorMessage(err, "upload error")}. Use Recover to upload it later.`);
      recorder.onPart = (_seq, uploaded) => {
        if (uploaded) setUploadWarning(null);
      };
      await recorder.start();
      recorderRef.current = recorder;
      startedAtRef.current = Date.now();
      setElapsed(0);
      setRecording(true);
      elapsedRef.current = window.setInterval(() => setElapsed(Math.floor((Date.now() - startedAtRef.current) / 1000)), 1000);
      heartbeatRef.current = window.setInterval(() => { void heartbeatEggyFlow(id).catch(() => {}); }, 15000);
      void load();
    } catch (err) {
      setError(errorMessage(err, "Could not start recording"));
    }
  }

  async function stopAndTranscribe() {
    const recorder = recorderRef.current;
    if (!recorder) return;
    setBusy(true);
    setError(null);
    try {
      await recorder.stop();
      recorderRef.current = null;
      setRecording(false);
      if (heartbeatRef.current) window.clearInterval(heartbeatRef.current);
      if (elapsedRef.current) window.clearInterval(elapsedRef.current);
      await finishEggyFlowRecording(id);
      await deleteCaptureParts(id);
      await load();
    } catch (err) {
      setError(errorMessage(err, "Could not finish the recording. The audio is saved; use Recover to finish it."));
      await load();
    } finally {
      setBusy(false);
    }
  }

  async function recoverAndTranscribe() {
    if (!detail) return;
    setBusy(true);
    setError(null);
    try {
      const parts = await listCaptureParts(id);
      const mediaType = baseMediaType(detail.recording.audio_mime || parts[0]?.blob.type || "audio/webm");
      for (const part of parts) {
        await uploadStoredPart(id, part.seq, part.blob, mediaType);
      }
      await transcribeEggyFlowRecording(id);
      await deleteCaptureParts(id);
      await load();
    } catch (err) {
      setError(errorMessage(err, "Could not recover the recording"));
    } finally {
      setBusy(false);
    }
  }

  async function deleteRecording() {
    if (!window.confirm("Delete this recording, its saved audio and transcript? This cannot be undone.")) return;
    setBusy(true);
    setError(null);
    try {
      if (recorderRef.current) {
        await recorderRef.current.discard();
        recorderRef.current = null;
      }
      if (heartbeatRef.current) window.clearInterval(heartbeatRef.current);
      if (elapsedRef.current) window.clearInterval(elapsedRef.current);
      await deleteEggyFlowRecording(id);
      await deleteCaptureParts(id);
      onDeleted();
    } catch (err) {
      setError(errorMessage(err, "Could not delete the recording"));
      setBusy(false);
    }
  }

  async function runAction(action: () => Promise<unknown>) {
    setBusy(true);
    setError(null);
    try {
      await action();
      await load();
    } catch (err) {
      setError(errorMessage(err, "The request failed"));
    } finally {
      setBusy(false);
    }
  }

  async function saveSpeakers() {
    if (!detail) return;
    setSavingSpeakers(true);
    setError(null);
    try {
      const speakers: EggyFlowSpeaker[] = detail.speakers.map((sp) => ({
        ...sp,
        display_name: (speakerDrafts[`${sp.part_index}:${sp.local_speaker}`] ?? sp.display_name).trim() || sp.display_name,
      }));
      await updateEggyFlowSpeakers(id, speakers);
      await load();
    } catch (err) {
      setError(errorMessage(err, "Could not save speaker names"));
    } finally {
      setSavingSpeakers(false);
    }
  }

  if (!detail) {
    return <p className="text-small text-neutral-700">Loading...</p>;
  }
  const rec = detail.recording;
  const canRecord = rec.status === "draft" || rec.status === "recording" || rec.status === "interrupted";
  const showRecover = !recording && (rec.status === "recording" || rec.status === "interrupted" || rec.status === "failed");
  const groups = new Map<string, EggyFlowSpeaker[]>();
  for (const sp of detail.speakers) {
    const list = groups.get(sp.canonical_id) ?? [];
    list.push(sp);
    groups.set(sp.canonical_id, list);
  }

  return (
    <>
      {error && <ErrorBanner>{error}</ErrorBanner>}
      {uploadWarning && <ErrorBanner>{uploadWarning}</ErrorBanner>}
      <section className="flex flex-col gap-3 rounded-card bg-neutral-100 p-4">
        <div className="flex flex-wrap items-start justify-between gap-2">
          <div className="min-w-0">
            <h2 className="text-title font-semibold tracking-tight">{rec.title}</h2>
            <p className="mt-1 text-caption text-neutral-700">
              {TEMPLATE_LABELS[rec.template] ?? rec.template} · {STATUS_LABELS[rec.status] ?? rec.status}
              {rec.model ? ` · ${rec.model}` : ""}
            </p>
            {rec.context && <p className="mt-2 whitespace-pre-wrap text-small text-neutral-700">{rec.context}</p>}
          </div>
          <span className="rounded-full bg-background px-2.5 py-1 text-caption font-medium text-neutral-700">{STATUS_LABELS[rec.status] ?? rec.status}</span>
        </div>
        {rec.error && <ErrorBanner>{rec.error}</ErrorBanner>}
        {recording && (
          <div className="flex flex-col gap-2 rounded-control bg-background p-3.5">
            <p className="text-small font-medium text-foreground">Recording… {baseDurationLabel(elapsed)}</p>
            <p className="text-caption text-neutral-700">
              Keep this tab open and the screen awake. Audio is saved in short parts as it records; if the tab closes or the phone locks, come back here and use Recover.
            </p>
            <div className="flex flex-wrap gap-2">
              <Button type="button" onClick={() => void stopAndTranscribe()} disabled={busy}>
                {busy ? "Finishing..." : "Stop & transcribe"}
              </Button>
            </div>
          </div>
        )}
        {!recording && (
          <div className="flex flex-wrap gap-2">
            {canRecord && (
              <Button type="button" onClick={() => void startRecording()} disabled={busy}>
                {rec.status === "draft" ? "Start recording" : "Record more"}
              </Button>
            )}
            {showRecover && (
              <Button type="button" variant="outline" onClick={() => void recoverAndTranscribe()} disabled={busy}>
                {busy ? "Working..." : rec.status === "failed" ? "Retry transcription" : "Recover & transcribe"}
              </Button>
            )}
            <Button type="button" variant="destructive" onClick={() => void deleteRecording()} disabled={busy}>Delete</Button>
          </div>
        )}
      </section>

      {detail.audio_available && (
        <section className="flex flex-col gap-2 rounded-card bg-neutral-100 p-4">
          <CardHeader title="Saved recording" description="Play or download the original audio. It is kept until you delete this recording." />
          <audio controls preload="metadata" className="w-full" src={`/api/eggyflow/recordings/${encodeURIComponent(rec.id)}/audio`} />
          <div className="flex flex-wrap gap-2">
            <a className={cn(buttonVariants({ variant: "outline", size: "sm" }), "no-underline")} href={`/api/eggyflow/recordings/${encodeURIComponent(rec.id)}/audio?download=1`}>
              Download audio
            </a>
            {rec.audio_seconds > 0 && <span className="self-center text-caption text-neutral-700">{baseDurationLabel(rec.audio_seconds)}</span>}
          </div>
        </section>
      )}

      <section className="flex flex-col gap-2 rounded-card bg-neutral-100 p-4">
        <CardHeader
          title="Prep brief"
          description="Optional: ask your selected text model for likely topics and questions before you listen."
        />
        {detail.prep ? (
          <>
            <pre className="whitespace-pre-wrap font-sans text-small text-foreground">{detail.prep.body}</pre>
            <div>
              <Button type="button" variant="outline" size="sm" disabled={busy} onClick={() => void runAction(() => generateEggyFlowPrep(id))}>
                Regenerate prep
              </Button>
            </div>
          </>
        ) : (
          <div>
            <Button type="button" variant="outline" size="sm" disabled={busy} onClick={() => void runAction(() => generateEggyFlowPrep(id))}>
              Generate prep brief
            </Button>
          </div>
        )}
      </section>

      {(rec.status === "draft" || active) && (
        <p className="rounded-control bg-neutral-100 p-3.5 text-small text-neutral-700">
          {active ? `Transcribing: ${detail.parts_done} of ${detail.parts_total || "?"} parts done.` : "Record audio above to create a transcript."}
        </p>
      )}

      <section className="flex flex-col gap-3 rounded-card bg-neutral-100 p-4">
        <div className="flex flex-wrap items-start justify-between gap-2">
          <CardHeader title="Transcript" description="Segments are ordered by time. Speaker labels are detected per transcription part; rename them, or give speakers the same name to merge them." />
          {detail.total_cost_usd > 0 && <span className="text-caption text-neutral-700">Cost so far: ${detail.total_cost_usd.toFixed(4)}</span>}
        </div>
        {detail.segments.length === 0 ? (
          <p className="text-small text-neutral-700">
            {active ? "Transcript is being prepared..." : rec.status === "failed" ? "Transcription did not finish. Retry it above; the saved audio is safe." : "No transcript yet."}
          </p>
        ) : (
          <>
            {groups.size > 0 && (
              <div className="flex flex-col gap-2 rounded-control bg-background p-3">
                <p className="text-caption font-medium text-neutral-700">Speakers</p>
                {Array.from(groups.entries()).map(([canonical, rows]) => {
                  const first = rows[0];
                  const key = `${first.part_index}:${first.local_speaker}`;
                  return (
                    <label key={canonical} className="flex items-center gap-2 text-caption text-neutral-700">
                      <span className="w-28 shrink-0">Part {first.part_index + 1} · Speaker {first.local_speaker + 1}</span>
                      <Input
                        value={speakerDrafts[key] ?? first.display_name}
                        onChange={(event) => {
                          const value = event.target.value;
                          setSpeakerDrafts((current) => {
                            const next = { ...current };
                            for (const row of rows) next[`${row.part_index}:${row.local_speaker}`] = value;
                            return next;
                          });
                        }}
                        className="h-9"
                      />
                    </label>
                  );
                })}
                <div>
                  <Button type="button" size="sm" variant="outline" disabled={savingSpeakers} onClick={() => void saveSpeakers()}>
                    {savingSpeakers ? "Saving..." : "Save speaker names"}
                  </Button>
                </div>
              </div>
            )}
            <ol className="flex flex-col gap-2">
              {detail.segments.map((seg, index) => (
                <li key={`${seg.part_index}-${seg.start_ms}-${index}`} className="grid grid-cols-[auto_1fr] gap-x-3 gap-y-1 rounded-control bg-background p-3">
                  <span className="font-mono text-caption text-neutral-700">{stamp(seg.start_ms)}</span>
                  <span className="text-small text-foreground">
                    {seg.speaker && <span className="mr-1.5 font-medium text-neutral-700">{seg.speaker}:</span>}
                    {seg.text}
                  </span>
                </li>
              ))}
            </ol>
            <div>
              <Button type="button" size="sm" variant="outline" disabled={busy} onClick={() => {
                const text = detail.segments.map((seg) => `[${stamp(seg.start_ms)}] ${seg.speaker ? `${seg.speaker}: ` : ""}${seg.text}`).join("\n");
                void navigator.clipboard?.writeText(text);
              }}>
                Copy transcript
              </Button>
            </div>
          </>
        )}
      </section>

      <section className="flex flex-col gap-2 rounded-card bg-neutral-100 p-4">
        <CardHeader title="Summary notes" description="Generated with your selected text model after transcription. You can regenerate it after renaming speakers." />
        {rec.summary_error && !detail.summary && <ErrorBanner>{rec.summary_error}</ErrorBanner>}
        {detail.summary ? (
          <>
            <pre className="whitespace-pre-wrap font-sans text-small text-foreground">{detail.summary.body}</pre>
            <div className="flex flex-wrap gap-2">
              <Button type="button" size="sm" variant="outline" disabled={busy} onClick={() => void runAction(() => generateEggyFlowSummary(id))}>
                Regenerate summary
              </Button>
              <Button type="button" size="sm" variant="outline" onClick={() => void navigator.clipboard?.writeText(detail.summary?.body ?? "")}>
                Copy notes
              </Button>
            </div>
          </>
        ) : (
          <div>
            <Button type="button" size="sm" variant="outline" disabled={busy || detail.segments.length === 0} onClick={() => void runAction(() => generateEggyFlowSummary(id))}>
              Generate summary
            </Button>
          </div>
        )}
      </section>
      <div>
        <Button type="button" variant="ghost" size="sm" onClick={onBack}>Back to recordings</Button>
      </div>
    </>
  );
}

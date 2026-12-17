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
  patchEggyFlowRecording,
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
  deleteCaptureParts,
  isNetworkError,
  pickMimeType,
  recordingSupported,
  uploadPendingParts,
} from "./recorder";
import { downloadExport, transcriptText } from "./export";
import { cn, errorMessage } from "../../lib/utils";

// friendly turns a browser network failure ("Failed to fetch") into words the
// owner can act on; everything else keeps the server's own message.
function friendly(err: unknown, fallback: string): string {
  if (isNetworkError(err)) return "Couldn't reach Eggy. Check your connection and try again.";
  return errorMessage(err, fallback);
}

function defaultTitle(): string {
  const now = new Date();
  return `Recording · ${now.toLocaleString(undefined, { month: "short", day: "numeric", hour: "2-digit", minute: "2-digit" })}`;
}

const TEMPLATE_KEY = "eggyflow.template";

const TEMPLATE_LABELS: Record<string, string> = { lecture: "Lecture notes", meeting: "Meeting minutes", study: "Study guide" };
const STATUS_LABELS: Record<string, string> = {
  draft: "Not recorded",
  recording: "In progress",
  interrupted: "Interrupted",
  finalizing: "Finalizing",
  queued: "Queued",
  transcribing: "Transcribing",
  summarizing: "Writing notes",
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

type View = { kind: "list" } | { kind: "detail"; id: string; autoStart?: boolean };

const CLOSE_CLASS = "flex h-11 w-11 items-center justify-center rounded-control text-neutral-700 hover:bg-neutral-100";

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
      setError(friendly(err, "Could not load recordings"));
    }
  }, []);

  useEffect(() => {
    void load();
  }, [load]);

  const backToList = useCallback(() => {
    setView({ kind: "list" });
    void load();
  }, [load]);

  return (
    <PageShell as="div">
      <PageHeader
        title="EggyFlow"
        onOpenSidebar={onOpenSidebar}
        description={view.kind === "list" ? "Record a lecture or meeting, then get a transcript and notes you can export." : undefined}
        action={
          <div className="flex items-center gap-1">
            {view.kind === "detail" && (
              <Button type="button" variant="ghost" size="sm" onClick={backToList}>
                All recordings
              </Button>
            )}
            <button type="button" onClick={onClose} aria-label="Close" title="Close" className={CLOSE_CLASS}>
              <CloseIcon />
            </button>
          </div>
        }
      />
      {error && view.kind === "list" && <ErrorBanner>{error}</ErrorBanner>}
      {view.kind === "list" ? (
        <RecordingsList
          recordings={recordings}
          onOpen={(id) => setView({ kind: "detail", id })}
          onCreated={(rec) => setView({ kind: "detail", id: rec.id, autoStart: true })}
        />
      ) : (
        <RecordingDetail key={view.id} id={view.id} autoStart={view.autoStart === true} onDeleted={backToList} />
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
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const supported = recordingSupported();

  // One tap: the recording gets a dated title and the last note style used,
  // and opens already recording. Everything else is editable afterwards.
  async function startNew() {
    setBusy(true);
    setError(null);
    try {
      const template = localStorage.getItem(TEMPLATE_KEY) ?? "lecture";
      const rec = await createEggyFlowRecording({ title: defaultTitle(), context: "", template: TEMPLATE_LABELS[template] ? template : "lecture", language: "" });
      onCreated(rec);
    } catch (err) {
      setError(friendly(err, "Could not start a recording"));
      setBusy(false);
    }
  }

  return (
    <>
      {!supported ? (
        <p className="rounded-control bg-neutral-100 p-3.5 text-small text-neutral-700">
          This browser can't record audio. Use a current desktop or mobile browser such as Chrome, Firefox or Safari.
        </p>
      ) : (
        <section className="flex flex-col items-start gap-2 rounded-card bg-neutral-100 p-5">
          <Button type="button" size="lg" onClick={() => void startNew()} disabled={busy}>
            <span aria-hidden className="mr-2 inline-block h-2.5 w-2.5 rounded-full bg-tomato" />
            {busy ? "Starting..." : "Start recording"}
          </Button>
          <p className="text-caption text-neutral-700">You can name it and add context while it records.</p>
          {error && <ErrorBanner>{error}</ErrorBanner>}
        </section>
      )}
      <section className="flex flex-col gap-3">
        <CardHeader title="Recordings" description="Private to your account. Audio is kept until you delete it." />
        {recordings === null ? (
          <p className="text-small text-neutral-700">Loading...</p>
        ) : recordings.length === 0 ? (
          <p className="text-small text-neutral-700">No recordings yet.</p>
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
                      {` · ${TEMPLATE_LABELS[rec.template] ?? rec.template}`}
                    </span>
                  </span>
                  {rec.status !== "ready" && (
                    <span className="rounded-full bg-background px-2 py-0.5 text-caption font-medium text-neutral-700">{STATUS_LABELS[rec.status] ?? rec.status}</span>
                  )}
                </button>
              </li>
            ))}
          </ul>
        )}
      </section>
    </>
  );
}

const TEXTAREA_CLASS =
  "w-full rounded-control border border-input bg-card px-3 py-2 text-small placeholder:text-muted-foreground/70 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring/25";

function RecordingDetail({ id, autoStart, onDeleted }: { id: string; autoStart: boolean; onDeleted: () => void }) {
  const [detail, setDetail] = useState<EggyFlowDetail | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [offline, setOffline] = useState(false);
  const [busy, setBusy] = useState(false);
  const [recording, setRecording] = useState(false);
  const [elapsed, setElapsed] = useState(0);
  const recorderRef = useRef<ContinuousRecorder | null>(null);
  const startedAtRef = useRef<number>(0);
  const heartbeatRef = useRef<number | null>(null);
  const elapsedRef = useRef<number | null>(null);
  const autoStartedRef = useRef(false);
  const seededRef = useRef(false);
  const [uploadWarning, setUploadWarning] = useState<string | null>(null);
  const [title, setTitle] = useState("");
  const [context, setContext] = useState("");
  const [speakerDrafts, setSpeakerDrafts] = useState<Record<string, string>>({});
  const [savingSpeakers, setSavingSpeakers] = useState(false);
  const [copied, setCopied] = useState(false);

  const load = useCallback(async () => {
    try {
      const next = await getEggyFlowDetail(id);
      if (!seededRef.current) {
        seededRef.current = true;
        setTitle(next.recording.title);
        setContext(next.recording.context);
      }
      setDetail(next);
      setOffline(false);
      setSpeakerDrafts((current) => {
        const out: Record<string, string> = {};
        for (const sp of next.speakers) {
          const key = `${sp.part_index}:${sp.local_speaker}`;
          out[key] = current[key] ?? sp.display_name;
        }
        return out;
      });
    } catch (err) {
      // A poll that misses keeps the page as it was; only the first load errors.
      if (isNetworkError(err)) setOffline(true);
      else setError(friendly(err, "Could not load the recording"));
    }
  }, [id]);

  useEffect(() => {
    void load();
  }, [load]);

  const status = detail?.recording.status;
  const active = status === "queued" || status === "transcribing" || status === "summarizing" || status === "finalizing";
  useEffect(() => {
    if (!active && !offline) return;
    const timer = window.setInterval(() => void load(), 3000);
    return () => window.clearInterval(timer);
  }, [active, offline, load]);

  function clearTimers() {
    if (heartbeatRef.current) window.clearInterval(heartbeatRef.current);
    if (elapsedRef.current) window.clearInterval(elapsedRef.current);
    heartbeatRef.current = null;
    elapsedRef.current = null;
  }

  useEffect(() => clearTimers, []);

  const startRecording = useCallback(async () => {
    setError(null);
    setUploadWarning(null);
    const mime = pickMimeType();
    if (!mime) {
      setError("This browser cannot record audio.");
      return;
    }
    try {
      const recorder = new ContinuousRecorder(id, mime);
      recorder.onUploadError = () =>
        setUploadWarning("Connection to Eggy dropped. Recording continues and audio is kept on this device; it will be sent when you stop.");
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
    } catch (err) {
      const denied = err instanceof DOMException && (err.name === "NotAllowedError" || err.name === "SecurityError");
      setError(denied ? "Microphone access was blocked. Allow it in your browser's site settings, then press Start recording." : friendly(err, "Could not start recording"));
    }
  }, [id]);

  useEffect(() => {
    if (autoStart && detail && !autoStartedRef.current && detail.recording.status === "draft") {
      autoStartedRef.current = true;
      void startRecording();
    }
  }, [autoStart, detail, startRecording]);

  // finishUpload sends anything still held on this device, then finalizes.
  async function finishUpload(mediaType: string) {
    await uploadPendingParts(id, mediaType);
    await finishEggyFlowRecording(id);
    await deleteCaptureParts(id);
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
      clearTimers();
      await finishUpload(recorder.mediaType);
      setUploadWarning(null);
    } catch (err) {
      setError(`${friendly(err, "Could not finish the recording")} Your audio is safe on this device; press Retry upload.`);
    } finally {
      await load();
      setBusy(false);
    }
  }

  async function recover() {
    if (!detail) return;
    setBusy(true);
    setError(null);
    try {
      if (detail.recording.status === "failed") {
        await transcribeEggyFlowRecording(id);
      } else {
        await finishUpload(detail.recording.audio_mime);
      }
    } catch (err) {
      setError(friendly(err, "Could not recover the recording"));
    } finally {
      await load();
      setBusy(false);
    }
  }

  async function deleteRecording() {
    if (!window.confirm("Delete this recording, its audio, transcript and notes? This cannot be undone.")) return;
    setBusy(true);
    setError(null);
    try {
      if (recorderRef.current) {
        await recorderRef.current.discard();
        recorderRef.current = null;
      }
      clearTimers();
      await deleteEggyFlowRecording(id);
      await deleteCaptureParts(id);
      onDeleted();
    } catch (err) {
      setError(friendly(err, "Could not delete the recording"));
      setBusy(false);
    }
  }

  async function runAction(action: () => Promise<unknown>, fallback: string) {
    setBusy(true);
    setError(null);
    try {
      await action();
    } catch (err) {
      setError(friendly(err, fallback));
    } finally {
      await load();
      setBusy(false);
    }
  }

  async function saveField(patch: { title?: string; context?: string; template?: string }) {
    try {
      const rec = await patchEggyFlowRecording(id, patch);
      setDetail((prev) => (prev ? { ...prev, recording: rec } : prev));
      if (patch.template) localStorage.setItem(TEMPLATE_KEY, patch.template);
    } catch (err) {
      setError(friendly(err, "Could not save"));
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
      setError(friendly(err, "Could not save speaker names"));
    } finally {
      setSavingSpeakers(false);
    }
  }

  if (!detail) {
    return error ? <ErrorBanner>{error}</ErrorBanner> : <p className="text-small text-neutral-700">Loading...</p>;
  }
  const rec = detail.recording;
  const canRecord = !recording && (rec.status === "draft" || rec.status === "recording" || rec.status === "interrupted");
  const showRecover = !recording && (rec.status === "recording" || rec.status === "interrupted" || rec.status === "failed");
  const hasTranscript = detail.segments.length > 0;
  const groups = new Map<string, EggyFlowSpeaker[]>();
  for (const sp of detail.speakers) {
    const list = groups.get(sp.canonical_id) ?? [];
    list.push(sp);
    groups.set(sp.canonical_id, list);
  }
  const meta = [when(rec.created_at), rec.audio_seconds > 0 ? baseDurationLabel(rec.audio_seconds) : "", recording ? "" : STATUS_LABELS[rec.status] ?? rec.status]
    .filter(Boolean)
    .join(" · ");

  return (
    <>
      {error && <ErrorBanner>{error}</ErrorBanner>}
      {uploadWarning && <p className="rounded-control bg-neutral-100 p-3 text-small text-neutral-700">{uploadWarning}</p>}
      {offline && <p className="text-caption text-neutral-700">Reconnecting to Eggy...</p>}

      <section className="flex flex-col gap-4 rounded-card bg-neutral-100 p-4">
        <div className="flex flex-col gap-1">
          <input
            aria-label="Title"
            value={title}
            onChange={(event) => setTitle(event.target.value)}
            onBlur={() => {
              const next = title.trim();
              if (next && next !== rec.title) void saveField({ title: next });
              else setTitle(rec.title);
            }}
            onKeyDown={(event) => { if (event.key === "Enter") event.currentTarget.blur(); }}
            className="-mx-1 rounded-control bg-transparent px-1 text-title font-semibold tracking-tight text-foreground outline-none hover:bg-background/60 focus:bg-background"
          />
          <p className="text-caption text-neutral-700">{meta}</p>
        </div>

        {recording ? (
          <div className="flex flex-wrap items-center gap-3">
            <span className="flex items-center gap-2 font-mono text-title text-foreground">
              <span aria-hidden className="inline-block h-3 w-3 animate-pulse rounded-full bg-tomato" />
              {baseDurationLabel(elapsed)}
            </span>
            <Button type="button" onClick={() => void stopAndTranscribe()} disabled={busy}>
              {busy ? "Saving..." : "Stop & transcribe"}
            </Button>
            <p className="basis-full text-caption text-neutral-700">Keep this tab open and the screen on.</p>
          </div>
        ) : (
          (canRecord || showRecover) && (
            <div className="flex flex-wrap gap-2">
              {canRecord && (
                <Button type="button" onClick={() => void startRecording()} disabled={busy}>
                  {rec.status === "draft" ? "Start recording" : "Record more"}
                </Button>
              )}
              {showRecover && (
                <Button type="button" variant="outline" onClick={() => void recover()} disabled={busy}>
                  {busy ? "Working..." : rec.status === "failed" ? "Retry transcription" : "Retry upload & transcribe"}
                </Button>
              )}
            </div>
          )
        )}
        {rec.error && <ErrorBanner>{rec.error}</ErrorBanner>}
        {active && (
          <p className="text-small text-neutral-700">
            {rec.status === "summarizing"
              ? "Writing notes..."
              : `Transcribing${detail.parts_total ? ` · ${detail.parts_done} of ${detail.parts_total} parts` : ""}... You can leave this page.`}
          </p>
        )}
        {detail.audio_available && (
          <audio controls preload="metadata" className="w-full" src={`/api/eggyflow/recordings/${encodeURIComponent(rec.id)}/audio`} />
        )}

        <details className="group rounded-control bg-background p-3" open={rec.status === "draft" || recording}>
          <summary className="cursor-pointer text-small font-medium text-foreground">Details for better notes</summary>
          <div className="mt-3 flex flex-col gap-3">
            <label className="flex flex-col gap-1.5 text-caption text-neutral-700">
              Note style
              <Select value={rec.template} onChange={(event) => void saveField({ template: event.target.value })}>
                {Object.entries(TEMPLATE_LABELS).map(([value, label]) => (
                  <option key={value} value={value}>{label}</option>
                ))}
              </Select>
            </label>
            <label className="flex flex-col gap-1.5 text-caption text-neutral-700">
              Context (optional)
              <textarea
                value={context}
                onChange={(event) => setContext(event.target.value)}
                onBlur={() => { if (context.trim() !== rec.context) void saveField({ context: context.trim() }); }}
                rows={3}
                className={TEXTAREA_CLASS}
                placeholder="Course or meeting, names, terms or questions you care about"
              />
            </label>
            {rec.status === "draft" || recording ? (
              <div className="flex flex-col gap-2">
                {detail.prep && <pre className="whitespace-pre-wrap font-sans text-small text-foreground">{detail.prep.body}</pre>}
                <div>
                  <Button type="button" variant="outline" size="sm" disabled={busy} onClick={() => void runAction(() => generateEggyFlowPrep(id), "Could not write the prep brief")}>
                    {detail.prep ? "Regenerate prep brief" : "What should I listen for?"}
                  </Button>
                </div>
              </div>
            ) : null}
            {detail.total_cost_usd > 0 && <p className="text-caption text-neutral-700">Model cost so far: ${detail.total_cost_usd.toFixed(4)}</p>}
          </div>
        </details>
      </section>

      {hasTranscript && (
        <section className="flex flex-wrap items-center gap-2">
          <span className="text-caption font-medium text-neutral-700">Export</span>
          <Button type="button" size="sm" variant="outline" onClick={() => downloadExport(detail, "markdown")}>Notes + transcript (.md)</Button>
          <Button type="button" size="sm" variant="outline" onClick={() => downloadExport(detail, "text")}>Transcript (.txt)</Button>
          <Button type="button" size="sm" variant="outline" onClick={() => downloadExport(detail, "srt")}>Subtitles (.srt)</Button>
          {detail.audio_available && (
            <a className={cn(buttonVariants({ variant: "outline", size: "sm" }), "no-underline")} href={`/api/eggyflow/recordings/${encodeURIComponent(rec.id)}/audio?download=1`}>
              Audio
            </a>
          )}
        </section>
      )}

      {(hasTranscript || detail.summary) && (
        <section className="flex flex-col gap-2 rounded-card bg-neutral-100 p-4">
          <div className="flex flex-wrap items-center justify-between gap-2">
            <CardHeader title="Notes" />
            <div className="flex gap-2">
              {detail.summary && (
                <Button type="button" size="sm" variant="ghost" onClick={() => void navigator.clipboard?.writeText(detail.summary?.body ?? "")}>Copy</Button>
              )}
              {rec.status === "ready" && (
                <Button type="button" size="sm" variant="outline" disabled={busy} onClick={() => void runAction(() => generateEggyFlowSummary(id), "Could not start writing notes")}>
                  {detail.summary ? "Rewrite notes" : "Write notes"}
                </Button>
              )}
            </div>
          </div>
          {rec.summary_error && <ErrorBanner>{rec.summary_error}</ErrorBanner>}
          {detail.summary ? (
            <pre className="whitespace-pre-wrap font-sans text-small text-foreground">{detail.summary.body}</pre>
          ) : (
            !active && <p className="text-small text-neutral-700">No notes yet.</p>
          )}
        </section>
      )}

      {hasTranscript && (
        <section className="flex flex-col gap-3 rounded-card bg-neutral-100 p-4">
          <div className="flex flex-wrap items-center justify-between gap-2">
            <CardHeader title="Transcript" />
            <Button type="button" size="sm" variant="ghost" onClick={() => {
              void navigator.clipboard?.writeText(transcriptText(detail.segments)).then(() => {
                setCopied(true);
                window.setTimeout(() => setCopied(false), 1500);
              });
            }}>
              {copied ? "Copied" : "Copy"}
            </Button>
          </div>
          {groups.size > 0 && (
            <details className="rounded-control bg-background p-3">
              <summary className="cursor-pointer text-small font-medium text-foreground">Rename speakers</summary>
              <div className="mt-3 flex flex-col gap-2">
                <p className="text-caption text-neutral-700">Give two speakers the same name to merge them. Rewrite the notes afterwards to use the new names.</p>
                {Array.from(groups.entries()).map(([canonical, rows]) => {
                  const first = rows[0];
                  const key = `${first.part_index}:${first.local_speaker}`;
                  return (
                    <label key={canonical} className="flex items-center gap-2 text-caption text-neutral-700">
                      <span className="w-32 shrink-0">Part {first.part_index + 1} · Speaker {first.local_speaker + 1}</span>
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
                    {savingSpeakers ? "Saving..." : "Save names"}
                  </Button>
                </div>
              </div>
            </details>
          )}
          <ol className="flex flex-col gap-1">
            {detail.segments.map((seg, index) => (
              <li key={`${seg.part_index}-${seg.start_ms}-${index}`} className="grid grid-cols-[3.5rem_1fr] gap-x-3 py-1">
                <span className="pt-0.5 font-mono text-caption text-neutral-700">{stamp(seg.start_ms)}</span>
                <span className="text-small text-foreground">
                  {seg.speaker && <span className="mr-1.5 font-medium text-neutral-700">{seg.speaker}:</span>}
                  {seg.text}
                </span>
              </li>
            ))}
          </ol>
        </section>
      )}

      {!recording && (
        <div>
          <Button type="button" variant="ghost" size="sm" className="text-tomato hover:text-tomato" onClick={() => void deleteRecording()} disabled={busy}>
            Delete recording
          </Button>
        </div>
      )}
    </>
  );
}

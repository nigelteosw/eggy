// Continuous browser capture for EggyFlow. One MediaRecorder runs for the
// whole recording; every ~5 second dataavailable slice is mirrored in
// IndexedDB and uploaded as an idempotent capture part. The server concatenates
// the parts into one saved recording on Finish, and recovery re-uploads the
// missing ones after a crash, reload or phone lock.
import { uploadEggyFlowCapture } from "../../lib/api";

export const MIME_CANDIDATES = [
  "audio/webm;codecs=opus",
  "audio/webm",
  "audio/ogg;codecs=opus",
  "audio/ogg",
  "audio/mp4;codecs=mp4a.40.2",
  "audio/mp4",
];

export const TIMESLICE_MS = 5000;

export function recordingSupported(): boolean {
  return typeof window !== "undefined" && typeof MediaRecorder !== "undefined" && !!navigator.mediaDevices?.getUserMedia;
}

export function pickMimeType(): string | null {
  if (!recordingSupported()) return null;
  for (const candidate of MIME_CANDIDATES) {
    if (MediaRecorder.isTypeSupported(candidate)) return candidate;
  }
  return "";
}

export function baseMediaType(mimeType: string): string {
  const base = mimeType.split(";")[0].trim().toLowerCase();
  if (base === "audio/ogg") return "audio/ogg";
  if (base === "audio/mp4") return "audio/mp4";
  return "audio/webm";
}

export function baseDurationLabel(seconds: number): string {
  const total = Math.max(0, Math.floor(seconds));
  const h = Math.floor(total / 3600);
  const m = Math.floor((total % 3600) / 60);
  const s = total % 60;
  if (h > 0) return `${h}:${String(m).padStart(2, "0")}:${String(s).padStart(2, "0")}`;
  return `${m}:${String(s).padStart(2, "0")}`;
}

export type StoredPart = { recordingId: string; seq: number; blob: Blob };

const DB_NAME = "eggyflow-capture";
const STORE = "parts";

function openDB(): Promise<IDBDatabase> {
  return new Promise((resolve, reject) => {
    if (typeof indexedDB === "undefined") {
      reject(new Error("IndexedDB is unavailable"));
      return;
    }
    const request = indexedDB.open(DB_NAME, 1);
    request.onupgradeneeded = () => {
      const db = request.result;
      if (!db.objectStoreNames.contains(STORE)) {
        db.createObjectStore(STORE, { keyPath: "key" });
      }
    };
    request.onsuccess = () => resolve(request.result);
    request.onerror = () => reject(request.error ?? new Error("IndexedDB open failed"));
  });
}

export async function saveCapturePart(part: StoredPart): Promise<void> {
  try {
    const db = await openDB();
    await new Promise<void>((resolve, reject) => {
      const tx = db.transaction(STORE, "readwrite");
      tx.objectStore(STORE).put({ key: `${part.recordingId}:${part.seq}`, ...part });
      tx.oncomplete = () => resolve();
      tx.onerror = () => reject(tx.error);
    });
    db.close();
  } catch {
    // Local crash recovery is best effort; the direct upload still runs.
  }
}

export async function deleteCapturePart(recordingId: string, seq: number): Promise<void> {
  try {
    const db = await openDB();
    await new Promise<void>((resolve, reject) => {
      const tx = db.transaction(STORE, "readwrite");
      tx.objectStore(STORE).delete(`${recordingId}:${seq}`);
      tx.oncomplete = () => resolve();
      tx.onerror = () => reject(tx.error);
    });
    db.close();
  } catch {
    // best effort
  }
}

export async function listCaptureParts(recordingId: string): Promise<StoredPart[]> {
  try {
    const db = await openDB();
    const all = await new Promise<StoredPart[]>((resolve, reject) => {
      const tx = db.transaction(STORE, "readonly");
      const request = tx.objectStore(STORE).getAll();
      request.onsuccess = () => resolve((request.result as (StoredPart & { key: string })[]).filter((part) => part.recordingId === recordingId));
      request.onerror = () => reject(request.error);
    });
    db.close();
    return all.sort((a, b) => a.seq - b.seq);
  } catch {
    return [];
  }
}

export async function deleteCaptureParts(recordingId: string): Promise<void> {
  try {
    const db = await openDB();
    await new Promise<void>((resolve, reject) => {
      const tx = db.transaction(STORE, "readwrite");
      const store = tx.objectStore(STORE);
      const request = store.openCursor();
      request.onsuccess = () => {
        const cursor = request.result;
        if (!cursor) return;
        const value = cursor.value as StoredPart;
        if (value.recordingId === recordingId) cursor.delete();
        cursor.continue();
      };
      tx.oncomplete = () => resolve();
      tx.onerror = () => reject(tx.error);
    });
    db.close();
  } catch {
    // best effort
  }
}

function delay(ms: number): Promise<void> {
  return new Promise((resolve) => window.setTimeout(resolve, ms));
}

// A network drop surfaces from fetch as a bare TypeError ("Failed to fetch",
// "Load failed", "NetworkError ..."); only those, and 5xx, are worth retrying.
export function isNetworkError(err: unknown): boolean {
  return err instanceof TypeError;
}

function retryable(err: unknown): boolean {
  if (isNetworkError(err)) return true;
  const status = (err as { status?: number } | null)?.status;
  return typeof status === "number" && (status >= 500 || status === 408 || status === 429);
}

const UPLOAD_BACKOFF_MS = [500, 1000, 2000, 4000, 8000, 15000];

export async function uploadStoredPart(recordingId: string, seq: number, blob: Blob, mediaType: string): Promise<void> {
  for (let attempt = 0; ; attempt++) {
    try {
      await uploadEggyFlowCapture(recordingId, seq, blob, mediaType);
      await deleteCapturePart(recordingId, seq);
      return;
    } catch (err) {
      if (attempt >= UPLOAD_BACKOFF_MS.length || !retryable(err)) throw err;
      await delay(UPLOAD_BACKOFF_MS[attempt]);
    }
  }
}

// uploadPendingParts re-sends every part still held locally (an upload that
// failed while recording, or a tab that closed mid-recording). Parts already on
// the server are accepted again idempotently.
export async function uploadPendingParts(recordingId: string, fallbackMediaType: string): Promise<number> {
  const parts = await listCaptureParts(recordingId);
  const mediaType = baseMediaType(fallbackMediaType || parts[0]?.blob.type || "audio/webm");
  for (const part of parts) {
    await uploadStoredPart(recordingId, part.seq, part.blob, mediaType);
  }
  return parts.length;
}

// ContinuousRecorder owns one getUserMedia stream and one MediaRecorder. Each
// dataavailable slice is assigned a monotonic sequence number, saved locally
// first and then uploaded in order. Callers call stop() on Finish; discard()
// stops tracks without uploading further data.
export class ContinuousRecorder {
  readonly mimeType: string;
  readonly mediaType: string;
  private readonly recordingId: string;
  private stream: MediaStream | null = null;
  private recorder: MediaRecorder | null = null;
  private seq = 0;
  private chain: Promise<void> = Promise.resolve();
  private uploadErrors = 0;
  private stopped = false;
  onUploadError?: (err: unknown) => void;
  onPart?: (seq: number, uploaded: boolean) => void;

  constructor(recordingId: string, mimeType: string) {
    this.recordingId = recordingId;
    this.mimeType = mimeType;
    this.mediaType = baseMediaType(mimeType);
  }

  async start(): Promise<void> {
    if (!this.mimeType) throw new Error("This browser cannot record audio.");
    this.stream = await navigator.mediaDevices.getUserMedia({ audio: true });
    const recorder = new MediaRecorder(this.stream, { mimeType: this.mimeType });
    this.recorder = recorder;
    recorder.ondataavailable = (event) => {
      if (!event.data || event.data.size === 0) return;
      const seq = this.seq++;
      const blob = event.data;
      this.onPart?.(seq, false);
      this.chain = this.chain.then(async () => {
        await saveCapturePart({ recordingId: this.recordingId, seq, blob });
        try {
          await uploadStoredPart(this.recordingId, seq, blob, this.mediaType);
          this.onPart?.(seq, true);
        } catch (err) {
          this.uploadErrors++;
          this.onUploadError?.(err);
        }
      });
    };
    recorder.start(TIMESLICE_MS);
  }

  async stop(): Promise<void> {
    const recorder = this.recorder;
    if (recorder && recorder.state !== "inactive") {
      await new Promise<void>((resolve) => {
        recorder.addEventListener("stop", () => resolve(), { once: true });
        recorder.stop();
      });
    }
    this.stream?.getTracks().forEach((track) => track.stop());
    this.stream = null;
    this.recorder = null;
    this.stopped = true;
    await this.chain;
  }

  async flush(): Promise<void> {
    await this.chain;
  }

  async discard(): Promise<void> {
    if (this.recorder && this.recorder.state !== "inactive") {
      try {
        this.recorder.stop();
      } catch {
        // ignore
      }
    }
    this.stream?.getTracks().forEach((track) => track.stop());
    this.stream = null;
    this.recorder = null;
    this.stopped = true;
    await deleteCaptureParts(this.recordingId);
  }

  errorCount(): number {
    return this.uploadErrors;
  }

  isStopped(): boolean {
    return this.stopped;
  }
}

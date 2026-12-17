// Client-side exports of an EggyFlow recording. Everything needed is already in
// the detail response, so exporting costs no route and no server work.
import type { EggyFlowDetail, EggyFlowSegment } from "../../lib/api";

export type ExportFormat = "markdown" | "text" | "srt";

function clock(ms: number): string {
  const total = Math.max(0, Math.floor(ms / 1000));
  const h = Math.floor(total / 3600);
  const m = Math.floor((total % 3600) / 60);
  const s = total % 60;
  const mm = String(m).padStart(2, "0");
  const ss = String(s).padStart(2, "0");
  return h > 0 ? `${h}:${mm}:${ss}` : `${mm}:${ss}`;
}

function srtClock(ms: number): string {
  const v = Math.max(0, Math.floor(ms));
  const h = Math.floor(v / 3_600_000);
  const m = Math.floor((v % 3_600_000) / 60_000);
  const s = Math.floor((v % 60_000) / 1000);
  const milli = v % 1000;
  return `${String(h).padStart(2, "0")}:${String(m).padStart(2, "0")}:${String(s).padStart(2, "0")},${String(milli).padStart(3, "0")}`;
}

function line(seg: EggyFlowSegment): string {
  return `[${clock(seg.start_ms)}] ${seg.speaker ? `${seg.speaker}: ` : ""}${seg.text}`;
}

export function transcriptText(segments: EggyFlowSegment[]): string {
  return segments.map(line).join("\n");
}

export function transcriptSRT(segments: EggyFlowSegment[]): string {
  return segments
    .map((seg, i) => {
      const end = seg.end_ms > seg.start_ms ? seg.end_ms : seg.start_ms + 2000;
      return `${i + 1}\n${srtClock(seg.start_ms)} --> ${srtClock(end)}\n${seg.speaker ? `${seg.speaker}: ` : ""}${seg.text}\n`;
    })
    .join("\n");
}

export function recordingMarkdown(detail: EggyFlowDetail): string {
  const rec = detail.recording;
  const out: string[] = [`# ${rec.title}`, ""];
  const date = new Date(rec.created_at);
  if (!Number.isNaN(date.getTime())) out.push(`_Recorded ${date.toLocaleString()}_`, "");
  if (rec.context) out.push(`> ${rec.context.replace(/\n/g, "\n> ")}`, "");
  if (detail.summary?.body) out.push("## Notes", "", detail.summary.body.trim(), "");
  out.push("## Transcript", "");
  for (const seg of detail.segments) {
    out.push(`**[${clock(seg.start_ms)}]**${seg.speaker ? ` **${seg.speaker}:**` : ""} ${seg.text}`, "");
  }
  return out.join("\n");
}

export function fileStem(title: string): string {
  const stem = title.trim().replace(/[^\p{L}\p{N}]+/gu, "-").replace(/^-+|-+$/g, "").slice(0, 80);
  return stem || "recording";
}

export function downloadExport(detail: EggyFlowDetail, format: ExportFormat): void {
  const stem = fileStem(detail.recording.title);
  const [body, ext, type] =
    format === "markdown"
      ? [recordingMarkdown(detail), "md", "text/markdown"]
      : format === "srt"
        ? [transcriptSRT(detail.segments), "srt", "application/x-subrip"]
        : [transcriptText(detail.segments), "txt", "text/plain"];
  const url = URL.createObjectURL(new Blob([body], { type: `${type};charset=utf-8` }));
  const a = document.createElement("a");
  a.href = url;
  a.download = `${stem}.${ext}`;
  document.body.appendChild(a);
  a.click();
  a.remove();
  window.setTimeout(() => URL.revokeObjectURL(url), 1000);
}

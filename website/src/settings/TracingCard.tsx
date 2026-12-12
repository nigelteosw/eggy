import { SaveBar } from "../components/ui/save-bar";
import { useEffect, useState } from "react";
import { useConfigSection } from "./useConfigSection";
import { Input } from "../components/ui/input";
import { Label } from "../components/ui/label";
import { Switch } from "../components/ui/switch";
import { CardHeader } from "../components/ui/card-header";
import { ErrorBanner } from "../components/ui/error-banner";
import { FIELD_COMPACT, FIELD_LABEL } from "../components/ui/form";
import { buttonVariants } from "../components/ui/button";
import { SummaryRows } from "../components/ui/summary-rows";

const RETENTION_DAY_PRESETS = ["1", "3", "7", "30"];
const BYTES_PER_MB = 1024 * 1024;

function durationToDays(raw: string): string {
  const trimmed = raw.trim();
  if (!trimmed) return "";
  const hoursMatch = /^(\d+)h$/.exec(trimmed);
  if (hoursMatch) {
    const hours = Number(hoursMatch[1]);
    if (hours > 0 && hours % 24 === 0) return String(hours / 24);
  }
  return trimmed;
}

function daysToDuration(raw: string): string {
  const trimmed = raw.trim();
  if (!trimmed) return "";
  if (/^\d+$/.test(trimmed)) return `${Number(trimmed) * 24}h`;
  return trimmed;
}

function bytesToMB(raw: string): string {
  const trimmed = raw.trim();
  if (!trimmed) return "";
  const num = Number(trimmed);
  if (!Number.isFinite(num) || num <= 0) return trimmed;
  const mb = num / BYTES_PER_MB;
  return Number.isInteger(mb) ? String(mb) : String(Number(mb.toFixed(2)));
}

function mbToBytes(raw: string): string {
  const trimmed = raw.trim();
  if (!trimmed) return "";
  const num = Number(trimmed);
  if (!Number.isFinite(num) || num <= 0) return trimmed;
  return String(Math.round(num * BYTES_PER_MB));
}

export function TracingCard() {
  const { result, error, saving, save } = useConfigSection("tracing");
  const [enabled, setEnabled] = useState(true);
  const [keepTurns, setKeepTurns] = useState("");
  const [retention, setRetention] = useState("");
  const [maxBodyBytes, setMaxBodyBytes] = useState("");

  const headers = result?.table_headers ?? [];
  const row = result?.table_rows?.[0];
  useEffect(() => {
    if (!row) return;
    setEnabled(row[0] !== "off");
    setKeepTurns(row[1] ?? "");
    setRetention(durationToDays(row[2] ?? ""));
    setMaxBodyBytes(bytesToMB(row[3] ?? ""));
  }, [result]);

  async function handleSubmit(event: React.FormEvent) {
    event.preventDefault();
    await save({
      enabled: enabled ? "true" : "false",
      keep_turns: keepTurns,
      retention: daysToDuration(retention),
      max_body_bytes: mbToBytes(maxBodyBytes),
    });
  }

  async function handleRestoreDefaults() {
    setEnabled(true);
    setKeepTurns("");
    setRetention("");
    setMaxBodyBytes("");
    await save({ enabled: "true", keep_turns: "", retention: "", max_body_bytes: "" });
  }


  return (
    <div className="mb-2">
      <CardHeader title="Tracing" className="mb-3" description="Choose what the Traces dashboard records and how long it is retained." />

      {!row ? (
        <p className="rounded-control bg-neutral-100 px-4 py-6 text-center text-small text-neutral-700">Tracing is off.</p>
      ) : (
        <SummaryRows headers={headers} row={row} />
      )}

      <details className="rounded-control bg-neutral-100 px-4 open:pb-4">
        <summary className="cursor-pointer text-small font-medium">Configure tracing</summary>
        <form onSubmit={handleSubmit} className="mt-3 flex flex-col gap-4">
          <Switch checked={enabled} onCheckedChange={setEnabled} label={enabled ? "Recording turns" : "Not recording turns"} />
          <details>
            <summary className="cursor-pointer text-small text-neutral-700">Advanced options</summary>
            <div
              className={`mt-2.5 grid grid-cols-1 gap-2.5 transition-opacity sm:grid-cols-3 ${enabled ? "" : "pointer-events-none opacity-50"}`}
            >
              <div className="flex flex-col gap-1.5">
                <Label htmlFor="tracing-keep" className={FIELD_LABEL}>
                  Turns kept
                </Label>
                <Input id="tracing-keep" inputMode="numeric" placeholder="500" value={keepTurns} onChange={(e) => setKeepTurns(e.target.value)} className={FIELD_COMPACT} />
              </div>
              <div className="flex flex-col gap-1.5">
                <Label htmlFor="tracing-retention" className={FIELD_LABEL}>
                  Kept for (days)
                </Label>
                <Input id="tracing-retention" list="tracing-retention-presets" placeholder="7" value={retention} onChange={(e) => setRetention(e.target.value)} className={FIELD_COMPACT} />
                <datalist id="tracing-retention-presets">
                  {RETENTION_DAY_PRESETS.map((preset) => <option key={preset} value={preset} />)}
                </datalist>
              </div>
              <div className="flex flex-col gap-1.5">
                <Label htmlFor="tracing-max-body" className={FIELD_LABEL}>
                  Max body (MB)
                </Label>
                <Input id="tracing-max-body" inputMode="decimal" placeholder="1" value={maxBodyBytes} onChange={(e) => setMaxBodyBytes(e.target.value)} className={FIELD_COMPACT} />
              </div>
            </div>
            <p className="mt-2.5 text-caption text-neutral-700">Blank fields use defaults. The first limit reached drops the oldest traces.</p>
          </details>
          <div className="flex flex-wrap gap-2 pt-1">
            <button
              type="submit"
              disabled={saving}
              className={buttonVariants()}
            >
              {saving ? "Saving..." : "Save tracing"}
            </button>
            <button
              type="button"
              disabled={saving}
              onClick={handleRestoreDefaults}
              className={buttonVariants({ variant: "ghost" })}
            >
              Restore defaults
            </button>
          </div>
          <SaveBar label="Save tracing" />
        </form>
      </details>

      {result?.detail && <p className="mt-2 text-caption text-neutral-700">{result.detail}</p>}
      {error && (
        <ErrorBanner className="mt-3">
          {error}
        </ErrorBanner>
      )}
    </div>
  );
}

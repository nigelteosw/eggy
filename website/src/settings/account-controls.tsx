import { useState } from "react";
import { createDiscordLink, createTelegramPairing, unlinkDiscord, unlinkTelegram, type DiscordLink, type TelegramPairing } from "../lib/api";
import { cn, errorMessage } from "../lib/utils";
import { buttonVariants } from "../components/ui/button";
import { FIELD_COMPACT, FIELD_LABEL } from "../components/ui/form";
import { Input } from "../components/ui/input";
import { Label } from "../components/ui/label";
import { SaveBar } from "../components/ui/save-bar";

// Controls My account and People share. Each takes only what it reads, so
// neither page has to dress its data up as the other's.

export const ghostButtonClass =
  "min-h-10 whitespace-nowrap rounded-control px-4 text-small font-medium text-neutral-700 transition-colors hover:bg-neutral-200 disabled:pointer-events-none disabled:opacity-50";
export const textActionClass =
  "min-h-8 whitespace-nowrap rounded-control px-2.5 text-small text-foreground transition-colors hover:bg-neutral-100 disabled:pointer-events-none disabled:opacity-50";
export const panelClass = "rounded-control bg-neutral-100 p-4";

export function CopyButton({ text, label = "Copy invite" }: { text: string; label?: string }) {
  const [copied, setCopied] = useState(false);
  async function copy() {
    try {
      await navigator.clipboard.writeText(text);
      setCopied(true);
      setTimeout(() => setCopied(false), 2000);
    } catch {
      window.prompt("Copy this invite", text);
    }
  }
  return (
    <button type="button" onClick={copy} className={textActionClass}>
      {copied ? "Copied" : label}
    </button>
  );
}

// TelegramLinkControl links the signed-in person's own Telegram. Pairing is
// the only way a person links it themselves: a typed ID could claim someone
// else's chat, so only an admin may type one.
export function TelegramLinkControl({ linked, available, onError }: { linked: boolean; available: boolean; onError: (message: string) => void }) {
  const [pairing, setPairing] = useState<TelegramPairing | null>(null);
  const [busy, setBusy] = useState(false);
  async function link() {
    setBusy(true);
    try { setPairing(await createTelegramPairing()); }
    catch (err) { onError(errorMessage(err, "Could not start Telegram pairing")); }
    finally { setBusy(false); }
  }
  async function unlink() {
    setBusy(true);
    try { await unlinkTelegram(); setPairing(null); window.location.reload(); }
    catch (err) { onError(errorMessage(err, "Could not unlink Telegram")); }
    finally { setBusy(false); }
  }
  if (linked) {
    return (
      <button type="button" disabled={busy} onClick={unlink} className={textActionClass}>
        Unlink Telegram
      </button>
    );
  }
  if (pairing) {
    return (
      <div className="flex w-full flex-col gap-2 rounded-card bg-accent-100 p-3 text-small text-accent-900">
        <p className="font-medium">Finish in Telegram</p>
        <ol className="list-decimal pl-5">
          <li>Open the link below on the device where you use Telegram.</li>
          <li>Tap <strong>Start</strong> in the chat that opens.</li>
          <li>Come back here and click <strong>I&apos;ve done this</strong>.</li>
        </ol>
        <div className="flex flex-wrap items-center gap-2">
          <a href={pairing.url} target="_blank" rel="noreferrer" className={cn(buttonVariants(), "inline-flex items-center")}>
            Open Telegram
          </a>
          <CopyButton text={pairing.url} label="Copy link" />
          <button type="button" onClick={() => window.location.reload()} className={textActionClass}>
            I&apos;ve done this
          </button>
        </div>
        <p className="text-caption">
          Single-use, expires at {new Date(pairing.expires_at).toLocaleTimeString()}. Don&apos;t forward it: whoever opens it first claims your account&apos;s Telegram.
        </p>
      </div>
    );
  }
  return (
    <button
      type="button"
      disabled={!available || busy}
      onClick={link}
      title={available ? undefined : "Pairing is unavailable until Eggy can discover the bot username. Check Telegram credentials and restart."}
      className={textActionClass}
    >
      {busy ? "Creating link…" : "Link Telegram"}
    </button>
  );
}

// DiscordLinkControl links the signed-in person's own Discord. There is no
// deep link into a DM, so the person copies a single-use command and
// sends it to the bot; the token is the whole proof.
export function DiscordLinkControl({ linked, available, onError }: { linked: boolean; available: boolean; onError: (message: string) => void }) {
  const [link, setLink] = useState<DiscordLink | null>(null);
  const [busy, setBusy] = useState(false);
  async function start() {
    setBusy(true);
    try { setLink(await createDiscordLink()); }
    catch (err) { onError(errorMessage(err, "Could not start Discord linking")); }
    finally { setBusy(false); }
  }
  async function unlink() {
    setBusy(true);
    try { await unlinkDiscord(); setLink(null); window.location.reload(); }
    catch (err) { onError(errorMessage(err, "Could not unlink Discord")); }
    finally { setBusy(false); }
  }
  if (linked) {
    return (
      <button type="button" disabled={busy} onClick={unlink} className={textActionClass}>
        Unlink Discord
      </button>
    );
  }
  if (link) {
    return (
      <div className="flex w-full flex-col gap-2 rounded-card bg-accent-100 p-3 text-small text-accent-900">
        <p className="font-medium">Finish in Discord</p>
        <ol className="list-decimal pl-5">
          <li>Open a direct message with the Eggy bot.</li>
          <li>Send it the command below, exactly as shown.</li>
          <li>Come back here and click <strong>I&apos;ve done this</strong>.</li>
        </ol>
        <code className="break-all rounded-control bg-background px-2 py-1 text-caption">{link.command}</code>
        <div className="flex flex-wrap items-center gap-2">
          <CopyButton text={link.command} label="Copy command" />
          {link.dm_url && (
            <a href={link.dm_url} target="_blank" rel="noreferrer" className={cn(buttonVariants(), "inline-flex items-center")}>
              Open Discord
            </a>
          )}
          <button type="button" onClick={() => window.location.reload()} className={textActionClass}>
            I&apos;ve done this
          </button>
        </div>
        <p className="text-caption">
          Single-use, expires at {new Date(link.expires_at).toLocaleTimeString()}. Don&apos;t share it: whoever sends it first claims your account&apos;s Discord.
        </p>
      </div>
    );
  }
  return (
    <button
      type="button"
      disabled={!available || busy}
      onClick={start}
      title={available ? undefined : "Linking is unavailable until Discord is enabled and Eggy restarted."}
      className={textActionClass}
    >
      {busy ? "Creating token…" : "Link Discord"}
    </button>
  );
}

// PasswordForm sets a password. Your own change asks for the current one and
// keeps this device signed in; an admin setting someone else's needs no
// current password and signs them out everywhere. The fields are cleared on
// submit either way, so a password never lingers in a form.
export function PasswordForm({ self, title, saving, onSubmit, onCancel }: { self: boolean; title: string; saving: boolean; onSubmit: (password: string, current?: string) => Promise<boolean>; onCancel: () => void }) {
  const [password, setPassword] = useState("");
  const [current, setCurrent] = useState("");
  return (
    <form
      onSubmit={async (event) => {
        event.preventDefault();
        const next = password;
        const previous = current;
        setPassword("");
        setCurrent("");
        await onSubmit(next, self ? previous : undefined);
      }}
      className={cn(panelClass, "flex flex-col gap-3")}
      aria-label={title}
    >
      <p className="text-small font-medium">{title}</p>
      {self ? (
        <p className="text-caption text-neutral-700">Your other devices are signed out; you stay signed in here.</p>
      ) : (
        <p className="text-caption text-neutral-700">They are signed out everywhere and any unused Telegram sign-in link stops working. Hand the new password over yourself; it is never shown again.</p>
      )}
      {self && (
        <div className="flex flex-col gap-1.5">
          <Label htmlFor="current-password" className={FIELD_LABEL}>Current password</Label>
          <Input id="current-password" type="password" autoComplete="current-password" value={current} onChange={(e) => setCurrent(e.target.value)} required className={FIELD_COMPACT} />
        </div>
      )}
      <div className="flex flex-col gap-1.5">
        <Label htmlFor="new-password" className={FIELD_LABEL}>New password (at least 12 characters)</Label>
        <Input id="new-password" type="password" autoComplete="new-password" minLength={12} value={password} onChange={(e) => setPassword(e.target.value)} required className={FIELD_COMPACT} />
      </div>
      <div className="flex gap-2">
        <button type="submit" disabled={saving} className={buttonVariants()}>
          {saving ? "Saving..." : self ? "Change password" : "Set password"}
        </button>
        <button type="button" onClick={onCancel} className={ghostButtonClass}>
          Cancel
        </button>
      </div>
      <SaveBar label="Save" />
    </form>
  );
}

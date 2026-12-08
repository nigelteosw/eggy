import { SaveBar } from "../components/ui/save-bar";
import { useCallback, useEffect, useState } from "react";
import { SessionExpiredError, clearDiscordToken, getDiscord, setDiscord, type DiscordView } from "../lib/api";
import { Input } from "../components/ui/input";
import { Label } from "../components/ui/label";
import { Switch } from "../components/ui/switch";
import { CardHeader } from "../components/ui/card-header";
import { ErrorBanner } from "../components/ui/error-banner";
import { FIELD_COMPACT, FIELD_LABEL } from "../components/ui/form";
import { buttonVariants } from "../components/ui/button";
import { GROUP_DISCLOSURE, Group } from "../components/ui/group";
import { StatusLine, type StatusTone } from "../components/ui/status-line";
import { errorMessage } from "../lib/utils";

// The Discord card is where the bot is added: the token is pasted here and
// sealed on the server, never written to config.yaml or the deployment
// environment, so an owner can add a bot without touching the host. Each
// person then links their own Discord from the Accounts card.

export function describeDiscord(view: DiscordView): { tone: StatusTone; label: string; detail: string } {
  const token = !view.bot_token_set ? "No bot token yet" : view.bot_token_source === "environment" ? "Bot token from the environment" : "Bot token stored";
  const detail = [token, view.application_id ? `application ${view.application_id}` : ""].filter(Boolean).join(" · ");
  if (!view.enabled) return { tone: "off", label: "Off", detail };
  if (!view.running) return { tone: "waiting", label: "On, starts after a restart", detail };
  return { tone: "on", label: "Running", detail };
}

export function DiscordCard({ onSessionExpired }: { onSessionExpired: () => void }) {
  const [view, setView] = useState<DiscordView | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [notice, setNotice] = useState<string | null>(null);
  const [saving, setSaving] = useState(false);
  const [enabled, setEnabled] = useState(false);
  const [applicationId, setApplicationId] = useState("");
  const [botToken, setBotToken] = useState("");

  const load = useCallback(() => {
    getDiscord()
      .then((loaded) => {
        setView(loaded);
        setEnabled(loaded.enabled);
        setApplicationId(loaded.application_id);
      })
      .catch((err) => {
        if (err instanceof SessionExpiredError) return onSessionExpired();
        setError(errorMessage(err, "Failed to load"));
      });
  }, [onSessionExpired]);

  useEffect(() => {
    load();
  }, [load]);

  async function run(action: () => Promise<{ title?: string; detail?: string }>) {
    setSaving(true);
    setError(null);
    setNotice(null);
    try {
      const result = await action();
      setNotice([result.title, result.detail].filter(Boolean).join(" "));
      setBotToken("");
      load();
    } catch (err) {
      if (err instanceof SessionExpiredError) return onSessionExpired();
      setError(errorMessage(err, "Failed to save"));
    } finally {
      setSaving(false);
    }
  }

  return (
    <div className="mb-2">
      <CardHeader
        title="Discord"
        className="mb-3"
        description="Talk to Eggy in a private Discord DM. Add the bot here; each person links their own Discord from Settings → People."
      />

      <Group>
      {view && <StatusLine {...describeDiscord(view)} className="rounded-none bg-transparent" />}

      <details className={GROUP_DISCLOSURE}>
        <summary className="cursor-pointer text-small font-medium">Configure Discord</summary>
        <form
          onSubmit={(event) => {
            event.preventDefault();
            run(() => setDiscord({ enabled, application_id: applicationId, bot_token: botToken }));
          }}
          className="mt-3 flex flex-col gap-4"
        >
          <Switch checked={enabled} onCheckedChange={setEnabled} label={enabled ? "Discord on" : "Discord off"} />
          <div className="grid grid-cols-1 gap-2.5 sm:grid-cols-2">
            <div className="flex flex-col gap-1.5">
              <Label htmlFor="discord-token" className={FIELD_LABEL}>
                Bot token
              </Label>
              <Input
                id="discord-token"
                type="password"
                autoComplete="off"
                placeholder={view?.bot_token_set ? "Set — paste to replace" : "Paste the bot token"}
                value={botToken}
                onChange={(e) => setBotToken(e.target.value)}
                className={FIELD_COMPACT}
              />
            </div>
            <div className="flex flex-col gap-1.5">
              <Label htmlFor="discord-application" className={FIELD_LABEL}>
                Application ID (optional)
              </Label>
              <Input id="discord-application" inputMode="numeric" placeholder="From the Developer Portal" value={applicationId} onChange={(e) => setApplicationId(e.target.value)} className={FIELD_COMPACT} />
            </div>
          </div>
          <p className="text-caption text-neutral-700">
            Create a bot in the Discord Developer Portal, copy its token, and invite it to any server you share with it (DMs need no
            server permissions). The token is stored encrypted on the server and never shown again. Message content intent is not required.
          </p>
          <div className="flex flex-wrap gap-2 pt-1">
            <button type="submit" disabled={saving} className={buttonVariants()}>
              {saving ? "Saving..." : "Save Discord"}
            </button>
            {view?.bot_token_source === "stored" && (
              <button type="button" disabled={saving} onClick={() => run(clearDiscordToken)} className={buttonVariants({ variant: "ghost" })}>
                Remove stored token
              </button>
            )}
          </div>
          <SaveBar label="Save Discord" />
        </form>
      </details>
      </Group>

      {notice && <p className="mt-2 text-caption text-neutral-700">{notice}</p>}
      {error && <ErrorBanner className="mt-3">{error}</ErrorBanner>}
    </div>
  );
}

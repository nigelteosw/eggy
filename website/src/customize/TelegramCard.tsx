import { useCallback, useEffect, useState } from "react";
import { getAccounts, setTelegramEnabled, type AccountsView } from "../lib/api";
import { StatusLine } from "../components/ui/status-line";
import { ghostButtonClass } from "../settings/account-controls";
import { CardHeader } from "../components/ui/card-header";
import { ErrorBanner } from "../components/ui/error-banner";
import { errorMessage } from "../lib/utils";

// Telegram as a channel: whether this Eggy answers there at all. Linking a
// person's own Telegram stays in their My account, because it binds one
// sender to one account.
export function TelegramCard() {
  const [view, setView] = useState<AccountsView | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [notice, setNotice] = useState<string | null>(null);

  const load = useCallback(() => {
    getAccounts()
      .then(setView)
      .catch((err) => setError(errorMessage(err, "Could not load Telegram")));
  }, []);

  useEffect(() => {
    load();
  }, [load]);

  return (
    <div className="flex flex-col gap-3">
      <CardHeader
        title="Telegram"
        description="Talk to Eggy from Telegram. Once it's on, each person links their own Telegram from Settings → My account with a single-use link; nobody can link on someone else's behalf."
      />
      {view && (
        <TelegramEnableControl
          enabled={view.telegram_enabled}
          detail={
            view.telegram_enabled && !view.telegram_pairing_available
              ? "Linking is unavailable until Eggy can discover the bot's username. Check the Telegram credentials and restart."
              : undefined
          }
          onChanged={(message) => {
            setNotice(message);
            load();
          }}
          onError={setError}
        />
      )}
      {notice && <p className="text-caption text-neutral-700">{notice}</p>}
      {error && <ErrorBanner>{error}</ErrorBanner>}
    </div>
  );
}

export function TelegramEnableControl({
  enabled,
  detail,
  onChanged,
  onError,
}: {
  enabled: boolean;
  detail?: string;
  onChanged: (message: string) => void;
  onError: (message: string) => void;
}) {
  const [busy, setBusy] = useState(false);
  async function toggle() {
    setBusy(true);
    try {
      await setTelegramEnabled(!enabled);
      onChanged(enabled ? "Telegram disabled. Restart Eggy to apply." : "Telegram enabled. Restart Eggy to apply, then each person links their own Telegram from Settings → My account.");
    } catch (err) {
      onError(errorMessage(err, "Could not change Telegram enablement"));
    } finally {
      setBusy(false);
    }
  }
  return (
    <StatusLine
      tone={enabled ? "on" : "off"}
      label={enabled ? "On" : "Off"}
      detail={detail}
      action={
        <button type="button" disabled={busy} onClick={toggle} className={ghostButtonClass}>
          {busy ? "Saving…" : enabled ? "Turn off" : "Turn on"}
        </button>
      }
    />
  );
}

import { useCallback, useEffect, useState } from "react";
import { listMySessions, revokeMyOtherSessions, revokeMySession, type MySession } from "../lib/api";
import { deviceLabel, signInMethodLabel } from "../lib/device";
import { timeAgo } from "../lib/time";
import { errorMessage } from "../lib/utils";
import { Button } from "../components/ui/button";
import { CardHeader } from "../components/ui/card-header";
import { ErrorBanner } from "../components/ui/error-banner";
import { Group, GroupRow } from "../components/ui/group";
import { SkeletonRows } from "../components/ui/skeleton";

// DevicesCard is where the signed-in person sees every place they are signed
// in, and ends any of them. Sessions last a month of disuse, so a lost phone
// or a borrowed laptop is ended here rather than by waiting it out.
export function DevicesCard() {
  const [sessions, setSessions] = useState<MySession[] | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);

  const load = useCallback(() => {
    listMySessions()
      .then((result) => setSessions(result.sessions))
      .catch((err) => setError(errorMessage(err, "Could not load where you're signed in")));
  }, []);

  useEffect(load, [load]);

  async function run(action: () => Promise<unknown>, failure: string) {
    setBusy(true);
    setError(null);
    try {
      await action();
      load();
    } catch (err) {
      setError(errorMessage(err, failure));
    } finally {
      setBusy(false);
    }
  }

  const others = (sessions ?? []).filter((session) => !session.current);
  const now = Date.now();
  return (
    <div className="flex flex-col gap-5">
      <CardHeader
        title="Where you're signed in"
        description="You stay signed in on a device until you haven't used Eggy there for 30 days. Sign out anywhere you don't recognise or no longer use."
      />
      {error && <ErrorBanner>{error}</ErrorBanner>}
      {sessions === null ? (
        <SkeletonRows />
      ) : (
        <Group label="Signed-in devices">
          {sessions.map((session) => (
            <GroupRow key={session.id}>
              <div className="flex min-w-0 flex-1 flex-col">
                <span className="truncate text-small font-medium">
                  {deviceLabel(session.user_agent)}
                  {session.current && <span className="ml-2 text-caption font-normal text-neutral-700">This device</span>}
                </span>
                <span className="text-caption text-neutral-700">
                  {signInMethodLabel(session.method)} {timeAgo(session.signed_in_at, now)} · last used {timeAgo(session.last_used_at, now)}
                </span>
              </div>
              {!session.current && (
                <Button variant="ghost" size="sm" disabled={busy} onClick={() => run(() => revokeMySession(session.id), "Could not sign that device out")}>
                  Sign out
                </Button>
              )}
            </GroupRow>
          ))}
        </Group>
      )}
      {others.length > 0 && (
        <div>
          <Button variant="outline" disabled={busy} onClick={() => run(revokeMyOtherSessions, "Could not sign your other devices out")}>
            Sign out other devices
          </Button>
        </div>
      )}
    </div>
  );
}

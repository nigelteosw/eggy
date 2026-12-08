import { SaveBar } from "../components/ui/save-bar";
import { useEffect, useState } from "react";
import { RequestError, SessionExpiredError, deleteAgentPAT, getAgentPAT, setAgentPAT, type AgentPAT } from "../lib/api";
import { ErrorBanner } from "../components/ui/error-banner";
import { FIELD, FIELD_LABEL } from "../components/ui/form";
import { buttonVariants } from "../components/ui/button";
import { Input } from "../components/ui/input";

// The presentational half. The token field is never prefilled: a saved value
// does not come back to the browser, so an empty box is the only honest state.
export function GitHubTokenView({
  status,
  draft,
  saving,
  error,
  onDraftChange,
  onSave,
  onDisconnect,
}: {
  status: AgentPAT;
  draft: string;
  saving: boolean;
  error: string | null;
  onDraftChange: (token: string) => void;
  onSave: () => void;
  onDisconnect: () => void;
}) {
  const access = Object.entries(status.repositories ?? {})
    .map(([name, push]) => `${name}: ${push ? "push access" : "no push access"}`)
    .join(", ");
  return (
    <section className="flex flex-col gap-3 rounded-control bg-neutral-100 p-4">
      <h3 className="text-small font-medium text-foreground">GitHub token for Agent Runner</h3>
      <p className={FIELD_LABEL}>
        A fine-grained token with Contents and Pull requests read and write, for the repositories you allow. Only you see it.
      </p>
      {status.connected ? (
        <p className="text-small text-neutral-700" role="status">
          Connected as {status.login}. {access}
        </p>
      ) : (
        <p className="text-small text-neutral-700" role="status">
          Not connected.
        </p>
      )}
      <form
        onSubmit={(event) => {
          event.preventDefault();
          onSave();
        }}
        className="flex flex-col gap-2"
      >
        <label className="flex flex-col gap-1.5 text-caption text-neutral-700">
          {status.connected ? "Replace token" : "Token"}
          <Input
            className={FIELD}
            type="password"
            autoComplete="off"
            value={draft}
            onChange={(event) => onDraftChange(event.target.value)}
            aria-label="GitHub token"
          />
        </label>
        <div className="flex gap-2">
          <button type="submit" disabled={saving || draft.trim() === ""} className={buttonVariants()}>
            {saving ? "Verifying..." : "Save token"}
          </button>
          {status.connected && (
            <button type="button" disabled={saving} onClick={onDisconnect} className={buttonVariants({ variant: "ghost" })}>
              Disconnect
            </button>
          )}
        </div>
        <SaveBar label="Save token" />
      </form>
      {error && <ErrorBanner>{error}</ErrorBanner>}
    </section>
  );
}

// GitHubTokenField is rendered only when the runner is on. When it is off the
// token route does not exist, and the field renders nothing at all.
export function GitHubTokenField({ onSessionExpired }: { onSessionExpired: () => void }) {
  const [status, setStatus] = useState<AgentPAT | null>(null);
  const [absent, setAbsent] = useState(false);
  const [loadError, setLoadError] = useState<string | null>(null);
  const [draft, setDraft] = useState("");
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState<string | null>(null);

  useEffect(() => {
    getAgentPAT()
      .then(setStatus)
      .catch((err) => {
        if (err instanceof SessionExpiredError) {
          onSessionExpired();
        } else if (err instanceof RequestError && err.status === 404) {
          // The runner is off, so there is no token route to read.
          setAbsent(true);
        } else {
          // Shown, not hidden: a failed load is not the same as no token.
          setLoadError(err instanceof Error ? err.message : "Could not load the GitHub token");
        }
      });
  }, [onSessionExpired]);

  async function run(action: () => Promise<AgentPAT>) {
    setSaving(true);
    setError(null);
    try {
      setStatus(await action());
      setDraft("");
    } catch (err) {
      if (err instanceof SessionExpiredError) {
        onSessionExpired();
      } else {
        setError(err instanceof Error ? err.message : "Could not save the token");
      }
    } finally {
      setSaving(false);
    }
  }

  if (loadError) {
    return <ErrorBanner>{loadError}</ErrorBanner>;
  }
  if (absent || !status) {
    return null;
  }
  return (
    <GitHubTokenView
      status={status}
      draft={draft}
      saving={saving}
      error={error}
      onDraftChange={setDraft}
      onSave={() => run(() => setAgentPAT(draft.trim()))}
      onDisconnect={() => run(() => deleteAgentPAT())}
    />
  );
}

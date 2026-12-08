import { useEffect, useState } from "react";
import { changeMyPassword, checkSession, getMyProfile, RequestError, setMyProfile, type AccountRow, type MyProfile } from "../lib/api";
import { errorMessage } from "../lib/utils";
import { buttonVariants } from "../components/ui/button";
import { CardHeader } from "../components/ui/card-header";
import { ErrorBanner } from "../components/ui/error-banner";
import { FIELD_COMPACT, FIELD_LABEL } from "../components/ui/form";
import { Input } from "../components/ui/input";
import { Label } from "../components/ui/label";
import { SaveBar } from "../components/ui/save-bar";
import { SkeletonRows } from "../components/ui/skeleton";
import { DevicesCard } from "./DevicesCard";
import { DiscordLinkControl, PasswordForm, TelegramLinkControl } from "./AccountsCard";

// MyAccountCard is everything a person changes about themselves, whoever they
// are: profile, password, the chats linked to them, and where they are signed
// in. Every route behind it takes the account from the session, so nothing here
// names one.

export function MyAccountCard() {
  const [profile, setProfile] = useState<MyProfile | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [version, setVersion] = useState(0);

  useEffect(() => {
    getMyProfile()
      .then(setProfile)
      .catch((err) => setError(errorMessage(err, "Could not load your account")));
  }, [version]);

  return (
    <div className="flex flex-col gap-10">
      {error && <ErrorBanner>{error}</ErrorBanner>}
      {profile ? <MyAccountView profile={profile} onSaved={() => setVersion((value) => value + 1)} /> : !error && <SkeletonRows />}
    </div>
  );
}

// MyAccountView draws the sections for a profile it was handed, so what it
// shows can be read without a server.
export function MyAccountView({ profile, onSaved }: { profile: MyProfile; onSaved: () => void }) {
  return (
    <>
      <ProfileForm key={`${profile.name}|${profile.username}|${profile.email}`} profile={profile} onSaved={onSaved} />
      <PasswordBlock profile={profile} />
      <ChatLinks profile={profile} />
      <DevicesCard />
    </>
  );
}

function ProfileForm({ profile, onSaved }: { profile: MyProfile; onSaved: () => void }) {
  const [name, setName] = useState(profile.name);
  const [username, setUsername] = useState(profile.username);
  const [email, setEmail] = useState(profile.email);
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [field, setField] = useState<string | null>(null);

  async function save(event: React.FormEvent) {
    event.preventDefault();
    setSaving(true);
    setError(null);
    setField(null);
    try {
      await setMyProfile({ name, username, email });
      await checkSession();
      onSaved();
    } catch (err) {
      setError(errorMessage(err, "Could not save your profile"));
      if (err instanceof RequestError && typeof err.body.field === "string") setField(err.body.field);
    } finally {
      setSaving(false);
    }
  }

  return (
    <form onSubmit={save} className="flex flex-col gap-5" aria-label="Profile">
      <CardHeader title="Profile" description="How you appear to Eggy and how you sign in." />
      {error && field === null && <ErrorBanner>{error}</ErrorBanner>}
      <div className="flex flex-col gap-1.5">
        <Label htmlFor="my-name" className={FIELD_LABEL}>Name</Label>
        <Input id="my-name" value={name} onChange={(event) => setName(event.target.value)} className={FIELD_COMPACT} />
      </div>
      <div className="flex flex-col gap-1.5">
        <Label htmlFor="my-username" className={FIELD_LABEL}>Username</Label>
        <Input id="my-username" autoComplete="username" value={username} onChange={(event) => setUsername(event.target.value)} required className={FIELD_COMPACT} />
        {field === "username" && error && <p className="text-caption text-tomato">{error}</p>}
        {username !== profile.username && <p className="text-caption text-neutral-700">You&apos;ll sign in with the new username. You stay signed in here.</p>}
      </div>
      <div className="flex flex-col gap-1.5">
        <Label htmlFor="my-email" className={FIELD_LABEL}>Email</Label>
        <Input id="my-email" type="email" autoComplete="email" value={email} onChange={(event) => setEmail(event.target.value)} required className={FIELD_COMPACT} />
        {field === "email" && error && <p className="text-caption text-tomato">{error}</p>}
      </div>
      <div>
        <button type="submit" disabled={saving} className={buttonVariants()}>
          {saving ? "Saving..." : "Save"}
        </button>
      </div>
      <SaveBar label="Save" />
    </form>
  );
}

// The password forms were written for a row of the People list; a person's own
// row is all they need, and it carries nothing a password form reads but self.
function selfRow(profile: MyProfile): AccountRow {
  return {
    id: profile.username,
    name: profile.name,
    telegram_user_id: profile.telegram_user_id,
    discord_user_id: profile.discord_user_id,
    password_state: profile.owner ? "environment" : "set",
    web_link_available: false,
    signed_in: true,
    self: true,
  };
}

function PasswordBlock({ profile }: { profile: MyProfile }) {
  const [open, setOpen] = useState(false);
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [done, setDone] = useState(false);

  if (profile.owner) {
    return (
      <div className="flex flex-col gap-3">
        <CardHeader title="Password" description="You sign in with the password in the deployment environment (EGGY_UI_PASSWORD). Change it there and restart Eggy." />
      </div>
    );
  }
  return (
    <div className="flex flex-col gap-3">
      <CardHeader title="Password" description="Your other devices are signed out when you change it; this one stays signed in." />
      {error && <ErrorBanner>{error}</ErrorBanner>}
      {done && <p className="text-small text-neutral-700">Password changed.</p>}
      {open ? (
        <PasswordForm
          account={selfRow(profile)}
          saving={saving}
          onCancel={() => setOpen(false)}
          onSubmit={async (password, current) => {
            setSaving(true);
            setError(null);
            try {
              await changeMyPassword(current ?? "", password);
              // This device got a fresh session, and with it a new CSRF token.
              await checkSession();
              setOpen(false);
              setDone(true);
              return true;
            } catch (err) {
              setError(errorMessage(err, "Could not change your password"));
              return false;
            } finally {
              setSaving(false);
            }
          }}
        />
      ) : (
        <div>
          <button type="button" onClick={() => { setDone(false); setOpen(true); }} className={buttonVariants({ variant: "outline" })}>
            Change password
          </button>
        </div>
      )}
    </div>
  );
}

function ChatLinks({ profile }: { profile: MyProfile }) {
  const [error, setError] = useState<string | null>(null);
  const row = selfRow(profile);
  if (!profile.telegram_enabled && !profile.discord_enabled) return null;
  return (
    <div className="flex flex-col gap-3">
      <CardHeader title="Telegram and Discord" description="Link a chat so Eggy knows it is you there." />
      {error && <ErrorBanner>{error}</ErrorBanner>}
      {profile.telegram_enabled && (
        <div className="flex flex-col items-start gap-1">
          <p className="text-small">{profile.telegram_user_id ? `Telegram is linked (${profile.telegram_user_id}).` : "Telegram is not linked."}</p>
          <TelegramLinkControl account={row} available={profile.telegram_pairing_available === true} onError={setError} />
        </div>
      )}
      {profile.discord_enabled && (
        <div className="flex flex-col items-start gap-1">
          <p className="text-small">{profile.discord_user_id ? "Discord is linked." : "Discord is not linked."}</p>
          <DiscordLinkControl account={row} available={profile.discord_linking_available === true} onError={setError} />
        </div>
      )}
    </div>
  );
}

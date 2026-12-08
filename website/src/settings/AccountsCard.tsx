import { Select } from "../components/ui/select";
import { SaveBar } from "../components/ui/save-bar";
import { useCallback, useEffect, useState } from "react";
import {
  AccountInput,
  AccountRow,
  AccountsView,
  PendingAccountError,
  RequestError,
  addAccount,
  convertToAccounts,
  editAccount,
  getAccounts,
  getAgent,
  removeAccount,
  revokeAccountSessions,
  setAccountPassword,
  type PersonInput,
  type Role,
} from "../lib/api";
import { displayName, generatePassword, rowStatus, suggestUsername } from "../lib/people";
import { Input } from "../components/ui/input";
import { Label } from "../components/ui/label";
import { cn, errorMessage } from "../lib/utils";
import { CardHeader } from "../components/ui/card-header";
import { ErrorBanner } from "../components/ui/error-banner";
import { FIELD_COMPACT, FIELD_LABEL } from "../components/ui/form";
import { Button, buttonVariants } from "../components/ui/button";
import { ChevronRightIcon } from "../components/ui/icons";
import { CopyButton, PasswordForm, ghostButtonClass, panelClass, textActionClass } from "./account-controls";

// The People page is an admin's view of everyone on this Eggy: who is here and
// whether they're set up, adding someone and getting them in, fixing their
// access, and deciding who else may run Eggy. Writes are config mutations on
// the server; passwords go to the credential store and never come back. Your
// own details are changed in My account, so your row goes there.

const destructiveButtonClass =
  "min-h-10 whitespace-nowrap rounded-control bg-tomato-soft px-4 text-small font-semibold text-tomato transition-opacity hover:opacity-90 disabled:pointer-events-none disabled:opacity-50";

const ROLES: { value: Role; label: string; hint: string }[] = [
  { value: "user", label: "User", hint: "Uses Eggy. Can't change Eggy's setup or manage people." },
  { value: "admin", label: "Admin", hint: "Can change Eggy's setup and manage people." },
];

const BANNER_KEY = "eggy.people.roles-banner-dismissed";

// inviteText is what an admin sends the person they added. It names every
// step between "added" and "chatting", so nobody reconstructs the flow from
// the docs. The password is never in it: it goes over some other way.
export function inviteText(row: Pick<AccountRow, "username">, telegramEnabled: boolean, origin: string): string {
  const lines = [
    `You've been added to Eggy as "${row.username}".`,
    `1. Open ${origin} and sign in with the username "${row.username}" and the password you were given.`,
  ];
  if (telegramEnabled) {
    lines.push('2. In Settings → My account, click "Link Telegram", open the link, and tap Start in Telegram.');
    lines.push("After that you can message Eggy on Telegram or in the web panel, and send /web there for a one-tap sign-in link.");
  } else {
    lines.push("After that you can message Eggy in the web panel.");
  }
  return lines.join("\n");
}

function origin(): string {
  return typeof window === "undefined" ? "" : window.location.origin;
}

function Avatar({ row }: { row: AccountRow }) {
  return (
    <span
      aria-hidden
      className={cn(
        "flex h-9 w-9 shrink-0 items-center justify-center rounded-control text-small font-semibold",
        row.self ? "bg-accent-100 text-accent-900" : "bg-neutral-200 text-neutral-700",
      )}
    >
      {(displayName(row)[0] ?? "?").toUpperCase()}
    </span>
  );
}

function roleTag(row: AccountRow): string {
  if (row.owner) return "Owner";
  return row.role === "admin" ? "Admin" : "User";
}

// PeopleList is one row per person; the row is the button. Opening your own
// row goes to My account, so there is one way to edit yourself.
export function PeopleList({
  rows,
  openId,
  telegramEnabled,
  onOpen,
  onOpenSelf,
}: {
  rows: AccountRow[];
  openId: string | null;
  telegramEnabled: boolean;
  onOpen: (row: AccountRow) => void;
  onOpenSelf?: () => void;
}) {
  return (
    <ul className="flex flex-col overflow-hidden rounded-control bg-neutral-100" aria-label="People">
      {rows.map((row) => (
        <li key={row.id} className="shadow-[inset_0_1px_0_var(--hairline)] first:shadow-none">
          <button
            type="button"
            onClick={() => (row.self ? onOpenSelf?.() : onOpen(row))}
            aria-expanded={row.self ? undefined : openId === row.id}
            aria-label={row.self ? `Your account (${displayName(row)})` : `Open ${displayName(row)}`}
            className="flex min-h-[60px] w-full items-center gap-3 px-4 py-2.5 text-left transition-colors hover:bg-neutral-200/60"
          >
            <Avatar row={row} />
            <span className="min-w-0 flex-1">
              <span className="block truncate text-small font-medium">
                {displayName(row)}
                {row.self && <span className="ml-1 font-normal text-neutral-700">(you)</span>}
              </span>
              <span className="block truncate text-caption text-neutral-700">
                @{row.username} · {row.email || "No email"}
              </span>
            </span>
            <span className="hidden text-caption text-neutral-700 sm:block">{rowStatus(row)}</span>
            {telegramEnabled && row.telegram_user_id ? (
              <span className="text-caption text-neutral-700" title="Telegram linked">TG</span>
            ) : null}
            <span className="rounded-full bg-neutral-200/80 px-2 py-0.5 text-caption text-neutral-700">{roleTag(row)}</span>
            <ChevronRightIcon aria-hidden className={cn("h-4 w-4 shrink-0 text-neutral-700 transition-transform", openId === row.id && "rotate-90")} />
          </button>
        </li>
      ))}
    </ul>
  );
}

// fieldError reads which field a refusal names, so a form can say it in place.
function fieldError(err: unknown): string | null {
  return err instanceof RequestError && typeof err.body.field === "string" ? err.body.field : null;
}

// ProfileFields is the profile an admin sets, for someone new or someone
// already here. The pinned model is offered for users only: an admin's model is
// their own.
function ProfileFields({
  value,
  onChange,
  models,
  errorField,
  error,
  idPrefix,
  usernameEdited,
}: {
  value: PersonInput;
  onChange: (next: PersonInput) => void;
  models: string[];
  errorField: string | null;
  error: string | null;
  idPrefix: string;
  usernameEdited?: (edited: boolean) => void;
}) {
  const set = (patch: Partial<PersonInput>) => onChange({ ...value, ...patch });
  return (
    <div className="grid gap-3 sm:grid-cols-2">
      <div className="flex flex-col gap-1.5">
        <Label htmlFor={`${idPrefix}-name`} className={FIELD_LABEL}>Name</Label>
        <Input id={`${idPrefix}-name`} value={value.name} onChange={(e) => set({ name: e.target.value })} maxLength={60} required className={FIELD_COMPACT} />
      </div>
      <div className="flex flex-col gap-1.5">
        <Label htmlFor={`${idPrefix}-username`} className={FIELD_LABEL}>Username</Label>
        <Input
          id={`${idPrefix}-username`}
          value={value.username}
          onChange={(e) => {
            usernameEdited?.(true);
            set({ username: e.target.value });
          }}
          autoCapitalize="none"
          required
          className={FIELD_COMPACT}
        />
        {errorField === "username" && error && <p className="text-caption text-tomato">{error}</p>}
      </div>
      <div className="flex flex-col gap-1.5">
        <Label htmlFor={`${idPrefix}-email`} className={FIELD_LABEL}>Email</Label>
        <Input id={`${idPrefix}-email`} type="email" value={value.email} onChange={(e) => set({ email: e.target.value })} required className={FIELD_COMPACT} />
        {errorField === "email" && error && <p className="text-caption text-tomato">{error}</p>}
      </div>
      <div className="flex flex-col gap-1.5">
        <Label htmlFor={`${idPrefix}-telegram`} className={FIELD_LABEL}>Telegram user ID (optional)</Label>
        <Input
          id={`${idPrefix}-telegram`}
          inputMode="numeric"
          value={value.telegram_user_id ? String(value.telegram_user_id) : ""}
          onChange={(e) => set({ telegram_user_id: e.target.value.trim() === "" ? 0 : Number(e.target.value) })}
          placeholder="numeric, never a username"
          className={FIELD_COMPACT}
        />
        <p className="text-caption text-neutral-700">Or they can link Telegram themselves after signing in.</p>
      </div>
      <fieldset className="flex flex-col gap-1.5 sm:col-span-2">
        <legend className={cn(FIELD_LABEL, "pb-1.5")}>Role</legend>
        {ROLES.map((role) => (
          <label key={role.value} className="flex min-h-10 items-start gap-2 text-small">
            <input
              type="radio"
              name={`${idPrefix}-role`}
              value={role.value}
              checked={value.role === role.value}
              onChange={() => set({ role: role.value, ...(role.value === "admin" ? { model: "" } : {}) })}
              className="mt-1 h-4 w-4 accent-primary"
            />
            <span>
              <span className="font-medium">{role.label}</span>
              <span className="block text-caption text-neutral-700">{role.hint}</span>
            </span>
          </label>
        ))}
      </fieldset>
      {value.role === "user" && models.length > 0 && (
        <div className="flex flex-col gap-1.5">
          <Label htmlFor={`${idPrefix}-model`} className={FIELD_LABEL}>Model</Label>
          <Select id={`${idPrefix}-model`} value={value.model ?? ""} onChange={(e) => set({ model: e.target.value })}>
            <option value="">Their choice</option>
            {models.map((alias) => (
              <option key={alias} value={alias}>{alias}</option>
            ))}
          </Select>
        </div>
      )}
    </div>
  );
}

function inputFrom(row: AccountRow): PersonInput {
  return {
    name: row.name ?? "",
    username: row.username,
    email: row.email ?? "",
    role: row.role,
    telegram_user_id: row.telegram_user_id ?? 0,
    model: row.model ?? "",
  };
}

// PersonDetail is one person, opened under their row: profile, signing in,
// the invite, and removal, in the order an admin reaches for them.
export function PersonDetail({
  row,
  models,
  telegramEnabled,
  inviteFirst,
  onChanged,
}: {
  row: AccountRow;
  models: string[];
  telegramEnabled: boolean;
  inviteFirst?: boolean;
  onChanged: (notice: string | null, closed?: boolean) => void;
}) {
  const [value, setValue] = useState<PersonInput>(() => inputFrom(row));
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [errorField, setErrorField] = useState<string | null>(null);
  const [settingPassword, setSettingPassword] = useState(false);
  const [confirming, setConfirming] = useState<"signout" | "remove" | null>(null);
  const name = displayName(row);

  async function act(action: () => Promise<{ title?: string; detail?: string }>, closed = false): Promise<boolean> {
    setSaving(true);
    setError(null);
    setErrorField(null);
    try {
      const result = await action();
      onChanged([result.title, result.detail].filter(Boolean).join(" ") || null, closed);
      return true;
    } catch (err) {
      setError(errorMessage(err, "Request failed"));
      setErrorField(fieldError(err));
      return false;
    } finally {
      setSaving(false);
    }
  }

  if (row.owner) {
    return (
      <div className={cn(panelClass, "flex flex-col gap-3")} aria-label={name}>
        <p className="text-small">The owner&apos;s sign-in is set in the deployment environment.</p>
      </div>
    );
  }

  const invite = (
    <section className="flex flex-col gap-2" aria-label="Invite">
      <p className="text-small font-medium">Invite</p>
      <pre className="whitespace-pre-wrap rounded-control bg-background p-3 text-caption">{inviteText(row, telegramEnabled, origin())}</pre>
      <p className="text-caption text-neutral-700">Send their password separately; it is never in the invite.</p>
      <div>
        <CopyButton text={inviteText(row, telegramEnabled, origin())} />
      </div>
    </section>
  );

  const roleChanged = value.role !== row.role;
  return (
    <div className={cn(panelClass, "flex flex-col gap-6")} aria-label={name}>
      {inviteFirst && invite}
      <form
        onSubmit={(event) => {
          event.preventDefault();
          const patch: PersonInput = { ...value };
          if ((value.model ?? "") === (row.model ?? "")) delete patch.model;
          act(() => editAccount(row.id, patch));
        }}
        className="flex flex-col gap-3"
        aria-label={`${name}'s profile`}
      >
        <p className="text-small font-medium">Profile</p>
        {error && errorField === null && <ErrorBanner>{error}</ErrorBanner>}
        <ProfileFields value={value} onChange={setValue} models={models} errorField={errorField} error={error} idPrefix={`person-${row.id}`} />
        {roleChanged && <p className="text-caption text-neutral-700">They&apos;ll be signed out and sign in again with the new role.</p>}
        <div>
          <button type="submit" disabled={saving} className={buttonVariants()}>
            {saving ? "Saving..." : "Save"}
          </button>
        </div>
      </form>

      <section className="flex flex-col gap-2" aria-label="Signing in">
        <p className="text-small font-medium">Signing in</p>
        {settingPassword ? (
          <PasswordForm
            self={false}
            title={row.password_state === "pending" ? `Set a password for ${name}` : `Set a new password for ${name}`}
            saving={saving}
            onCancel={() => setSettingPassword(false)}
            onSubmit={async (password) => {
              const ok = await act(() => setAccountPassword(row.id, password));
              if (ok) setSettingPassword(false);
              return ok;
            }}
          />
        ) : confirming === "signout" ? (
          <Confirm
            label={`Sign ${name} out everywhere`}
            message={<>Sign <strong>{name}</strong> out everywhere? Any unused Telegram sign-in link stops working too. Their password does not change.</>}
            action="Sign out everywhere"
            onConfirm={async () => {
              if (await act(() => revokeAccountSessions(row.id))) setConfirming(null);
            }}
            onCancel={() => setConfirming(null)}
          />
        ) : (
          <div className="flex flex-wrap gap-2">
            <button type="button" onClick={() => setSettingPassword(true)} className={buttonVariants({ variant: "outline" })}>
              {row.password_state === "pending" ? "Set a password" : "Set a new password"}
            </button>
            <button type="button" onClick={() => setConfirming("signout")} className={buttonVariants({ variant: "outline" })}>
              Sign out everywhere
            </button>
          </div>
        )}
        <p className="text-caption text-neutral-700">Set a new password when they forgot theirs. Sign out everywhere for a lost or shared device.</p>
      </section>

      {!inviteFirst && invite}

      <section className="flex flex-col gap-2 pt-4 shadow-[inset_0_1px_0_var(--hairline)]" aria-label="Remove">
        {confirming === "remove" ? (
          <Confirm
            label={`Remove ${name}`}
            message={
              <>
                {name} can no longer sign in. Their conversations and memory are kept but nobody can see them, and their username
                can&apos;t be given to anyone else.
              </>
            }
            action="Remove from Eggy"
            onConfirm={async () => {
              if (await act(() => removeAccount(row.id), true)) setConfirming(null);
            }}
            onCancel={() => setConfirming(null)}
          />
        ) : (
          <div>
            <button type="button" onClick={() => setConfirming("remove")} className={destructiveButtonClass}>
              Remove from Eggy
            </button>
          </div>
        )}
      </section>
    </div>
  );
}

function Confirm({ label, message, action, onConfirm, onCancel }: { label: string; message: React.ReactNode; action: string; onConfirm: () => void; onCancel: () => void }) {
  return (
    <div className="flex flex-col gap-3 rounded-card bg-tomato-soft p-3.5" role="alertdialog" aria-label={label}>
      <p className="text-small text-tomato">{message}</p>
      <div className="flex gap-2">
        <button type="button" onClick={onConfirm} className={destructiveButtonClass}>
          {action}
        </button>
        <button type="button" onClick={onCancel} className={ghostButtonClass}>
          Cancel
        </button>
      </div>
    </div>
  );
}

const EMPTY: PersonInput = { name: "", username: "", email: "", role: "user", telegram_user_id: 0, model: "" };

// AddPersonForm opens at the top of the list. The username follows the name
// until someone types one, and the temporary password can be generated and
// copied, because pasting it into a message is the usual next step.
export function AddPersonForm({
  models,
  onAdded,
  onCancel,
}: {
  models: string[];
  onAdded: (username: string, notice: string | null, error?: string) => void;
  onCancel: () => void;
}) {
  const [value, setValue] = useState<PersonInput>(EMPTY);
  const [edited, setEdited] = useState(false);
  const [password, setPassword] = useState("");
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [errorField, setErrorField] = useState<string | null>(null);

  function change(next: PersonInput) {
    setValue(!edited && next.name !== value.name ? { ...next, username: suggestUsername(next.name) } : next);
  }

  async function submit(event: React.FormEvent) {
    event.preventDefault();
    setSaving(true);
    setError(null);
    setErrorField(null);
    const input: PersonInput & { password: string } = { ...value, password };
    if (!input.model) delete input.model;
    try {
      const result = await addAccount(input);
      onAdded(value.username.trim().toLowerCase(), [result.title, result.detail].filter(Boolean).join(" ") || null);
    } catch (err) {
      if (err instanceof PendingAccountError) {
        // Membership exists, the password does not: they are listed as
        // "Password not set", and setting it is the retry.
        onAdded(value.username.trim().toLowerCase(), null, err.message);
      } else {
        setError(errorMessage(err, "Could not add them"));
        setErrorField(fieldError(err));
      }
    } finally {
      setSaving(false);
    }
  }

  return (
    <form onSubmit={submit} className={cn(panelClass, "flex flex-col gap-4")} aria-label="Add a person">
      <p className="text-small font-medium">Add a person</p>
      {error && errorField === null && <ErrorBanner>{error}</ErrorBanner>}
      <ProfileFields value={value} onChange={change} models={models} errorField={errorField} error={error} idPrefix="add" usernameEdited={setEdited} />
      <div className="flex flex-col gap-1.5">
        <Label htmlFor="add-password" className={FIELD_LABEL}>Temporary password (at least 12 characters)</Label>
        <div className="flex flex-wrap gap-2">
          <Input
            id="add-password"
            type="text"
            autoComplete="off"
            spellCheck={false}
            minLength={12}
            value={password}
            onChange={(e) => setPassword(e.target.value)}
            required
            className={cn(FIELD_COMPACT, "min-w-0 flex-1 font-mono")}
          />
          <button type="button" onClick={() => setPassword(generatePassword())} className={textActionClass}>
            Generate
          </button>
          {password && <CopyButton text={password} label="Copy" />}
        </div>
        <p className="text-caption text-neutral-700">They can change it in My account after signing in.</p>
      </div>
      <div className="flex gap-2">
        <button type="submit" disabled={saving} className={buttonVariants()}>
          {saving ? "Adding..." : "Add person"}
        </button>
        <button type="button" onClick={onCancel} className={ghostButtonClass}>
          Cancel
        </button>
      </div>
      <SaveBar label="Add person" />
    </form>
  );
}

// rolesUnset is a deployment that has just turned roles on: everyone is an
// admin because nobody was anything before.
export function rolesUnset(rows: AccountRow[]): boolean {
  return rows.length > 1 && rows.every((row) => row.role === "admin");
}

// ConvertForm is how a single-owner deployment becomes an accounts deployment
// from the panel: the people, which account the existing history belongs
// to, and which one keeps signing in with the deployment's credentials, in
// one write. The legacy owner is proposed for both, since that is almost
// always who is filling this in. Everyone else's password is set from the
// list afterwards.
export function ConvertForm({
  legacyOwner,
  legacyTelegramId,
  onConverted,
}: {
  legacyOwner: string;
  legacyTelegramId?: number;
  onConverted: () => void;
}) {
  const [accounts, setAccounts] = useState<AccountInput[]>([
    { id: legacyTelegramId ? "owner" : legacyOwner || "owner", telegram_user_id: legacyTelegramId ?? 0 },
  ]);
  const [migrationOwner, setMigrationOwner] = useState(accounts[0].id);
  const [passwordAccount, setPasswordAccount] = useState(accounts[0].id);
  const [error, setError] = useState<string | null>(null);
  const [saving, setSaving] = useState(false);

  function update(index: number, patch: Partial<AccountInput>) {
    setAccounts((current) => current.map((account, i) => (i === index ? { ...account, ...patch } : account)));
  }

  async function handleSubmit(event: React.FormEvent) {
    event.preventDefault();
    setSaving(true);
    setError(null);
    try {
      await convertToAccounts({ accounts, migration_owner_id: migrationOwner, password_account_id: passwordAccount });
      onConverted();
    } catch (err) {
      setError(errorMessage(err, "Conversion failed"));
    } finally {
      setSaving(false);
    }
  }

  return (
    <form onSubmit={handleSubmit} className="flex flex-col gap-4">
      <p className="text-small text-neutral-700">
        This Eggy has one owner. Converting gives each person their own account with a username and password. The
        existing conversations and memory go to the migration owner; everyone else starts empty. One account keeps
        signing in with the deployment&apos;s EGGY_UI_USER_EMAIL / EGGY_UI_PASSWORD; set the others&apos; passwords
        from the list afterwards.
      </p>
      <fieldset className={cn(panelClass, "flex flex-col gap-3")}>
        <legend className="text-small font-medium">People</legend>
        {accounts.map((account, index) => (
          <div
            key={index}
            className={cn("grid gap-2 sm:grid-cols-2", index > 0 && "pt-3 shadow-[inset_0_1px_0_var(--hairline)]")}
          >
            <Input aria-label={`Account ${index + 1} ID`} value={account.id} onChange={(e) => update(index, { id: e.target.value })} placeholder="username" required className={FIELD_COMPACT} />
            <Input
              aria-label={`Account ${index + 1} Telegram`}
              inputMode="numeric"
              value={account.telegram_user_id ? String(account.telegram_user_id) : ""}
              onChange={(e) => update(index, { telegram_user_id: e.target.value.trim() === "" ? 0 : Number(e.target.value) })}
              placeholder="telegram user id (optional)"
              className={FIELD_COMPACT}
            />
          </div>
        ))}
        <button type="button" onClick={() => setAccounts((current) => [...current, { id: "", telegram_user_id: 0 }])} className={cn(ghostButtonClass, "self-start")}>
          Add another person
        </button>
      </fieldset>
      <div className="flex flex-col gap-1.5">
        <Label htmlFor="convert-migration-owner" className={FIELD_LABEL}>Migration owner (receives the existing history)</Label>
        <Select
          id="convert-migration-owner"
          value={migrationOwner}
          onChange={(e) => setMigrationOwner(e.target.value)}
        >
          {accounts.map((account, index) => (
            <option key={index} value={account.id}>
              {account.id || `(account ${index + 1})`}
            </option>
          ))}
        </Select>
      </div>
      <div className="flex flex-col gap-1.5">
        <Label htmlFor="convert-password-account" className={FIELD_LABEL}>Environment login (signs in with EGGY_UI_USER_EMAIL / EGGY_UI_PASSWORD)</Label>
        <Select
          id="convert-password-account"
          value={passwordAccount}
          onChange={(e) => setPasswordAccount(e.target.value)}
        >
          {accounts.map((account, index) => (
            <option key={index} value={account.id}>
              {account.id || `(account ${index + 1})`}
            </option>
          ))}
        </Select>
      </div>
      {error && (
        <ErrorBanner>
          {error}
        </ErrorBanner>
      )}
      <button type="submit" disabled={saving} className={buttonVariants()}>
        {saving ? "Converting..." : "Convert to accounts"}
      </button>
      <SaveBar label="Save" />
    </form>
  );
}

export function AccountsCard({ onOpenMyAccount }: { onOpenMyAccount?: () => void }) {
  const [view, setView] = useState<AccountsView | null>(null);
  const [models, setModels] = useState<string[]>([]);
  const [error, setError] = useState<string | null>(null);
  const [notice, setNotice] = useState<string | null>(null);
  const [adding, setAdding] = useState(false);
  const [openId, setOpenId] = useState<string | null>(null);
  // invite is who was just added: their detail opens with the invite first.
  const [invite, setInvite] = useState<string | null>(null);
  const [bannerDismissed, setBannerDismissed] = useState(() => typeof localStorage !== "undefined" && localStorage.getItem(BANNER_KEY) === "1");

  const load = useCallback(() => {
    getAccounts()
      .then(setView)
      .catch((err) => setError(errorMessage(err, "Could not load people")));
  }, []);

  useEffect(() => {
    load();
    getAgent()
      .then((agent) => setModels(agent.models))
      .catch(() => setModels([]));
  }, [load]);

  function dismissBanner() {
    localStorage.setItem(BANNER_KEY, "1");
    setBannerDismissed(true);
  }

  const rows = view?.accounts ?? [];
  const open = rows.find((row) => row.id === openId);
  return (
    <div className="flex flex-col gap-5">
      <div className="flex flex-wrap items-start justify-between gap-3">
        <CardHeader
          title="People"
          description="Everyone who can use this Eggy. Admins can change Eggy's setup and manage people; users can't."
        />
        {view?.account_mode && !adding && (
          <Button onClick={() => { setAdding(true); setOpenId(null); setNotice(null); }}>Add person</Button>
        )}
      </div>
      {error && <ErrorBanner>{error}</ErrorBanner>}
      {notice && <p className="rounded-control bg-neutral-100 px-3 py-2 text-small">{notice}</p>}

      {view && !view.account_mode ? (
        <ConvertForm
          legacyOwner={view.legacy_owner ?? ""}
          legacyTelegramId={view.legacy_telegram_id}
          onConverted={() => {
            setNotice("Converted. Restart Eggy, then set each new person's password from the list.");
            load();
          }}
        />
      ) : (
        <>
          {rolesUnset(rows) && !bannerDismissed && (
            <div className="flex flex-wrap items-start justify-between gap-3 rounded-control bg-accent-100 p-3.5 text-small text-accent-900" role="status">
              <p className="min-w-0 flex-1">
                Everyone here is an admin, because Eggy didn&apos;t have roles before. Make people users if they shouldn&apos;t change
                Eggy&apos;s setup.
              </p>
              <button type="button" onClick={dismissBanner} className={textActionClass}>
                Dismiss
              </button>
            </div>
          )}
          {adding && (
            <AddPersonForm
              models={models}
              onCancel={() => setAdding(false)}
              onAdded={(username, added, failure) => {
                setAdding(false);
                setNotice(added);
                setError(failure ?? null);
                setOpenId(username);
                setInvite(username);
                load();
              }}
            />
          )}
          {view && (
            <PeopleList
              rows={rows}
              openId={openId}
              telegramEnabled={view.telegram_enabled}
              onOpenSelf={onOpenMyAccount}
              onOpen={(row) => {
                setAdding(false);
                setInvite(null);
                setOpenId(openId === row.id ? null : row.id);
              }}
            />
          )}
          {open && view && (
            <PersonDetail
              key={`${open.id}|${open.username}|${open.email}|${open.role}|${open.model ?? ""}`}
              row={open}
              models={models}
              telegramEnabled={view.telegram_enabled}
              inviteFirst={invite === open.id}
              onChanged={(message, closed) => {
                setNotice(message);
                if (closed) setOpenId(null);
                load();
              }}
            />
          )}
        </>
      )}
    </div>
  );
}

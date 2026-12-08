import { afterEach, expect, test } from "bun:test";
import { createElement } from "react";
import { renderToStaticMarkup } from "react-dom/server";
import {
  addAccount,
  editAccount,
  type AccountRow,
  checkSession,
  clearSession,
  currentSession,
  getMode,
  logout,
  removeAccount,
  revokeAccountSessions,
  sendChatMessage,
  setAccountPassword,
  setExpectedGoogleEmail,
  createTelegramPairing,
  unlinkTelegram,
  createDiscordLink,
  unlinkDiscord,
  getDiscord,
  setDiscord,
  clearDiscordToken,
} from "../src/lib/api";
import { LoginPage } from "../src/auth/LoginPage";
import { AccountsCard, AddPersonForm, ConvertForm, PeopleList, PersonDetail, inviteText, rolesUnset } from "../src/settings/AccountsCard";
import { DiscordLinkControl, PasswordForm, TelegramLinkControl } from "../src/settings/account-controls";
import { DiscordCard, describeDiscord } from "../src/customize/DiscordCard";
import { ExpectedGoogleAccount, GoogleIdentity, describeGoogle } from "../src/customize/GoogleCard";
import { ConfigPage } from "../src/settings/ConfigPage";
import { AccountMenu } from "../src/app/AccountMenu";

const realFetch = globalThis.fetch;
afterEach(() => {
  globalThis.fetch = realFetch;
  clearSession();
});

type Call = { path: string; method: string; headers: Record<string, string>; body: string };

function fakeFetch(respond: (call: Call) => unknown): Call[] {
  const calls: Call[] = [];
  globalThis.fetch = (async (input, init) => {
    const headers: Record<string, string> = {};
    for (const [key, value] of Object.entries(init?.headers ?? {})) headers[key.toLowerCase()] = String(value);
    const call: Call = { path: String(input), method: init?.method ?? "GET", headers, body: String(init?.body ?? "") };
    calls.push(call);
    return new Response(JSON.stringify(respond(call) ?? { state: "success" }), { status: 200 });
  }) as typeof fetch;
  return calls;
}

test("the mode probe says whether a way in exists", async () => {
  fakeFetch(() => ({ mode: "normal", theme: "dark", login: "unavailable" }));
  const probe = await getMode();
  expect(probe.login).toBe("unavailable");
  fakeFetch(() => ({ mode: "normal", theme: "dark" }));
  expect((await getMode()).login).toBe("password");
});

test("the login page is a username and password form with no Google route", () => {
  const password = renderToStaticMarkup(createElement(LoginPage, { login: "password", onLoggedIn: () => {} }));
  expect(password).toContain('type="password"');
  expect(password).toContain('id="username"');
  expect(password).not.toContain("/auth/google/start");
});

test("the session carries the account and its csrf token, and mutating requests send it", async () => {
  const calls = fakeFetch((call) =>
    call.path === "/api/session" ? { state: "success", account: { id: "nigel", username: "nigel" }, csrf: "tok-123" } : { state: "success" },
  );
  const session = await checkSession();
  expect(session.account?.username).toBe("nigel");
  expect(currentSession()?.account?.id).toBe("nigel");
  await sendChatMessage("t1", "hi");
  const send = calls.find((call) => call.path.endsWith("/send"))!;
  expect(send.headers["x-eggy-csrf"]).toBe("tok-123");
  expect(send.body).not.toContain("nigel");
});

test("logout posts with the csrf token and clears the cached session", async () => {
  const calls = fakeFetch((call) =>
    call.path === "/api/session" ? { state: "success", account: { id: "nigel", username: "nigel" }, csrf: "tok-123" } : { state: "success" },
  );
  await checkSession();
  await logout();
  const out = calls.find((call) => call.path === "/api/logout")!;
  expect(out.method).toBe("POST");
  expect(out.headers["x-eggy-csrf"]).toBe("tok-123");
  expect(currentSession()).toBeNull();
});

test("a 401 clears the cached session so the next user starts clean", async () => {
  fakeFetch((call) =>
    call.path === "/api/session" ? { state: "success", account: { id: "a", username: "a" }, csrf: "a" } : { state: "success" },
  );
  await checkSession();
  globalThis.fetch = (async () => new Response(JSON.stringify({ state: "error", title: "not authenticated" }), { status: 401 })) as typeof fetch;
  await expect(sendChatMessage("t1", "hi")).rejects.toThrow();
  expect(currentSession()).toBeNull();
});

test("the account menu shows who is signed in, with sign-out kept behind it", () => {
  const html = renderToStaticMarkup(
    createElement(AccountMenu, { account: { id: "nigel", username: "nigel" }, onNavigate: () => {}, onOpenSettings: () => {}, onLogout: () => {} }),
  );
  expect(html).toContain("nigel");
  expect(html).not.toContain("Sign out");
});

const row = (overrides: Partial<AccountRow> & { id: string }): AccountRow => ({
  username: overrides.id,
  email: `${overrides.id}@example.com`,
  role: "user",
  owner: false,
  password_state: "set",
  web_link_available: false,
  active_sessions: 0,
  self: false,
  ...overrides,
});

test("the people list is one row per person with their name, handle, one status and their role", () => {
  const html = renderToStaticMarkup(
    createElement(PeopleList, {
      rows: [
        row({ id: "nigel", name: "Nigel", role: "admin", owner: true, self: true, active_sessions: 2, telegram_user_id: 42 }),
        row({ id: "lauren", name: "Lauren Tan", active_sessions: 1 }),
        row({ id: "paul", password_state: "pending", email: undefined }),
      ],
      openId: null,
      telegramEnabled: true,
      onOpen: () => {},
    }),
  );
  expect(html).toContain("Lauren Tan");
  expect(html).toContain("@lauren · lauren@example.com");
  expect(html).toContain("No email");
  expect(html).toContain("Owner");
  expect(html).toContain("User");
  expect(html).toContain("Signed in on 1 device");
  expect(html).toContain("Password not set");
  // No wall of row actions any more: the row is the button.
  expect(html).not.toContain("Revoke sessions");
  expect(html).not.toContain(">Remove<");
  expect(html).toContain("Your account (Nigel)");
});

test("an opened person can be made an admin, have their model pinned, be signed out or removed", () => {
  const html = renderToStaticMarkup(
    createElement(PersonDetail, { row: row({ id: "lauren", name: "Lauren" }), models: ["fast", "deep"], telegramEnabled: true, onChanged: () => {} }),
  );
  expect(html).toContain("Role");
  expect(html).toContain("Admin");
  expect(html).toContain("Can change Eggy&#x27;s setup and manage people.");
  expect(html).toContain(">Their choice<");
  expect(html).toContain(">deep<");
  expect(html).toContain("Set a new password");
  expect(html).toContain("Sign out everywhere");
  expect(html).toContain("Remove from Eggy");
  expect(html).toContain("Copy invite");
  // An admin's model is their own: no pin is offered.
  const admin = renderToStaticMarkup(
    createElement(PersonDetail, { row: row({ id: "paul", role: "admin" }), models: ["fast"], telegramEnabled: false, onChanged: () => {} }),
  );
  expect(admin).not.toContain("Their choice");
});

test("the owner's row offers another admin nothing to change", () => {
  const html = renderToStaticMarkup(
    createElement(PersonDetail, { row: row({ id: "nigel", role: "admin", owner: true }), models: [], telegramEnabled: false, onChanged: () => {} }),
  );
  expect(html).toContain("set in the deployment environment");
  expect(html).not.toContain("Remove from Eggy");
  expect(html).not.toContain("Set a new password");
});

test("a person just added opens with their invite first", () => {
  const html = renderToStaticMarkup(
    createElement(PersonDetail, { row: row({ id: "lauren" }), models: [], telegramEnabled: false, inviteFirst: true, onChanged: () => {} }),
  );
  expect(html.indexOf("Invite")).toBeLessThan(html.indexOf("Profile"));
});

test("adding a person asks for a name, username, email, role and a temporary password it can generate, defaulting to User", () => {
  const html = renderToStaticMarkup(createElement(AddPersonForm, { models: [], onAdded: () => {}, onCancel: () => {} }));
  for (const label of ["Name", "Username", "Email", "Role", "Temporary password", "Generate", "Telegram user ID (optional)"]) expect(html).toContain(label);
  expect(html).toMatch(/checked="" value="user"/);
  expect(html).not.toContain("Immutable");
});

test("the banner after turning roles on shows only while everyone is an admin", () => {
  expect(rolesUnset([row({ id: "a", role: "admin" }), row({ id: "b", role: "admin" })])).toBe(true);
  expect(rolesUnset([row({ id: "a", role: "admin" }), row({ id: "b" })])).toBe(false);
  expect(rolesUnset([row({ id: "a", role: "admin" })])).toBe(false);
});

test("an admin's own password form asks for the current password; setting someone else's does not", () => {
  const own = renderToStaticMarkup(createElement(PasswordForm, { self: true, title: "Change your password", saving: false, onSubmit: async () => true, onCancel: () => {} }));
  expect(own).toContain('autoComplete="current-password"');
  expect(own).toContain("you stay signed in here");
  const other = renderToStaticMarkup(createElement(PasswordForm, { self: false, title: "Set a new password for Lauren", saving: false, onSubmit: async () => true, onCancel: () => {} }));
  expect(other).not.toContain("current-password");
  expect(other).toContain("never shown again");
});

test("the invite never carries a password", () => {
  const text = inviteText(row({ id: "partner" }), true, "https://eggy.example");
  expect(text).toContain('username "partner"');
  expect(text).toContain("My account");
  expect(text).not.toMatch(/password: /);
});

test("the people page no longer holds the Google setting; the Google card does", () => {
  const people = renderToStaticMarkup(createElement(AccountsCard, {}));
  expect(people).toContain("People");
  expect(people).not.toContain("Expected Google account");
  const google = renderToStaticMarkup(createElement(ExpectedGoogleAccount, { current: "eggy@example.com" }));
  expect(google).toContain("Expected Google account");
});

test("a single-owner deployment is offered conversion from the panel, not a file edit", () => {
  const html = renderToStaticMarkup(
    createElement(ConvertForm, { legacyOwner: "42", legacyTelegramId: 42, onConverted: () => {} }),
  );
  expect(html).toContain("Convert to accounts");
  expect(html).toContain("migration");
  expect(html).toContain("EGGY_UI_PASSWORD");
  expect(html).not.toContain("config.yaml");
});

test("the google card shows the verified identity against the expected one and says it is shared", () => {
  const ok = renderToStaticMarkup(createElement(GoogleIdentity, { connected: "eggy@example.com", expected: "eggy@example.com" }));
  expect(ok).toContain("Shared with everyone");
  const mismatch = renderToStaticMarkup(createElement(GoogleIdentity, { connected: "nigel@example.com", expected: "eggy@example.com" }));
  expect(mismatch).toContain("not Eggy");
});

test("account management calls the config routes", async () => {
  const calls = fakeFetch(() => ({ state: "success" }));
  await addAccount({ name: "Third", username: "third", email: "third@example.com", role: "user", telegram_user_id: 7, password: "third-password-long" });
  await editAccount("third", { name: "Third", username: "third", email: "third@example.com", role: "admin", telegram_user_id: 7 });
  await removeAccount("th/ird");
  await setAccountPassword("partner", "partner-password-long");
  await revokeAccountSessions("partner");
  await setExpectedGoogleEmail("eggy@example.com");
  expect(calls.map((call) => `${call.method} ${call.path}`)).toEqual([
    "POST /api/config/accounts",
    "PATCH /api/config/accounts/third",
    "DELETE /api/config/accounts/th%2Fird",
    "POST /api/config/accounts/partner/password",
    "POST /api/config/accounts/partner/revoke-sessions",
    "POST /api/config/google/expected-email",
  ]);
  expect(JSON.parse(calls[1].body).role).toBe("admin");
  expect(JSON.parse(calls[3].body)).toEqual({ password: "partner-password-long" });
});

test("Telegram linking uses authenticated deep links instead of numeric ID input", async () => {
  const html = renderToStaticMarkup(createElement(TelegramLinkControl, { linked: false, available: true, onError: () => {} }));
  expect(html).toContain("Link Telegram");
  const calls = fakeFetch((call) => call.method === "POST" ? { url: "https://t.me/eggy_bot?start=credential", expires_at: "2026-09-13T00:10:00Z" } : { state: "success" });
  await createTelegramPairing();
  await unlinkTelegram();
  expect(calls.map((call) => `${call.method} ${call.path}`)).toEqual(["POST /api/me/telegram/pairing", "DELETE /api/me/telegram"]);
});

test("settings navigation includes people", () => {
  const html = renderToStaticMarkup(createElement(ConfigPage, { theme: "dark", onThemeChange: () => {}, admin: true }));
  const nav = html.match(/<nav[^>]*aria-label="Mobile settings navigation"[^>]*>([\s\S]*?)<\/nav>/)?.[1] ?? "";
  expect(nav).toContain(">People<");
});

test("Discord linking is a single-use command sent to the bot, never an ID typed in", async () => {
  const html = renderToStaticMarkup(createElement(DiscordLinkControl, { linked: false, available: true, onError: () => {} }));
  expect(html).toContain("Link Discord");
  expect(renderToStaticMarkup(createElement(DiscordLinkControl, { linked: true, available: true, onError: () => {} }))).toContain("Unlink Discord");
  const calls = fakeFetch((call) => call.method === "POST" ? { command: "/link token", expires_at: "2026-09-13T00:10:00Z" } : { state: "success" });
  expect((await createDiscordLink()).command).toBe("/link token");
  await unlinkDiscord();
  expect(calls.map((call) => `${call.method} ${call.path}`)).toEqual(["POST /api/me/discord/link", "DELETE /api/me/discord"]);
});

test("the Discord card writes the token once and reads back only whether it is set", async () => {
  expect(describeDiscord({ enabled: false, application_id: "", bot_token_set: false, running: false })).toEqual({ tone: "off", label: "Off", detail: "No bot token yet" });
  expect(describeDiscord({ enabled: true, application_id: "42", bot_token_set: true, bot_token_source: "environment", running: false })).toEqual({
    tone: "waiting",
    label: "On, starts after a restart",
    detail: "Bot token from the environment · application 42",
  });
  expect(describeDiscord({ enabled: true, application_id: "42", bot_token_set: true, bot_token_source: "stored", running: true })).toEqual({ tone: "on", label: "Running", detail: "Bot token stored · application 42" });
  const calls = fakeFetch((call) => call.method === "GET" ? { enabled: false, application_id: "", bot_token_set: false, running: false } : { state: "success" });
  await getDiscord();
  await setDiscord({ enabled: true, application_id: "42", bot_token: "secret" });
  await clearDiscordToken();
  expect(calls.map((call) => `${call.method} ${call.path}`)).toEqual([
    "GET /api/config/discord",
    "POST /api/config/discord",
    "DELETE /api/config/discord/token",
  ]);
  expect(calls[1].body).toBe(JSON.stringify({ enabled: true, application_id: "42", bot_token: "secret" }));
  const html = renderToStaticMarkup(createElement(DiscordCard, {}));
  expect(html).toContain('type="password"');
  expect(html).toContain("Bot token");
});

// Google's status is words, not the config row: no raw "disabled" and no
// empty client-id cells shown as if they were information.
test("the Google card describes its state in words", () => {
  expect(describeGoogle(undefined).label).toBe("Not set up");
  expect(describeGoogle(["disabled", "", "", ""]).label).toBe("Not set up");
  expect(describeGoogle(["disabled", "id.apps", "GOOGLE_CLIENT_SECRET", "calendar, gmail"])).toEqual({ tone: "off", label: "Off", detail: "Products: Calendar, Gmail" });
  expect(describeGoogle(["enabled", "id.apps", "GOOGLE_CLIENT_SECRET", "calendar"])).toEqual({ tone: "on", label: "On", detail: "Products: Calendar" });
});

import { afterEach, expect, test } from "bun:test";
import { createElement } from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { changeMyPassword, checkSession, clearSession, createDiscordLink, createTelegramPairing, currentSession, setMyProfile, unlinkDiscord, unlinkTelegram } from "../src/lib/api";
import { visibleTabs } from "../src/customize/CustomizePage";
import { ConfigPage, SECTIONS, visibleSections } from "../src/settings/ConfigPage";
import { MyAccountView } from "../src/settings/MyAccountCard";
import { PersonalSettingsCard } from "../src/settings/PersonalSettingsCard";
import { visibleFeatures } from "../src/extensions";

const realFetch = globalThis.fetch;
afterEach(() => {
  globalThis.fetch = realFetch;
  clearSession();
});

function record(respond: (path: string, method: string) => unknown) {
  const calls: { path: string; method: string; body: string }[] = [];
  globalThis.fetch = (async (input, init) => {
    const method = init?.method ?? "GET";
    calls.push({ path: String(input), method, body: String(init?.body ?? "") });
    return new Response(JSON.stringify(respond(String(input), method)), { status: 200 });
  }) as typeof fetch;
  return calls;
}

test("a user sees only their own settings, an admin sees everything", () => {
  expect(visibleSections(false).map((section) => section.id)).toEqual(["personal", "memory", "automation", "permissions", "account"]);
  expect(visibleSections(true).map((section) => section.id)).toEqual(SECTIONS.map((section) => section.id));
  expect(visibleSections(true).map((section) => section.id)).toContain("accounts");
  const account = SECTIONS.find((section) => section.id === "account")!;
  expect(account.label).toBe("My account");
  expect(account.title).toBe("My account");
  const terms = account.terms.join(" ").toLowerCase();
  expect(terms).toContain("profile");
  expect(terms).toContain("devices");
});

test("a user's settings page draws no People or Shared deployment group", () => {
  const user = renderToStaticMarkup(createElement(ConfigPage, { theme: "dark", onThemeChange: () => {}, admin: false }));
  expect(user).toContain("My account");
  expect(user).not.toContain("Shared deployment");
  expect(user).not.toContain(">People<");
  const admin = renderToStaticMarkup(createElement(ConfigPage, { theme: "dark", onThemeChange: () => {}, admin: true }));
  expect(admin).toContain("Shared deployment");
  expect(admin).toContain(">People<");
});

test("a user's Customize shows only Skills, and the sidebar drops the runner and terminal", () => {
  expect(visibleTabs(["marketplace"], false).map((tab) => tab.id)).toEqual(["skills"]);
  expect(visibleTabs([], true).map((tab) => tab.id)).toEqual(["channels", "connectors", "skills", "extensions"]);
  expect(visibleFeatures(["finance", "agent_runner", "terminal"], false)).toEqual(["finance"]);
  expect(visibleFeatures(["finance", "agent_runner", "terminal"], true)).toEqual(["finance", "agent_runner", "terminal"]);
});

test("My account shows the profile, password, chat links and devices", () => {
  const profile = { name: "Lauren Tan", username: "lauren", email: "l@example.com", owner: false, telegram_enabled: true, telegram_pairing_available: true, discord_enabled: true, discord_linking_available: true };
  const html = renderToStaticMarkup(createElement(MyAccountView, { profile, onSaved: () => {} }));
  expect(html).toContain("Profile");
  expect(html).toContain("lauren");
  expect(html).toContain("Change password");
  expect(html).toContain("Link Telegram");
  expect(html).toContain("Link Discord");
  expect(html).toContain("Where you&#x27;re signed in");
  expect(html).not.toContain("EGGY_UI_PASSWORD");
  const owner = renderToStaticMarkup(createElement(MyAccountView, { profile: { ...profile, owner: true }, onSaved: () => {} }));
  expect(owner).toContain("EGGY_UI_PASSWORD");
  expect(owner).not.toContain("Change password");
});

test("a channel that is off renders no link control", () => {
  const base = { name: "L", username: "l", email: "l@example.com", owner: false };
  const none = renderToStaticMarkup(createElement(MyAccountView, { profile: base, onSaved: () => {} }));
  expect(none).not.toContain("Telegram");
  expect(none).not.toContain("Discord");
  const tg = renderToStaticMarkup(createElement(MyAccountView, { profile: { ...base, telegram_enabled: true, telegram_pairing_available: true }, onSaved: () => {} }));
  expect(tg).toContain("Link Telegram");
  expect(tg).not.toContain("Link Discord");
});

test("the self routes name no account, and a password change re-reads the session", async () => {
  const calls = record((path) => (path === "/api/session" ? { csrf: "fresh", admin: true, owner: false, features: [] } : { state: "success" }));
  await setMyProfile({ name: "L", username: "l", email: "l@example.com" });
  await changeMyPassword("old", "a-new-long-password");
  await createTelegramPairing();
  await unlinkTelegram();
  await createDiscordLink();
  await unlinkDiscord();
  await checkSession();
  expect(calls.map((call) => `${call.method} ${call.path}`)).toEqual([
    "PATCH /api/me/profile",
    "POST /api/me/password",
    "POST /api/me/telegram/pairing",
    "DELETE /api/me/telegram",
    "POST /api/me/discord/link",
    "DELETE /api/me/discord",
    "GET /api/session",
  ]);
  expect(JSON.parse(calls[1].body)).toEqual({ current_password: "old", password: "a-new-long-password" });
  expect(currentSession()?.admin).toBe(true);
});

test("a pinned model is shown read-only, set by an admin", async () => {
  record(() => ({ models: ["a", "b"], model: "b", model_pinned: true, efforts: [], effort: "", approval_mode: "normal" }));
  // renderToStaticMarkup does not run effects, so the pinned view is checked through its own part.
  const { PinnedModel } = await import("../src/settings/PersonalSettingsCard");
  const html = renderToStaticMarkup(createElement(PinnedModel, { model: "b" }));
  expect(html).toContain("Set by an admin.");
  expect(html).toContain("b");
  expect(html).not.toContain("Use the deployment default");
  expect(typeof PersonalSettingsCard).toBe("function");
});

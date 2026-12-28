import { forgetAll } from "./cache";
import { DEFAULT_CODE_FONT, DEFAULT_TEXT_FONT, LOOK_CACHE_KEY, THEME_CACHE_KEY, fontHref, isTheme, lookProperties, paintedLook, resolveTheme, type LookView, type PaintedLook, type Theme } from "./theme";

export type ResultField = { label: string; value: string };

export type CommandResult = {
  state: "success" | "info" | "warning" | "error" | "help";
  title?: string;
  detail?: string;
  fields?: ResultField[];
  table_headers?: string[];
  table_rows?: string[][];
  lines?: string[];
  next?: string[];
};

export class SessionExpiredError extends Error {}

// sessionEvents announces "expired" when the server stops recognising the
// signed-in session. The app listens once and returns to sign-in, so no page
// or card has to check for it: a request that fails this way simply fails.
export const sessionEvents = new EventTarget();

// expireSession drops the session and tells the app. A request that is
// refused with 401 calls it, and so does a card that has just ended the
// signed-in session on purpose (a password change, a revoked device).
export function expireSession(): void {
  clearSession();
  sessionEvents.dispatchEvent(new Event("expired"));
}

// sessionExpired is the error a request that found the session gone throws.
function sessionExpired(message: string): SessionExpiredError {
  expireSession();
  return new SessionExpiredError(message);
}

// RequestError is a refusal from the server, carrying its status so a caller can
// tell "the route is not there" (404) from a failure worth showing.
export class RequestError extends Error {
  status: number;
  // body is the parsed response, so a caller can read a refusal's flags (for
  // example a 409 that says the server needs a restart).
  body: Record<string, unknown>;
  constructor(message: string, status: number, body: Record<string, unknown> = {}) {
    super(message);
    this.status = status;
    this.body = body;
  }
}

// Session is what GET /api/session establishes: the signed-in person and
// the CSRF token every mutating request must send. It is held here, in the
// one module every request goes through, so the token rides along without
// each caller remembering it -- and so a 401 or a logout can drop it in one
// place before the next person signs in on the same tab.
export type Account = { id: string; username: string; name?: string };
// features names the optional capabilities this process was started with
// ("finance"), so a tab is drawn only for one that exists. It is always a
// list, so callers can ask includes() without a null check.
// admin and owner say what the account may reach; the server enforces both, so
// they only decide what the panel draws.
export type Session = { account?: Account; csrf?: string; features?: string[]; restartPending?: boolean; admin?: boolean; owner?: boolean };

let session: Session | null = null;

export function currentSession(): Session | null {
  return session;
}

export function clearSession(): void {
  session = null;
  // Whatever the panel remembered was this account's; the next one starts clean.
  forgetAll();
}

const CSRF_HEADER = "X-Eggy-CSRF";

// readBody parses an Eggy response. The server answers JSON, but the router
// answers an unknown path with Go's plain "404 page not found", and a proxy can
// answer with HTML. Those must reach the caller as a status with a readable
// title, never as the parser's complaint about the text.
async function readBody<T>(response: Response): Promise<T> {
  const text = await response.text();
  try {
    return (text ? JSON.parse(text) : {}) as T;
  } catch {
    const title = response.status === 404 ? "Not found" : "Request failed";
    return { state: "error", title } as T;
  }
}

// Announces each successful write, so the restart bar can ask whether
// config.yaml is now out of step with the running process. Chat traffic is
// left out: it never changes config, and a session check per message is waste.
export const writes = new EventTarget();

export async function request<T = CommandResult>(path: string, init?: RequestInit): Promise<T> {
  const method = (init?.method ?? "GET").toUpperCase();
  const csrf: Record<string, string> = session?.csrf && method !== "GET" && method !== "HEAD" ? { [CSRF_HEADER]: session.csrf } : {};
  const response = await fetch(path, {
    ...init,
    credentials: "same-origin",
    headers: { "Content-Type": "application/json", ...csrf, ...(init?.headers ?? {}) },
  });
  const body = await readBody<T & Partial<CommandResult>>(response);
  if (response.status === 401) throw sessionExpired(body.title ?? "Not authenticated");
  if (!response.ok) {
    throw new RequestError(body.title ?? "Request failed", response.status, body as Record<string, unknown>);
  }
  if (method !== "GET" && method !== "HEAD") {
    // A write may change what any page shows, so no page draws its old copy
    // after one; chat traffic included, since a reply can add a schedule.
    forgetAll();
    if (!path.startsWith("/api/chat/")) writes.dispatchEvent(new Event("write"));
  }
  return body;
}

export function checkSession(): Promise<Session> {
  return request<Session & CommandResult & { restart_pending?: boolean }>("/api/session").then((result) => {
    session = { account: result.account, csrf: result.csrf, features: result.features ?? [], restartPending: result.restart_pending === true, admin: result.admin === true, owner: result.owner === true };
    return session;
  });
}

// "safe" means eggyd could not start -- almost always a config.yaml it cannot
// load -- and is serving only the repair surface. Asked before anything else,
// because in safe mode every other route is absent or reporting the failure.
export type Mode = "normal" | "safe" | "setup";
export type { LookView, Theme } from "./theme";
// Login is whether a way in exists: the username/password form, or nothing
// -- a safe mode that could not establish who anyone is.
export type Login = "password" | "unavailable";

// The probe carries the theme as well as the mode because it is the only
// response that lands before first paint. Reading the preference any later
// means the panel renders in one theme and then flips to the other. It
// carries the login kind for the same reason: the login page is the first
// thing an unauthenticated visitor sees.
export type Probe = { mode: Mode; theme: Theme; login: Login };


export function getMode(): Promise<Probe> {
  return request<Probe>("/api/mode").then((result) => ({
    mode: result.mode ?? "normal",
    theme: isTheme(result.theme) ? result.theme : "system",
    login: result.login === "unavailable" ? "unavailable" : "password",
  }));
}

export type SetupInput = {
  account_id: string;
  telegram_user_id?: number;
  public_base_url: string;
  provider_name: string;
  provider_base_url: string;
  provider_api_key_env: string;
  model_alias: string;
  model_id: string;
  telegram_enabled: boolean;
};

export type SetupValidation = { variables: Record<string, boolean>; detail?: string };

async function setupRequest(path: string, body: unknown): Promise<Response> {
  return fetch(path, {
    method: "POST",
    credentials: "same-origin",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify(body),
  });
}

export async function exchangeSetupToken(token: string): Promise<void> {
  const response = await setupRequest("/api/setup/session", { token });
  if (!response.ok) throw new Error("This setup link is invalid or has expired.");
}

export async function validateSetup(input: SetupInput): Promise<SetupValidation> {
  const response = await setupRequest("/api/setup/validate", input);
  const result = (await response.json()) as SetupValidation;
  if (!response.ok) throw Object.assign(new Error(result.detail ?? "Setup is not ready."), { validation: result });
  return result;
}

export async function completeSetup(input: SetupInput): Promise<void> {
  const response = await setupRequest("/api/setup/complete", input);
  if (response.status === 401) throw new SessionExpiredError("Setup session expired");
  if (!response.ok) {
    const result = (await response.json()) as SetupValidation;
    throw new Error(result.detail ?? "Could not complete setup.");
  }
}

export async function consumeSetupFragment(
  location: Pick<Location, "hash" | "pathname" | "search">,
  history: Pick<History, "replaceState">,
  exchange: (token: string) => Promise<void>,
): Promise<void> {
  const params = new URLSearchParams(location.hash.startsWith("#") ? location.hash.slice(1) : location.hash);
  const token = params.get("setup");
  if (!token) return;
  history.replaceState({}, "", location.pathname + location.search);
  await exchange(token);
}

export function getStartupFailure(): Promise<CommandResult> {
  return request("/api/safemode");
}

// The raw config is text, not JSON: it is the owner's file, comments and all,
// handed back exactly as stored so what they edit is what they wrote.
export async function getRawConfig(): Promise<string> {
  const response = await fetch("/api/config/raw", { credentials: "same-origin" });
  if (response.status === 401) throw sessionExpired("Not authenticated");
  if (!response.ok) {
    throw new Error("Could not read config.yaml");
  }
  return response.text();
}

export async function saveRawConfig(body: string): Promise<CommandResult> {
  const response = await fetch("/api/config/raw", {
    method: "POST",
    credentials: "same-origin",
    headers: { "Content-Type": "text/yaml" },
    body,
  });
  const result = (await response.json()) as CommandResult;
  if (response.status === 401) throw sessionExpired(result.title ?? "Not authenticated");
  if (!response.ok) {
    // The rejection reason is the whole point here: it is why the config
    // would not have started, and it is what the owner edits against.
    throw new Error(result.title ?? "Eggy refused the config");
  }
  return result;
}

export function login(username: string, password: string): Promise<CommandResult> {
  return request("/api/login", { method: "POST", body: JSON.stringify({ username, password }) });
}

// redeemWebLoginLink exchanges the token a Telegram /web link carried in its
// fragment for a session. The custom header is the browser boundary for a
// request no session token can cover: a cross-origin page cannot add it
// without a preflight the server never grants.
export function redeemWebLoginLink(token: string): Promise<CommandResult> {
  return request("/api/login/link", { method: "POST", headers: { "X-Eggy-Login": "1" }, body: JSON.stringify({ token }) });
}

export function logout(): Promise<CommandResult> {
  return request("/api/logout", { method: "POST" }).finally(clearSession);
}

// The People card: who may use this deployment, how each signs in, and the
// address Eggy's own Google connection must belong to. password_state is
// "environment" for the account the operator's credentials sign in, "set"
// once a local password exists, "pending" for a membership whose password
// was never stored. Nothing here is a password or a hash.
export type PasswordState = "environment" | "set" | "pending";

export type Role = "admin" | "user";

// AccountRow is one person as an admin sees them. id is the permanent key the
// routes take; username is what they sign in with and can change.
export type AccountRow = {
  name?: string;
  id: string;
  username: string;
  email?: string;
  role: Role;
  owner: boolean;
  telegram_user_id?: number;
  discord_user_id?: string;
  // The model an admin pinned for them; absent means their own choice.
  model?: string;
  password_state: PasswordState;
  web_link_available: boolean;
  active_sessions: number;
  self: boolean;
};

export type AccountsView = {
  account_mode: boolean;
  accounts: AccountRow[];
  password_account_id: string;
  environment_alias?: string;
  expected_email: string;
  migration_owner_id?: string;
  legacy_owner?: string;
  legacy_telegram_id?: number;
  telegram_enabled: boolean;
  telegram_pairing_available: boolean;
  discord_enabled: boolean;
  discord_linking_available: boolean;
};

// AccountInput is the legacy conversion's shape: an id and a Telegram user.
export type AccountInput = { id: string; name?: string; telegram_user_id: number };

// PersonInput is what an admin sets when adding or editing someone. model is
// "" for "their choice"; left out on an edit, the pin is kept.
export type PersonInput = {
  name: string;
  username: string;
  email: string;
  role: Role;
  telegram_user_id: number;
  model?: string;
};

export function getAccounts(): Promise<AccountsView> {
  return request<AccountsView>("/api/config/accounts");
}

// PendingAccountError is the creation's partial outcome: membership was
// written, the password was not. The retry is setting the password on the
// listed pending account, not creating the ID again.
export class PendingAccountError extends Error {}

export async function addAccount(input: PersonInput & { password: string }): Promise<CommandResult> {
  const response = await fetch("/api/config/accounts", {
    method: "POST",
    credentials: "same-origin",
    headers: { "Content-Type": "application/json", ...(session?.csrf ? { [CSRF_HEADER]: session.csrf } : {}) },
    body: JSON.stringify(input),
  });
  const body = (await response.json()) as CommandResult & { account_created?: boolean };
  if (response.status === 401) throw sessionExpired(body.title ?? "Not authenticated");
  if (!response.ok) {
    if (body.account_created) throw new PendingAccountError([body.title, body.detail].filter(Boolean).join(" "));
    throw new RequestError(body.title ?? "Request failed", response.status, body as Record<string, unknown>);
  }
  return body;
}

export function editAccount(id: string, input: PersonInput): Promise<CommandResult> {
  return request(`/api/config/accounts/${encodeURIComponent(id)}`, { method: "PATCH", body: JSON.stringify(input) });
}

export function removeAccount(id: string): Promise<CommandResult> {
  return request(`/api/config/accounts/${encodeURIComponent(id)}`, { method: "DELETE" });
}

// setAccountPassword is an admin setting someone else's password, for when
// they forgot it: no current password, and they are signed out everywhere.
// Your own password changes in My account (changeMyPassword).
export function setAccountPassword(id: string, password: string): Promise<CommandResult> {
  return request(`/api/config/accounts/${encodeURIComponent(id)}/password`, { method: "POST", body: JSON.stringify({ password }) });
}

// MySession is one place the signed-in person is signed in. id names it to
// the API and nothing else; current marks the device making the request.
export type MySession = {
  id: string;
  user_agent: string;
  method: string;
  signed_in_at: string;
  last_used_at: string;
  current: boolean;
};

export function listMySessions(): Promise<{ sessions: MySession[] }> {
  return request("/api/me/sessions");
}

export function revokeMySession(id: string): Promise<CommandResult> {
  return request(`/api/me/sessions/${encodeURIComponent(id)}/revoke`, { method: "POST" });
}

export function revokeMyOtherSessions(): Promise<CommandResult> {
  return request("/api/me/sessions/revoke-others", { method: "POST" });
}

export function revokeAccountSessions(id: string): Promise<CommandResult> {
  return request(`/api/config/accounts/${encodeURIComponent(id)}/revoke-sessions`, { method: "POST", body: "{}" });
}

export type TelegramPairing = { url: string; expires_at: string };

export function createTelegramPairing(): Promise<TelegramPairing> {
  return request("/api/me/telegram/pairing", { method: "POST" });
}

export function unlinkTelegram(): Promise<CommandResult> {
  return request("/api/me/telegram", { method: "DELETE" });
}

export function setTelegramEnabled(enabled: boolean): Promise<CommandResult> {
  return request("/api/config/telegram/enabled", { method: "POST", body: JSON.stringify({ enabled }) });
}

// Discord has no deep link that carries a payload into a DM, so linking is
// a command the person sends the bot; dm_url only opens the right chat.
export type DiscordLink = { command: string; dm_url?: string; expires_at: string };

export function createDiscordLink(): Promise<DiscordLink> {
  return request("/api/me/discord/link", { method: "POST" });
}

export function unlinkDiscord(): Promise<CommandResult> {
  return request("/api/me/discord", { method: "DELETE" });
}

// MyProfile is what the signed-in person can read and change about themselves.
export type MyProfile = { name: string; username: string; email: string; owner?: boolean; telegram_user_id?: number; discord_user_id?: string;
  // What this deployment can link; absent means not, so no dead control is drawn.
  telegram_enabled?: boolean;
  telegram_pairing_available?: boolean;
  discord_enabled?: boolean;
  discord_linking_available?: boolean;
};

export function getMyProfile(): Promise<MyProfile> {
  return request("/api/me/profile");
}

export function setMyProfile(input: { name: string; username: string; email: string }): Promise<CommandResult> {
  return request("/api/me/profile", { method: "PATCH", body: JSON.stringify(input) });
}

// changeMyPassword keeps this device signed in on a fresh session and signs the
// others out, so the caller re-reads the session for its new CSRF token.
export function changeMyPassword(currentPassword: string, password: string): Promise<CommandResult> {
  return request("/api/me/password", { method: "POST", body: JSON.stringify({ current_password: currentPassword, password }) });
}

// The Discord card: the bot token is written once and never read back;
// the view only says whether one is set and where it came from.
export type DiscordView = {
  enabled: boolean;
  application_id: string;
  bot_token_set: boolean;
  bot_token_source?: "stored" | "environment";
  running: boolean;
};

export function getDiscord(): Promise<DiscordView> {
  return request("/api/config/discord");
}

export function setDiscord(input: { enabled: boolean; application_id: string; bot_token: string }): Promise<CommandResult> {
  return request("/api/config/discord", { method: "POST", body: JSON.stringify(input) });
}

export function clearDiscordToken(): Promise<CommandResult> {
  return request("/api/config/discord/token", { method: "DELETE" });
}

// --- Weather --------------------------------------------------------------------
// Live Singapore weather for Home, from data.gov.sg. One report is shared by
// every account. Each section can be missing when upstream did not answer it.

export type WeatherNow = {
  temperature?: number;
  humidity?: number;
  station?: string;
  observed_at?: string;
  forecast?: string;
  valid_text?: string;
};

export type WeatherDay = {
  forecast: string;
  low: number;
  high: number;
  humidity_low: number;
  humidity_high: number;
  wind_low: number;
  wind_high: number;
  wind_direction?: string;
};

export type WeatherPeriod = { label: string; text: string; start: string; end: string; forecast: string };
export type WeatherOutlook = { day: string; date: string; forecast: string; summary?: string; low: number; high: number };

export type WeatherReport = {
  area: string;
  region?: string;
  fetched_at: string;
  stale?: boolean;
  now?: WeatherNow;
  today?: WeatherDay;
  periods?: WeatherPeriod[];
  outlook?: WeatherOutlook[];
};

export function getWeather(refresh = false): Promise<WeatherReport> {
  return request<WeatherReport>(`/api/weather${refresh ? "?refresh=1" : ""}`);
}

// The key is written once and never read back; the view says only whether one
// is stored. Both the area and the key apply on the next fetch, no restart.
export type WeatherSettings = { area: string; areas: string[]; key_set: boolean; key_storable: boolean };

export function getWeatherSettings(): Promise<WeatherSettings> {
  return request<WeatherSettings>("/api/config/weather");
}

export function setWeatherSettings(input: { area: string; api_key: string }): Promise<CommandResult> {
  return request("/api/config/weather", { method: "POST", body: JSON.stringify(input) });
}

export function clearWeatherKey(): Promise<CommandResult> {
  return request("/api/config/weather/key", { method: "DELETE" });
}

export function setExpectedGoogleEmail(email: string): Promise<CommandResult> {
  return request("/api/config/google/expected-email", { method: "POST", body: JSON.stringify({ email }) });
}

export type ConvertInput = {
  accounts: AccountInput[];
  migration_owner_id: string;
  password_account_id: string;
};

export function convertToAccounts(input: ConvertInput): Promise<CommandResult> {
  return request("/api/config/accounts/convert", { method: "POST", body: JSON.stringify(input) });
}

export type ConfigSection = "providers" | "models" | "google" | "heartbeat" | "tracing" | "finance" | "marketplace" | "agent_runner" | "terminal" | "eggyflow";

// The palette is the signed-in person's own choice, stored with their other
// settings so it follows them to any browser. An empty theme clears the choice.
export function setAgentTheme(theme: Theme): Promise<AgentSelection> {
  return request<AgentSelection>("/api/agent/theme", { method: "POST", body: JSON.stringify({ theme }) });
}

// The palette follows the stored theme, and "system" follows the device for as
// long as the panel is open. The choice is also cached in this browser so the
// next page load paints in the right palette before the app has loaded.
let appliedTheme: Theme = "system";
// The look starts from this browser's cache, the same one the first-paint
// script in index.html painted from, so the app carries on with what is
// already on screen until the server's answer replaces it.
let appliedLook: PaintedLook = cachedLook();
let systemWatch: MediaQueryList | null = null;

function cachedLook(): PaintedLook {
  try {
    const parsed: unknown = JSON.parse(window.localStorage.getItem(LOOK_CACHE_KEY) ?? "{}");
    return parsed && typeof parsed === "object" ? (parsed as PaintedLook) : {};
  } catch {
    return {};
  }
}

function paint(theme: Theme): void {
  const prefersDark = window.matchMedia("(prefers-color-scheme: dark)").matches;
  const palette = resolveTheme(theme, prefersDark);
  const root = document.documentElement;
  root.classList.toggle("dark", palette === "dark");
  // The look's properties sit inline on the root, over the stylesheet. Every
  // inline custom property is cleared first -- including any the first-paint
  // script set -- so a token the new palette leaves alone goes back to the
  // stylesheet's value rather than keeping the other palette's.
  for (const name of Array.from(root.style)) {
    if (name.startsWith("--")) root.style.removeProperty(name);
  }
  for (const [name, value] of Object.entries(lookProperties(appliedLook, palette))) root.style.setProperty(name, value);
  // The status bar follows what is painted. The device's own scheme picks
  // between the two tags, so a palette chosen against it needs both set.
  const background = getComputedStyle(root).getPropertyValue("--background").trim();
  if (background) document.querySelectorAll('meta[name="theme-color"]').forEach((meta) => meta.setAttribute("content", `oklch(${background})`));
}

function loadFont(family: string | undefined, preloaded: string): void {
  if (!family || family === preloaded) return;
  const id = `eggy-font-${family.replace(/\W+/g, "-").toLowerCase()}`;
  if (document.getElementById(id)) return;
  const link = document.createElement("link");
  link.id = id;
  link.rel = "stylesheet";
  link.href = fontHref(family);
  document.head.appendChild(link);
}

// applyLook paints the account's look in whichever palette is showing, and
// keeps it in this browser for the next first paint.
export function applyLook(view: LookView): void {
  appliedLook = paintedLook(view);
  loadFont(appliedLook.text_font, DEFAULT_TEXT_FONT);
  loadFont(appliedLook.code_font, DEFAULT_CODE_FONT);
  paint(appliedTheme);
  try {
    window.localStorage.setItem(LOOK_CACHE_KEY, JSON.stringify(appliedLook));
  } catch {
    // As for the theme: only the first-paint shortcut is lost.
  }
}

// clearLook returns the panel to the stylesheet's own look, for a browser
// whose person has signed out: the next person should not see the last one's.
export function clearLook(): void {
  appliedLook = {};
  paint(appliedTheme);
  try {
    window.localStorage.removeItem(LOOK_CACHE_KEY);
  } catch {
    // Nothing cached to remove.
  }
}

// The look and fonts are the signed-in person's own, like the palette. A
// field left out keeps what is stored.
export function setAgentLook(change: { look?: string; text_font?: string; code_font?: string }): Promise<AgentSelection> {
  return request<AgentSelection>("/api/agent/look", { method: "POST", body: JSON.stringify(change) });
}

// A saved theme is the person's custom look, kept in eggy.db under a name so
// everyone on the deployment can choose it and it outlives a redeploy. Saving
// selects it; only its saver may delete it.
export function saveAgentTheme(theme: { label: string; description?: string }): Promise<AgentSelection> {
  return request<AgentSelection>("/api/agent/themes", { method: "POST", body: JSON.stringify(theme) });
}

export function deleteAgentTheme(name: string): Promise<AgentSelection> {
  return request<AgentSelection>(`/api/agent/themes/${encodeURIComponent(name)}`, { method: "DELETE" });
}

export function applyTheme(theme: Theme): void {
  appliedTheme = theme;
  paint(theme);
  try {
    window.localStorage.setItem(THEME_CACHE_KEY, theme);
  } catch {
    // Private windows refuse storage. The page still follows the theme; it
    // only loses the first-paint shortcut.
  }
  if (!systemWatch) {
    systemWatch = window.matchMedia("(prefers-color-scheme: dark)");
    systemWatch.addEventListener("change", () => paint(appliedTheme));
  }
}

export function getConfig(section: ConfigSection): Promise<CommandResult> {
  return request(`/api/config/${section}`);
}

export function setConfig(section: ConfigSection, values: Record<string, string>): Promise<CommandResult> {
  return request(`/api/config/${section}`, { method: "POST", body: JSON.stringify(values) });
}

// discoverModels browses one provider's own catalog. It is not a config
// section: nothing is written, and what comes back is a suggestion until the
// owner turns a row into an alias.
export function discoverModels(provider: string): Promise<CommandResult> {
  return request(`/api/config/models/available?provider=${encodeURIComponent(provider)}`);
}

// VoiceModelOption is one speech-to-text model OpenRouter lists.
export type VoiceModelOption = { id: string; name?: string; diarize?: boolean; timestamps?: boolean };

// discoverVoiceModels lists OpenRouter's speech-to-text models for the voice
// model selector. provider optionally names which configured OpenRouter entry
// to ask.
export function discoverVoiceModels(provider: string): Promise<CommandResult & { rows?: VoiceModelOption[] }> {
  const query = provider ? `?provider=${encodeURIComponent(provider)}` : "";
  return request(`/api/config/models/voice${query}`);
}

export function removeModelAlias(alias: string): Promise<CommandResult> {
  return request(`/api/config/models/${encodeURIComponent(alias)}`, { method: "DELETE" });
}

export type MCPServerInput = {
  name: string;
  url: string;
  transport: string;
  auth: "oauth" | "bearer-env" | "none";
  bearer_token_env: string;
  // oauth_client_id is a client registered by hand, for an authorization
  // server without dynamic client registration. It is not a secret -- it
  // travels in the authorization URL -- so it is sent as a value. The secret
  // is only ever named: oauth_client_secret_env is an environment variable.
  oauth_client_id: string;
  oauth_client_secret_env: string;
  // Sent as "true"/"false" rather than a JSON boolean: every config route
  // takes a flat string map, and the one decoder in internal/config reads the
  // same words from a chat command's enabled=false.
  enabled: string;
};

export function listMCPServers(): Promise<CommandResult> {
  return request("/api/config/mcp");
}

export function setMCPServer(input: MCPServerInput): Promise<CommandResult> {
  return request("/api/config/mcp", { method: "POST", body: JSON.stringify(input) });
}

export function removeMCPServer(name: string): Promise<CommandResult> {
  return request(`/api/config/mcp/${encodeURIComponent(name)}`, { method: "DELETE" });
}

// The merged tool catalog: every tool a turn can call, kernel and MCP alike,
// read live from the one registry the loop runs on.
export function listTools(): Promise<CommandResult> {
  return request("/api/tools");
}

export type ChatEvent = {
  kind: "message" | "typing" | "progress" | "edit" | "approval";
  id?: string;
  text?: string;
  // A progress event's account of what the step was asked for, e.g. a query.
  detail?: string;
  approval?: { id: string; summary: string; details?: string; expires_at?: string };
};

export type Thread = { id: string; title: string; updatedAt: string };

export function listThreads(): Promise<Thread[]> {
  return request("/api/chat/threads").then((result) =>
    (result.table_rows ?? []).map((row) => ({ id: row[0], title: row[1], updatedAt: row[2] })),
  );
}

export function createThread(): Promise<string> {
  return request<{ id: string }>("/api/chat/threads", { method: "POST" }).then((result) => result.id);
}

export function renameThread(threadId: string, title: string): Promise<CommandResult> {
  return request(`/api/chat/threads/${encodeURIComponent(threadId)}`, { method: "PATCH", body: JSON.stringify({ title }) });
}

export function deleteThread(threadId: string): Promise<CommandResult> {
  return request(`/api/chat/threads/${encodeURIComponent(threadId)}`, { method: "DELETE" });
}

// Approvals waiting on the owner. Deciding one goes through
// approveChatDecision below -- the same route a chat tap uses -- so this is
// only the view that was missing.
export function listApprovals(): Promise<CommandResult> {
  return request("/api/approvals");
}

// The approval mode is strict, normal or auto. Setting names the mode it wants
// rather than advancing to the next one, the same gesture /mode is in chat: a
// panel and a phone starting from different states cannot then disagree about
// where they ended up.
export function setApprovalMode(mode: string): Promise<CommandResult> {
  return request("/api/approvals/mode", {
    method: "POST",
    headers: { "Content-Type": "application/x-www-form-urlencoded" },
    body: new URLSearchParams({ mode }).toString(),
  });
}

// What the chat composer's controls render from: every alias the owner may
// pick, the one in force, the effort levels that model supports, and the
// approval mode. One read rather than three, so the row settles at once.
export type AgentSelection = {
  models: string[];
  model: string;
  // True when an admin set this person's model; model is then the pinned alias.
  model_pinned?: boolean;
  efforts: string[];
  effort: string;
  show_thinking?: boolean;
  // Whether a reply that saved something to memory ends with a "Noted" line.
  show_memory_notes?: boolean;
  heartbeat?: boolean;
  approval_mode?: string;
  // The account's own palette; empty means it follows the deployment default.
  theme?: string;
  // The account's own look and fonts, with the colours they resolve to.
  look?: LookView;
  // What each mode does, in the words the chat reply uses, keyed by mode name.
  approval_summaries?: Record<string, string>;
};

// SlashCommand is one entry in the slash list: a command, or an enabled skill
// that /<name> asks Eggy to use. The same list is Telegram's / menu.
export type SlashCommand = { name: string; description: string; kind: "command" | "skill" };

export function getSlashCommands(): Promise<SlashCommand[]> {
  return request<{ commands: SlashCommand[] }>("/api/chat/commands").then((result) => result.commands ?? []);
}

export function getAgent(): Promise<AgentSelection> {
  return request<AgentSelection>("/api/agent");
}

function postAgent(path: string, body: Record<string, string>): Promise<AgentSelection> {
  return request<AgentSelection>(path, {
    method: "POST",
    headers: { "Content-Type": "application/x-www-form-urlencoded" },
    body: new URLSearchParams(body).toString(),
  });
}

// Both writes answer with the selection they produced rather than with an
// acknowledgement: switching models can invalidate the stored effort, and only
// the server knows whether it did.
export function setAgentModel(model: string): Promise<AgentSelection> {
  return postAgent("/api/agent/model", { model });
}

export function setAgentEffort(effort: string): Promise<AgentSelection> {
  return postAgent("/api/agent/effort", { effort });
}

// Whether the model's reasoning is delivered as a separate message. Like the
// model and effort it is the signed-in person's own setting, effective in
// their Telegram chat and web threads alike.
export function setAgentThinking(show: boolean): Promise<AgentSelection> {
  return request<AgentSelection>("/api/agent/thinking", { method: "POST", body: JSON.stringify({ show }) });
}

// Whether a reply that saved something to the person's memory says what, in a
// short "Noted" line under it.
export function setAgentMemoryNotes(show: boolean): Promise<AgentSelection> {
  return request<AgentSelection>("/api/agent/memory-notes", { method: "POST", body: JSON.stringify({ show }) });
}

// Whether Eggy checks in on the signed-in person unprompted. Off until they
// turn it on; the deployment's heartbeat section only sets the cadence.
export function setAgentHeartbeat(on: boolean): Promise<AgentSelection> {
  return request<AgentSelection>("/api/agent/heartbeat", { method: "POST", body: JSON.stringify({ on }) });
}

// Restarting rebuilds the daemon around config.yaml as it now stands, which
// is what every "restart to take effect" notice in this panel is asking for.
// A config Eggy could not load comes back as a rejection with the reason and
// nothing restarts, so this is safe to offer as a button.
export function restartEggy(): Promise<CommandResult> {
  return request("/api/restart", { method: "POST" });
}

// Schedules come back as a table like every other list route, so the card
// renders them with DataTable rather than through a projected type.
export function listSchedules(): Promise<CommandResult> {
  return request("/api/schedules");
}

// The watch list is the heartbeat's checklist. It is a document rather than a
// config section, so it has its own routes instead of a ConfigSection: the
// heartbeat reads it live, and saving one needs no restart.
export function getWatchList(): Promise<CommandResult> {
  return request("/api/context/watch");
}

export function saveWatchList(content: string): Promise<CommandResult> {
  return request("/api/context/watch", { method: "POST", body: JSON.stringify({ content }) });
}

export type MemoryDocuments = {
  user: string;
  memory: string;
};

export function getMemoryDocuments(): Promise<MemoryDocuments> {
  return request("/api/context/memory");
}

export function saveMemoryDocument(document: "user" | "memory", content: string): Promise<CommandResult> {
  return request("/api/context/memory", { method: "POST", body: JSON.stringify({ document, content }) });
}

// SOUL.md, Eggy's identity, shared by everyone. Read as a turn reads it --
// the built-in soul when nobody has written one -- and saved whole. Saving
// nothing resets it to the built-in soul.
export function getSoul(): Promise<CommandResult> {
  return request("/api/context/soul");
}

export function saveSoul(content: string): Promise<CommandResult> {
  return request("/api/context/soul", { method: "POST", body: JSON.stringify({ content }) });
}

export function cancelSchedule(id: string): Promise<CommandResult> {
  return request(`/api/schedules/${encodeURIComponent(id)}`, { method: "DELETE" });
}

// A replied-to passage. The backend decides how the model sees it (one
// format shared with Telegram replies); the web only says what was quoted
// and whether it was Eggy's own message.
export type ChatQuote = { text: string; own_message: boolean };

// A file sent with a message: its bytes as base64, which the server sniffs
// and holds to the same list a Telegram upload is held to.
export type ChatUpload = { name: string; media_type: string; data: string };

export function sendChatMessage(threadId: string, text: string, quote: ChatQuote | null = null, files: ChatUpload[] = []): Promise<CommandResult> {
  return request(`/api/chat/threads/${encodeURIComponent(threadId)}/send`, {
    method: "POST",
    body: JSON.stringify(files.length ? { text, quote, files } : { text, quote }),
  });
}

export function stopChatTurn(threadId: string): Promise<CommandResult> {
  return request(`/api/chat/threads/${encodeURIComponent(threadId)}/stop`, { method: "POST", body: "{}" });
}

export function approveChatDecision(approvalId: string, approved: boolean): Promise<CommandResult> {
  return request("/api/chat/approve", { method: "POST", body: JSON.stringify({ approval_id: approvalId, approved }) });
}

export function getChatHistory(threadId: string): Promise<CommandResult> {
  return request(`/api/chat/threads/${encodeURIComponent(threadId)}/history`);
}

// A trace is one turn as it actually ran: every model call with the prompt
// that produced it, every tool call with its arguments and its output. It is
// nested rather than tabular, so unlike every list route above these answer
// with JSON documents instead of table_headers/table_rows.
export type TraceSummary = {
  id: string;
  conversation_id: string;
  // Empty until the conversation has been cleared once. Traces group on the
  // conversation and the session together, so /clear starts a new group.
  session?: string;
  channel: string;
  source: string;
  kind: string;
  model: string;
  effort?: string;
  input: string;
  output: string;
  error?: string;
  spans: number;
  started_at: string;
  duration_ms: number;
  complete: boolean;
  total_tokens: number;
  prompt_tokens: number;
  completion_tokens: number;
  cached_prompt_tokens?: number;
  cache_write_tokens?: number;
  cost_usd?: number;
};

export type TraceSpan = {
  sequence: number;
  kind: "model_call" | "tool_call";
  name: string;
  call_id?: string;
  // Request and response are stored as text so a trace records what actually
  // crossed the boundary. They are JSON in practice, and the viewer pretty-
  // prints what parses and shows the rest verbatim.
  request: string;
  response: string;
  error?: string;
  started_at: string;
  duration_ms: number;
  total_tokens?: number;
  prompt_tokens?: number;
  completion_tokens?: number;
  cached_prompt_tokens?: number;
  cache_write_tokens?: number;
  cost_usd?: number;
};

// images are the ids of what the turn drew, served at /api/images/{id}.
export type TraceDetail = { trace: TraceSummary; spans: TraceSpan[]; images?: string[] };

// Tracing switched off leaves the routes unmounted, so the list 404s with the
// mux's own plain-text body rather than with a JSON result. That is a
// different fact from "no turns yet" and the panel says so, which means it
// cannot go through request(): the shared parser would fail on the body
// before the status could be read.
export class TracingDisabledError extends Error {}

export async function listTraces(limit = 50): Promise<TraceSummary[]> {
  const response = await fetch(`/api/traces?limit=${limit}`, { credentials: "same-origin" });
  if (response.status === 401) throw sessionExpired("Not authenticated");
  if (response.status === 404) {
    throw new TracingDisabledError("Tracing is switched off");
  }
  if (!response.ok) {
    throw new Error("Could not load traces");
  }
  const body = (await response.json()) as { traces?: TraceSummary[] };
  return body.traces ?? [];
}

export function getTrace(id: string): Promise<TraceDetail> {
  return request<TraceDetail>(`/api/traces/${encodeURIComponent(id)}`);
}

// --- Finance -------------------------------------------------------------------
//
// Every amount here is text, formatted by the server in the currency's own
// minor unit ("14.50", "1200" for JPY). Nothing in the browser adds, compares
// or converts money: bar lengths and percentages arrive computed.

export type FinanceEntry = {
  id: string;
  kind: string;
  date: string;
  amount: string;
  currency: string;
  category: string;
  merchant: string;
  note: string;
  source: string;
};

export type FinanceEntryList = { entries: FinanceEntry[]; total: number };

// One currency's money for the month. Inflow is income and withdrawals; outflow
// is spending. The change figures are percentages against last month, null when
// last month had nothing to measure from.
export type FinanceFlow = {
  currency: string;
  inflow: string;
  outflow: string;
  invested: string;
  net: string;
  net_invested: string;
  count: number;
  average_day: string;
  average_share: number;
  savings_rate: number | null;
  change: { inflow: number | null; outflow: number | null; invested: number | null; net: number | null };
};

export type FinanceTrendPoint = {
  month: string;
  currency: string;
  inflow: string;
  outflow: string;
  invested: string;
  net: string;
  inflow_share: number;
  outflow_share: number;
};

export type FinanceSpending = {
  currency: string;
  category: string;
  color: string;
  amount: string;
  count: number;
  share: number;
  previous: string;
  change: number | null;
};

export type FinanceDay = { currency: string; day: string; amount: string; share: number };

export type FinanceCategory = { name: string; count: number; color: string };

export type FinanceSummary = {
  month: string;
  from: string;
  to: string;
  currencies: string[];
  default_currency: string;
  palette: string[];
  flows: FinanceFlow[];
  trend: FinanceTrendPoint[];
  spending: FinanceSpending[];
  days: FinanceDay[];
  categories: FinanceCategory[];
  insights: string[];
};

export type FinanceInput = {
  amount: string;
  kind?: string;
  category: string;
  currency?: string;
  date?: string;
  merchant?: string;
  note?: string;
};

// A field left out is left alone; one sent empty clears it.
export type FinancePatch = Partial<FinanceInput>;

// An unset month asks the server for the owner's current one, which is the
// only clock that knows what "this month" means for them.
export function getFinanceSummary(month?: string): Promise<FinanceSummary> {
  return request<FinanceSummary>(`/api/finance/summary${month ? `?month=${encodeURIComponent(month)}` : ""}`);
}

export function getFinanceEntries(
  filter: { from?: string; to?: string; kind?: string; category?: string; q?: string; sort?: string; order?: string; limit?: number; offset?: number } = {},
): Promise<FinanceEntryList> {
  const params = new URLSearchParams();
  for (const [key, value] of Object.entries(filter)) {
    if (value !== undefined && value !== "") params.set(key, String(value));
  }
  const query = params.toString();
  return request<FinanceEntryList>(`/api/finance/entries${query ? `?${query}` : ""}`);
}

export function createFinanceEntry(input: FinanceInput): Promise<FinanceEntry> {
  return request<FinanceEntry>("/api/finance/entries", { method: "POST", body: JSON.stringify(input) });
}

export function updateFinanceEntry(id: string, patch: FinancePatch): Promise<FinanceEntry> {
  return request<FinanceEntry>(`/api/finance/entries/${encodeURIComponent(id)}`, { method: "PATCH", body: JSON.stringify(patch) });
}

export function deleteFinanceEntry(id: string): Promise<FinanceEntry> {
  return request<FinanceEntry>(`/api/finance/entries/${encodeURIComponent(id)}`, { method: "DELETE" });
}

// Colours a category, renames it, or both. A rename into an existing category
// merges the two, and the reply names the category it ended up as.
export function updateFinanceCategory(name: string, change: { color?: string; rename?: string }): Promise<{ name: string }> {
  return request<{ name: string }>(`/api/finance/categories/${encodeURIComponent(name)}`, { method: "PUT", body: JSON.stringify(change) });
}

// Skills are owner-authored Markdown shared by the whole deployment. A row with
// `invalid` set is a file the server could not load; it can be deleted but not
// opened, and the reason is shown instead.
export type SkillRow = { name: string; description: string; disabled: boolean; invalid?: string; source?: string };
export type SkillDetail = { name: string; description: string; body: string; disabled: boolean };
export type SkillInput = { description: string; body: string; disabled: boolean };

export function listSkills(): Promise<SkillRow[]> {
  return request<SkillRow[]>("/api/skills");
}

export function getSkill(name: string): Promise<SkillDetail> {
  return request<SkillDetail>(`/api/skills/${encodeURIComponent(name)}`);
}

export function createSkill(name: string, input: SkillInput): Promise<CommandResult> {
  return request("/api/skills", { method: "POST", body: JSON.stringify({ name, ...input }) });
}

export function updateSkill(name: string, input: SkillInput): Promise<CommandResult> {
  return request(`/api/skills/${encodeURIComponent(name)}`, { method: "PUT", body: JSON.stringify(input) });
}

export function deleteSkill(name: string): Promise<CommandResult> {
  return request(`/api/skills/${encodeURIComponent(name)}`, { method: "DELETE" });
}

// The agent runner: coding runs on allowed repositories. The browser never
// sees a token, a brief's account, or an origin; each run is the panel's view
// of one ports.AgentRun.
export type AgentRun = {
  id: string;
  repository: string;
  brief?: string;
  base_branch: string;
  branch?: string;
  state: string;
  stage?: string;
  question?: string;
  pr_url?: string;
  pr_title?: string;
  draft: boolean;
  failure?: string;
  output?: string;
  used_tokens: number;
  active_seconds: number;
  created_at: string;
  updated_at: string;
};

// One step in a run's record: a state or stage change, a tool call the coding
// model made, or a check's outcome. The text is already redacted by the server.
export type AgentRunStep = {
  seq: number;
  at: string;
  kind: string;
  text: string;
};

export type AgentRepository = {
  name: string;
  enabled: boolean;
  push_access: boolean;
  checks: string[][];
  // Saved, but the running process has not loaded it yet.
  pending: boolean;
  // Still running, but no longer in the config.
  removed: boolean;
  // Pending, removed, or checks edited since startup: all apply on a restart.
  needs_restart: boolean;
};

export type AgentPAT = {
  connected: boolean;
  login?: string;
  generation: number;
  repositories?: Record<string, boolean>;
};

export type AgentStatus = { sandbox_ok: boolean; sandbox_reason: string };

export function getAgentStatus(): Promise<AgentStatus> {
  return request<AgentStatus>("/api/agent-runner/status");
}

export function listAgentRuns(): Promise<AgentRun[]> {
  return request<AgentRun[]>("/api/agent-runner/runs");
}

export function startAgentRun(input: { repository: string; task: string }): Promise<AgentRun> {
  return request<AgentRun>("/api/agent-runner/runs", { method: "POST", body: JSON.stringify(input) });
}

export function listAgentRunSteps(id: string): Promise<AgentRunStep[]> {
  return request<AgentRunStep[]>(`/api/agent-runner/runs/${encodeURIComponent(id)}/steps`);
}

// deleteAgentRun removes a finished run and its steps. The server refuses a run
// still in progress, and says so in the message the page shows.
export function deleteAgentRun(id: string): Promise<{ deleted: boolean }> {
  return request<{ deleted: boolean }>(`/api/agent-runner/runs/${encodeURIComponent(id)}`, { method: "DELETE" });
}

export function cancelAgentRun(id: string): Promise<AgentRun> {
  return request<AgentRun>(`/api/agent-runner/runs/${encodeURIComponent(id)}/cancel`, { method: "POST" });
}

export function answerAgentRun(id: string, text: string): Promise<AgentRun> {
  return request<AgentRun>(`/api/agent-runner/runs/${encodeURIComponent(id)}/answer`, { method: "POST", body: JSON.stringify({ text }) });
}

export function listAgentRepos(): Promise<AgentRepository[]> {
  return request<AgentRepository[]>("/api/agent-runner/repos");
}

export function setAgentRepoEnabled(name: string, enabled: boolean): Promise<AgentRepository[]> {
  return request<AgentRepository[]>(`/api/agent-runner/repos/${encodeURIComponent(name)}`, { method: "POST", body: JSON.stringify({ enabled }) });
}

export function getAgentPAT(): Promise<AgentPAT> {
  return request<AgentPAT>("/api/agent-runner/pat");
}

export function setAgentPAT(token: string): Promise<AgentPAT> {
  return request<AgentPAT>("/api/agent-runner/pat", { method: "PUT", body: JSON.stringify({ token }) });
}

export function deleteAgentPAT(): Promise<AgentPAT> {
  return request<AgentPAT>("/api/agent-runner/pat", { method: "DELETE" });
}

export function setRepositoryChecks(name: string, checks: string[][]): Promise<CommandResult> {
  return request<CommandResult>(`/api/config/repositories/${encodeURIComponent(name)}/checks`, { method: "POST", body: JSON.stringify({ checks }) });
}

export function addAgentRepository(input: { name: string; clone_url: string; base_branch: string }): Promise<CommandResult> {
  return request<CommandResult>("/api/agent-runner/repositories", { method: "POST", body: JSON.stringify(input) });
}

export function removeAgentRepository(name: string): Promise<CommandResult> {
  return request<CommandResult>(`/api/agent-runner/repositories/${encodeURIComponent(name)}`, { method: "DELETE" });
}

// The enable review: connect once and list the tools the server advertises. A
// 409 carries restart or login, which the dialog turns into an instruction.
export type MCPToolPreview = { name: string; description: string };
export type MCPPreviewResult = { tools: MCPToolPreview[] };

export function previewMCPServer(name: string): Promise<MCPPreviewResult> {
  return request<MCPPreviewResult>(`/api/config/mcp/${encodeURIComponent(name)}/preview`, { method: "POST" });
}

// Enabling is a trust decision, so the owner's choice of which tools need
// approval is saved in the same write as enabling the server.
// tools is every tool the owner reviewed. It is saved as the server's include
// filter, so a tool the server adds later stays off until it is reviewed again.
export function setMCPApproval(name: string, enabled: boolean, requireApproval: string[], tools: string[]): Promise<CommandResult> {
  return request(`/api/config/mcp/${encodeURIComponent(name)}/approval`, {
    method: "PUT",
    body: JSON.stringify({ enabled, require_approval: requireApproval, tools }),
  });
}

// --- EggyFlow ------------------------------------------------------------------
// Recordings are private per account. Capture parts are uploaded as raw audio
// with the session CSRF header, not through request()'s JSON Content-Type.
export type EggyFlowRecording = {
  id: string;
  title: string;
  context: string;
  template: string;
  language: string;
  provider: string;
  model: string;
  status: "draft" | "recording" | "interrupted" | "finalizing" | "queued" | "transcribing" | "summarizing" | "ready" | "failed";
  audio_mime: string;
  audio_bytes: number;
  audio_seconds: number;
  error?: string;
  summary_error?: string;
  created_at: string;
  updated_at: string;
};

export type EggyFlowSegment = { start_ms: number; end_ms: number; speaker: string; text: string; part_index: number };
export type EggyFlowSpeaker = { part_index: number; local_speaker: number; canonical_id: string; display_name: string };
export type EggyFlowArtifact = { body: string; model_alias: string; cost_usd: number; created_at: string };
export type EggyFlowDetail = {
  recording: EggyFlowRecording;
  segments: EggyFlowSegment[];
  speakers: EggyFlowSpeaker[];
  parts_done: number;
  parts_total: number;
  prep?: EggyFlowArtifact;
  summary?: EggyFlowArtifact;
  audio_available: boolean;
  total_cost_usd: number;
};

export function listEggyFlowRecordings(): Promise<{ recordings: EggyFlowRecording[] }> {
  return request<{ recordings: EggyFlowRecording[] }>("/api/eggyflow/recordings");
}

export function createEggyFlowRecording(input: { title: string; context: string; template: string; language: string }): Promise<EggyFlowRecording> {
  return request<EggyFlowRecording>("/api/eggyflow/recordings", { method: "POST", body: JSON.stringify(input) });
}

export function getEggyFlowDetail(id: string): Promise<EggyFlowDetail> {
  return request<EggyFlowDetail>(`/api/eggyflow/recordings/${encodeURIComponent(id)}`);
}

export function patchEggyFlowRecording(id: string, input: { title?: string; context?: string; template?: string }): Promise<EggyFlowRecording> {
  return request<EggyFlowRecording>(`/api/eggyflow/recordings/${encodeURIComponent(id)}`, { method: "PATCH", body: JSON.stringify(input) });
}

export function deleteEggyFlowRecording(id: string): Promise<EggyFlowRecording> {
  return request<EggyFlowRecording>(`/api/eggyflow/recordings/${encodeURIComponent(id)}`, { method: "DELETE" });
}

export function finishEggyFlowRecording(id: string): Promise<EggyFlowRecording> {
  return request<EggyFlowRecording>(`/api/eggyflow/recordings/${encodeURIComponent(id)}/finish`, { method: "POST", body: "{}" });
}

export function transcribeEggyFlowRecording(id: string): Promise<EggyFlowRecording> {
  return request<EggyFlowRecording>(`/api/eggyflow/recordings/${encodeURIComponent(id)}/transcribe`, { method: "POST", body: "{}" });
}

export function heartbeatEggyFlow(id: string): Promise<{ ok: boolean }> {
  return request<{ ok: boolean }>(`/api/eggyflow/recordings/${encodeURIComponent(id)}/heartbeat`, { method: "POST", body: "{}" });
}

export function generateEggyFlowPrep(id: string): Promise<EggyFlowArtifact> {
  return request<EggyFlowArtifact>(`/api/eggyflow/recordings/${encodeURIComponent(id)}/prep`, { method: "POST", body: "{}" });
}

// Queues the notes: the worker writes them, so the page polls the recording.
export function generateEggyFlowSummary(id: string): Promise<EggyFlowRecording> {
  return request<EggyFlowRecording>(`/api/eggyflow/recordings/${encodeURIComponent(id)}/summary`, { method: "POST", body: "{}" });
}

export function updateEggyFlowSpeakers(id: string, speakers: EggyFlowSpeaker[]): Promise<{ ok: boolean }> {
  return request<{ ok: boolean }>(`/api/eggyflow/recordings/${encodeURIComponent(id)}/speakers`, { method: "PUT", body: JSON.stringify({ speakers }) });
}

export async function uploadEggyFlowCapture(id: string, seq: number, blob: Blob, mediaType: string): Promise<EggyFlowRecording> {
  const csrf = currentSession()?.csrf;
  const response = await fetch(`/api/eggyflow/recordings/${encodeURIComponent(id)}/capture/${seq}`, {
    method: "PUT",
    credentials: "same-origin",
    headers: {
      "Content-Type": mediaType,
      ...(csrf ? { "X-Eggy-CSRF": csrf } : {}),
    },
    body: blob,
  });
  let body: Record<string, unknown> = {};
  try {
    body = (await response.json()) as Record<string, unknown>;
  } catch {
    // keep empty body for the error message below
  }
  if (response.status === 401) {
    expireSession();
    throw new SessionExpiredError(body.title as string | undefined ?? "Not authenticated");
  }
  if (!response.ok) {
    throw new RequestError((body.title as string) ?? "Could not upload audio", response.status, body);
  }
  return body as unknown as EggyFlowRecording;
}

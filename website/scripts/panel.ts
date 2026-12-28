import { mkdtempSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";

// A throwaway panel for the phone audit and the screenshots: the built eggyd in
// a temporary home, on this machine only, with a scripted model behind it and
// enough in it (chats, spending, a schedule, an approval) that every screen
// has something to draw. It never reads the checkout's .env, so no real
// credential or account is involved, and stopping it deletes the home.
//
//   make build && cd website && bun run panel [port]

const port = Number(process.argv[2] ?? 8099);
// EGGYD names another build of the binary, to compare a change with what was
// there before it.
const binary = process.env.EGGYD ?? join(import.meta.dir, "../../bin/eggyd");
const home = mkdtempSync(join(tmpdir(), "eggy-panel-"));
const origin = `http://localhost:${port}`;
const USER = "demo";
const PASSWORD = "demo-panel-password";

const LONG_REPLY = `Here is the plan for the week, with the pieces that depend on each other first.

1. **Book the train** before Thursday, because the cheaper fare ends then.
2. Confirm the hotel, and ask whether late check-in costs extra.
3. Pack the adapter and the \`usb-c-to-hdmi\` cable.

| Day | Where | Travel | Budget |
| --- | --- | --- | --- |
| Monday | Kyoto, Higashiyama ward | 2 h 15 min by Shinkansen | SGD 240.00 |
| Tuesday | Nara, day trip | 45 min by Kintetsu line | SGD 85.50 |
| Wednesday | Osaka, Namba | 30 min by Hankyu line | SGD 132.00 |

\`\`\`sh
curl --fail --silent https://example.com/a/very/long/path/that/does/not/wrap/on/a/phone | jq '.results[].name'
\`\`\`

The one open question is the return leg. If you leave after 18:00 the last connection is tight, so I would take the earlier train and have dinner at the station.`;

type Wire = { role: string; content?: unknown };
const textOf = (message?: Wire) => (typeof message?.content === "string" ? message.content : JSON.stringify(message?.content ?? ""));
const day = (back: number) => new Date(Date.now() - back * 86_400_000).toISOString().slice(0, 10);

// The scripted model: a call for the asks that seed data, words for the rest.
function answer(messages: Wire[]) {
  const last = messages[messages.length - 1];
  const asked = textOf([...messages].reverse().find((message) => message.role === "user"));
  const call = (name: string, args: unknown) => ({
    role: "assistant",
    content: "",
    tool_calls: [{ id: `call_${Date.now()}`, type: "function", function: { name, arguments: JSON.stringify(args) } }],
  });
  if (last?.role !== "tool") {
    if (asked.includes("[seed:finance]"))
      return call("finance", {
        action: "log",
        entries: [
          { amount: "14.50", category: "food", merchant: "Tiong Bahru Bakery", date: day(0) },
          { amount: "86.20", category: "groceries", merchant: "FairPrice Xtra", date: day(1) },
          { amount: "1240.00", category: "travel", merchant: "Singapore Airlines", date: day(3) },
          { amount: "5200.00", kind: "income", category: "other", merchant: "Salary", date: day(5) },
        ],
      });
    if (asked.includes("[seed:schedule]"))
      return call("schedule", { action: "create", kind: "reminder", cron: "0 9 * * 1", instruction: "Send the weekly summary to the family, with the train times" });
  }
  return { role: "assistant", content: last?.role === "tool" ? "Done." : asked.includes("[short]") ? "Sure, that works." : LONG_REPLY };
}

const model = Bun.serve({
  hostname: "127.0.0.1",
  port: 0,
  async fetch(request) {
    if (new URL(request.url).pathname.endsWith("/models")) return Response.json({ data: [{ id: "demo-model" }, { id: "demo-model-with-a-long-name-2026" }] });
    const body = (await request.json()) as { messages: Wire[] };
    // Long enough for the typing state to be seen, short enough to wait for.
    await Bun.sleep(400);
    const message = answer(body.messages);
    return Response.json({
      id: "demo",
      choices: [{ index: 0, message, finish_reason: "tool_calls" in message ? "tool_calls" : "stop" }],
      usage: { prompt_tokens: 900, completion_tokens: 120, total_tokens: 1020 },
    });
  },
});

writeFileSync(
  join(home, "config.yaml"),
  `server:
  listen: "127.0.0.1:${port}"
  public_base_url: "${origin}"
data_dir: "${home}"
accounts:
  - id: ${USER}
  - id: partner
web:
  password_account_id: ${USER}
agent:
  default_model: demo
  timezone: Asia/Singapore
providers:
  demo:
    adapter: openai_compatible
    base_url: "http://127.0.0.1:${model.port}/v1"
    api_key_env: DEMO_API_KEY
models:
  demo:
    provider: demo
    model: demo-model
    reasoning_efforts: ["low", "medium", "high"]
runner:
  root: "${home}/runs"
  timeout: 5m
  retention: 30m
  max_output_bytes: 1048576
  allowed_env: ["PATH"]
finance:
  enabled: true
marketplace:
  enabled: true
tracing:
  enabled: true
`,
  { mode: 0o600 },
);
writeFileSync(join(home, ".env"), "", { mode: 0o600 });

const eggyd = Bun.spawn([binary], {
  cwd: home,
  // A short list rather than this shell's environment, which may hold keys.
  env: {
    PATH: process.env.PATH ?? "",
    HOME: home,
    TMPDIR: process.env.TMPDIR ?? "/tmp",
    EGGY_HOME: home,
    EGGY_ENV_FILE: join(home, ".env"),
    EGGY_CONFIG: join(home, "config.yaml"),
    EGGY_UI_USER_EMAIL: `${USER}@example.com`,
    EGGY_UI_PASSWORD: PASSWORD,
    EGGY_ENCRYPTION_KEY: "MDEyMzQ1Njc4OWFiY2RlZjAxMjM0NTY3ODlhYmNkZWY=",
    DEMO_API_KEY: "demo-key",
  },
  stdout: Bun.file(join(home, "eggyd.log")),
  stderr: Bun.file(join(home, "eggyd.err")),
});

function stop(code: number) {
  eggyd.kill();
  model.stop(true);
  rmSync(home, { recursive: true, force: true });
  process.exit(code);
}
process.on("SIGINT", () => stop(0));
process.on("SIGTERM", () => stop(0));

async function fail(why: string) {
  console.error(why);
  console.error(await Bun.file(join(home, "eggyd.err")).text());
  console.error((await Bun.file(join(home, "eggyd.log")).text()).slice(-3000));
  stop(1);
}

let ready = false;
for (let attempt = 0; attempt < 60 && !ready; attempt++) {
  if (eggyd.exitCode !== null) await fail("eggyd stopped before it was ready");
  await Bun.sleep(250);
  ready = await fetch(`${origin}/readyz`).then((response) => response.ok, () => false);
}
if (!ready) await fail("eggyd did not become ready");

// Seeding goes through the panel's own API, as the page does it.
const signedIn = await fetch(`${origin}/api/login`, {
  method: "POST",
  headers: { "Content-Type": "application/json", Origin: origin },
  body: JSON.stringify({ username: USER, password: PASSWORD }),
});
const cookie = (signedIn.headers.get("set-cookie") ?? "").split(";")[0];
if (!signedIn.ok || !cookie) await fail(`could not sign in: ${signedIn.status}`);
const session = (await (await fetch(`${origin}/api/session`, { headers: { Cookie: cookie } })).json()) as { csrf: string };

async function api(method: string, path: string, body?: unknown) {
  const response = await fetch(origin + path, {
    method,
    headers: { "Content-Type": "application/json", Origin: origin, Cookie: cookie, "X-Eggy-CSRF": session.csrf },
    body: body === undefined ? undefined : JSON.stringify(body),
  });
  if (!response.ok) await fail(`${method} ${path}: ${response.status} ${await response.text()}`);
  return response.json();
}

for (const texts of [
  ["Log this week's spending [seed:finance]"],
  ["Is Tuesday free? [short]"],
  ["Remind me about the weekly summary [seed:schedule]"],
  ["Plan a week in Kansai for two people", "What changes if it rains on Tuesday?", "And with a toddler?"],
]) {
  const { id } = (await api("POST", "/api/chat/threads", {})) as { id: string };
  for (const text of texts) {
    await api("POST", `/api/chat/threads/${id}/send`, { text, quote: null });
    // One turn at a time: wait for its reply to be recorded. The schedule
    // turn stops at its approval, which is what it is there for.
    for (let attempt = 0; attempt < 24; attempt++) {
      await Bun.sleep(250);
      const rows = ((await api("GET", `/api/chat/threads/${id}/history`)) as { table_rows?: string[][] }).table_rows ?? [];
      if (rows.length > 0 && rows[rows.length - 1][0] !== "user" && rows.filter((row) => row[0] === "user").length === texts.indexOf(text) + 1) break;
    }
  }
}
await api("POST", "/api/context/watch", { content: "- The Kyoto ryokan's cancellation date\n- Passport renewal, due in March" });

console.log(`Panel ready at ${origin}
  export EGGY_AUDIT_USER=${USER} EGGY_AUDIT_PASSWORD=${PASSWORD}
Stop it with Ctrl-C.`);
await eggyd.exited;
await fail("eggyd stopped");

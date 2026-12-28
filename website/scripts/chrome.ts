// A headless Chrome driven over the DevTools protocol, shared by the phone
// audit and the screenshot script. No browser library: the handful of calls
// both need is a WebSocket and a counter.

const chromePath = process.env.CHROME ?? "/Applications/Google Chrome.app/Contents/MacOS/Google Chrome";

// Tab is one page. Tabs of a browser share its cookies, so signing in once
// signs them all in: a sign-in per tab would trip the panel's login throttle.
export type Tab = {
  send: (method: string, params?: Record<string, unknown>) => Promise<unknown>;
  evaluate: (expression: string) => Promise<unknown>;
  // goto opens a page and waits for it to settle.
  goto: (url: string) => Promise<void>;
  settle: () => Promise<void>;
  screenshot: (path: string) => Promise<void>;
  close: () => Promise<void>;
};

export type Browser = {
  // tab opens a page of a size, running script (when given) before the app on
  // every load.
  tab: (size: { width: number; height: number; mobile: boolean }, script?: string) => Promise<Tab>;
  close: () => void;
};

// The page has settled when nothing in it has changed, no request has landed
// and no one-shot animation is running for QUIET_MS. A page that never goes
// quiet is measured as it is after SETTLE_MAX_MS.
const QUIET_MS = 400;
const SETTLE_MAX_MS = 6000;
const SETTLE = `new Promise((resolve) => {
  const started = performance.now();
  let last = started;
  let requests = -1;
  const observer = new MutationObserver(() => { last = performance.now(); });
  observer.observe(document, { subtree: true, childList: true, attributes: true, characterData: true });
  const timer = setInterval(() => {
    const now = performance.now();
    const seen = performance.getEntriesByType('resource').length;
    const moving = document.getAnimations().some((a) => a.playState === 'running' && a.timeline === document.timeline && a.effect && a.effect.getComputedTiming().iterations !== Infinity);
    if (seen !== requests || moving || document.readyState !== 'complete') { requests = seen; last = now; }
    if (now - last < ${QUIET_MS} && now - started < ${SETTLE_MAX_MS}) return;
    clearInterval(timer);
    observer.disconnect();
    resolve(true);
  }, 50);
})`;

export async function launch(): Promise<Browser> {
  const port = 9300 + Math.floor(Math.random() * 600);
  const profile = `${process.env.TMPDIR ?? "/tmp"}/eggy-chrome-${port}`;
  const chrome = Bun.spawn(
    [
      chromePath,
      "--headless=new",
      "--disable-gpu",
      "--no-first-run",
      // Tabs run side by side, and one behind another must not be slowed.
      "--disable-background-timer-throttling",
      "--disable-renderer-backgrounding",
      "--disable-backgrounding-occluded-windows",
      `--user-data-dir=${profile}`,
      `--remote-debugging-port=${port}`,
      "about:blank",
    ],
    { stdout: "ignore", stderr: "ignore" },
  );
  const api = `http://127.0.0.1:${port}/json`;
  let up = false;
  for (let attempt = 0; attempt < 100 && !up; attempt++) {
    await Bun.sleep(100);
    up = await fetch(`${api}/version`).then((response) => response.ok, () => false);
  }
  if (!up) {
    chrome.kill();
    console.error(`Could not reach Chrome at ${chromePath}`);
    process.exit(2);
  }

  const sockets: WebSocket[] = [];
  return {
    async tab({ width, height, mobile }, script) {
      const target = (await (await fetch(`${api}/new?about:blank`, { method: "PUT" })).json()) as { id: string; webSocketDebuggerUrl: string };
      const ws = new WebSocket(target.webSocketDebuggerUrl);
      sockets.push(ws);
      let nextId = 0;
      const pending = new Map<number, (message: unknown) => void>();
      ws.onmessage = (event) => {
        const message = JSON.parse(String(event.data));
        pending.get(message.id)?.(message);
        pending.delete(message.id);
      };
      await new Promise((resolve) => (ws.onopen = resolve));
      const send = (method: string, params: Record<string, unknown> = {}) =>
        new Promise<unknown>((resolve) => {
          const id = ++nextId;
          pending.set(id, resolve);
          ws.send(JSON.stringify({ id, method, params }));
        });
      // The reply nests the evaluated value one level down: message.result.result.value.
      const evaluate = async (expression: string) => {
        const reply = (await send("Runtime.evaluate", { expression, returnByValue: true, awaitPromise: true })) as {
          result?: { result?: { value?: unknown }; exceptionDetails?: { text: string; exception?: { description?: string } } };
        };
        const thrown = reply.result?.exceptionDetails;
        if (thrown) throw new Error(thrown.exception?.description ?? thrown.text);
        return reply.result?.result?.value;
      };
      // A page mid-navigation has no context to wait in, so a failed wait is
      // tried again in the page that replaced it.
      const settle = async () => {
        for (let attempt = 0; attempt < 5; attempt++) {
          if ((await evaluate(SETTLE).catch(() => false)) === true) return;
          await Bun.sleep(100);
        }
      };

      await send("Page.enable");
      await send("Emulation.setFocusEmulationEnabled", { enabled: true });
      await send("Emulation.setDeviceMetricsOverride", { width, height, deviceScaleFactor: 2, mobile });
      if (mobile) {
        // A phone's pointer is a finger, so the touch-only rules (the 44 px hit
        // areas in index.css) apply to what is measured.
        await send("Emulation.setTouchEmulationEnabled", { enabled: true, maxTouchPoints: 5 });
      }
      if (script) await send("Page.addScriptToEvaluateOnNewDocument", { source: script });

      return {
        send,
        evaluate,
        settle,
        async goto(url) {
          await send("Page.navigate", { url });
          await settle();
        },
        async screenshot(path) {
          const shot = (await send("Page.captureScreenshot", { format: "png" })) as { result: { data: string } };
          await Bun.write(path, Buffer.from(shot.result.data, "base64"));
        },
        async close() {
          await fetch(`${api}/close/${target.id}`);
          ws.close();
        },
      };
    },
    close() {
      for (const ws of sockets) ws.close();
      chrome.kill();
      Bun.spawnSync(["rm", "-rf", profile]);
    },
  };
}

// signIn signs the browser in with EGGY_AUDIT_USER and EGGY_AUDIT_PASSWORD
// when both are set, so the pages behind the session are reached too. A
// refused sign-in stops the run: measuring the sign-in page once per screen
// would pass while checking nothing. It returns the running features.
export async function signIn(browser: Browser, origin: string): Promise<string[]> {
  const username = process.env.EGGY_AUDIT_USER;
  const password = process.env.EGGY_AUDIT_PASSWORD;
  const tab = await browser.tab({ width: 390, height: 844, mobile: true });
  await tab.goto(origin + "/");
  if (username && password) {
    const status = await tab.evaluate(
      `fetch('/api/login', { method: 'POST', credentials: 'same-origin', headers: { 'Content-Type': 'application/json' }, body: ${JSON.stringify(JSON.stringify({ username, password }))} }).then((r) => r.status)`,
    );
    if (status !== 200) {
      browser.close();
      console.error(`Could not sign in to ${origin} as ${username}: ${status}`);
      process.exit(2);
    }
  }
  return JSON.parse((await tab.evaluate(`fetch('/api/session').then((r) => r.ok ? r.json() : {}).then((s) => JSON.stringify(s.features ?? []))`)) as string);
}

// inParallel runs jobs a few at a time, enough to be quick without a tab
// waiting on the machine for long enough to change what it measures.
export async function inParallel<T>(jobs: T[], limit: number, run: (job: T) => Promise<void>): Promise<void> {
  const queue = [...jobs];
  await Promise.all(
    Array.from({ length: Math.min(limit, queue.length) }, async () => {
      for (let job = queue.shift(); job !== undefined; job = queue.shift()) await run(job);
    }),
  );
}

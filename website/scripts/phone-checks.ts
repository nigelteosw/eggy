import { openScreen, tap, type Screen } from "./audit-pages";
import type { Tab } from "./chrome";

// What a still page cannot show: whether a phone screen flashes as it loads
// and as a message is sent, whether the keyboard covers what is being typed
// in, whether a menu opens where it can be reached, and whether a scroll
// moves the thing under the finger. mobile-audit.ts runs them.

// The keyboard's height on a 390 x 844 iPhone, with its suggestion bar.
const KEYBOARD = 336;

// PHONE runs before the app. It stands in for the parts of a phone headless
// Chrome does not have, and records what is only visible in passing.
//
// iOS opens the keyboard over a layout that keeps its height and shrinks only
// the visual viewport, so the page is given a visual viewport that can do that.
export const PHONE = `(() => {
  const visual = new EventTarget();
  let keyboard = 0;
  Object.defineProperties(visual, {
    height: { get: () => innerHeight - keyboard }, width: { get: () => innerWidth }, scale: { get: () => 1 },
    pageTop: { get: () => 0 }, pageLeft: { get: () => 0 }, offsetTop: { get: () => 0 }, offsetLeft: { get: () => 0 },
  });
  Object.defineProperty(window, 'visualViewport', { value: visual });
  const phone = { shifts: [], entrances: [], passing: [], keyboard(height) { keyboard = height; visual.dispatchEvent(new Event('resize')); } };
  window.__phone = phone;
  new PerformanceObserver((list) => {
    for (const entry of list.getEntries()) {
      const node = entry.sources.map((source) => source.node).find((node) => node && node.nodeType === 1);
      phone.shifts.push({ value: entry.value, at: entry.startTime, what: node ? (node.textContent || node.tagName).trim().slice(0, 40) : '' });
    }
  }).observe({ type: 'layout-shift', buffered: true });
  document.addEventListener('animationstart', (event) => {
    const message = event.target.closest?.('[data-message-id]');
    if (message === event.target) phone.entrances.push(message.textContent.trim().slice(0, 40));
  }, true);
  // Every screen drawn on the way to the one that stays, by the words in its
  // work area.
  let last = '';
  const look = () => {
    const text = [...document.querySelectorAll('main, .app-canvas')].filter((el) => el.checkVisibility()).map((el) => el.innerText).join(' ').replace(/\\s+/g, ' ').trim().slice(0, 80);
    if (text !== last) { last = text; phone.passing.push(text); }
    requestAnimationFrame(look);
  };
  look();
})()`;

// A shift this large is the page visibly jumping; it is the "good" bound of
// the Cumulative Layout Shift metric.
const MAX_SHIFT = 0.1;

// checkLoad opens a screen on a slow connection, where whatever the page draws
// before its data arrives is on show long enough to be seen.
export async function checkLoad(tab: Tab, origin: string, screen: Screen): Promise<string[]> {
  await tab.send("Network.enable");
  await tab.send("Network.emulateNetworkConditions", { offline: false, latency: 150, downloadThroughput: 1_000_000, uploadThroughput: 500_000 });
  await tab.goto(origin + screen.path);
  const { shifts, passing } = JSON.parse((await tab.evaluate("JSON.stringify(__phone)")) as string) as { shifts: { value: number; what: string }[]; passing: string[] };
  const problems: string[] = [];
  const total = shifts.reduce((sum, shift) => sum + shift.value, 0);
  if (total > MAX_SHIFT) {
    const worst = shifts.reduce((a, b) => (b.value > a.value ? b : a));
    problems.push(`jumps while loading: shift ${total.toFixed(2)}, most of it "${worst.what}"`);
  }
  if (passing.some((text) => text.startsWith("Select a chat")) && !passing[passing.length - 1].startsWith("Select a chat")) problems.push('flashes "Select a chat" before the chat');
  return problems;
}

// checkSend sends a message in the open chat: it stays on screen, once, from
// the tap to the reply.
export async function checkSend(tab: Tab, origin: string): Promise<string[]> {
  await tab.goto(`${origin}/`);
  const problems: string[] = [];
  const text = "Does this flash? [short]";
  await tab.evaluate(`(() => {
    __phone.entrances.length = 0;
    __before = [...document.querySelectorAll('[data-message-id]')];
    const field = document.querySelector('textarea[aria-label="Message"]');
    Object.getOwnPropertyDescriptor(HTMLTextAreaElement.prototype, 'value').set.call(field, ${JSON.stringify(text)});
    field.dispatchEvent(new Event('input', { bubbles: true }));
  })()`);
  await tap(tab, "Send message");
  await Bun.sleep(1500);
  await tab.settle();
  const { entrances, kept } = JSON.parse((await tab.evaluate("JSON.stringify({ entrances: __phone.entrances, kept: __before.every((el) => el.isConnected) })")) as string) as { entrances: string[]; kept: boolean };
  const drawn = entrances.filter((entrance) => entrance.startsWith(text.slice(0, 20))).length;
  if (drawn !== 1) problems.push(`a sent message is drawn in ${drawn} times, not once`);
  if (!kept) problems.push("earlier messages are redrawn when a reply arrives");
  return problems;
}

// checkOpenChat holds that a chat opens at its latest message, not by
// scrolling there from the first.
export async function checkOpenChat(tab: Tab, origin: string): Promise<string[]> {
  await tab.goto(`${origin}/home`);
  await tap(tab, "Open sidebar");
  const seen = JSON.parse(
    (await tab.evaluate(`new Promise((resolve) => {
      const row = [...document.querySelectorAll('[data-chat-list] button')].find((el) => el.textContent.startsWith('Plan a week'));
      if (!row) return resolve('null');
      row.click();
      const gaps = [];
      const started = performance.now();
      const look = () => {
        const list = document.querySelector('[data-message-id]')?.closest('.overflow-y-auto');
        if (list) gaps.push(Math.round(list.scrollHeight - list.scrollTop - list.clientHeight));
        if (performance.now() - started < 1500) requestAnimationFrame(look); else resolve(JSON.stringify(gaps));
      };
      look();
    })`)) as string,
  ) as number[] | null;
  if (!seen?.length) return ["the demo chat could not be opened"];
  const away = seen.filter((gap) => gap > 2).length;
  return away > 2 ? [`a chat scrolls to its end as it opens: ${away} frames, from ${Math.max(...seen)}px away`] : [];
}

// checkKeyboard edits each field of the open screen with the keyboard up:
// the field, and any bar that carries its Save, must be above it.
export async function checkKeyboard(tab: Tab): Promise<string[]> {
  const measured = (await tab.evaluate(`(async () => {
    document.querySelectorAll('details').forEach((details) => { details.open = true; });
    const problems = new Set();
    const frame = () => new Promise((resolve) => setTimeout(resolve, 60));
    const name = (el) => el.getAttribute('aria-label') || el.labels?.[0]?.textContent.trim().slice(0, 40) || el.placeholder || el.id || el.tagName.toLowerCase();
    const fields = [...document.querySelectorAll('textarea, input:not([type=checkbox]):not([type=radio]):not([type=range]):not([type=file])')].filter((el) => el.checkVisibility() && !el.matches(':disabled') && !el.readOnly && !el.closest('[inert]'));
    for (const field of fields) {
      if (!field.isConnected) continue;
      __phone.keyboard(0);
      await frame();
      field.scrollIntoView({ block: 'end' });
      field.focus();
      field.dispatchEvent(new Event('input', { bubbles: true }));
      __phone.keyboard(${KEYBOARD});
      await frame(); await frame();
      const floor = visualViewport.height;
      const box = field.getBoundingClientRect();
      // A field taller than the space left shows its top.
      const bars = [...document.querySelectorAll('.fixed, [data-save-bar]')].filter((el) => el.checkVisibility() && el.getBoundingClientRect().height < 200);
      const top = Math.min(floor, ...bars.map((bar) => bar.getBoundingClientRect().top));
      if (Math.min(box.bottom, box.top + 44) > top + 1) problems.add('the keyboard covers the field "' + name(field) + '": ' + Math.round(box.top) + ' of ' + Math.round(top));
      for (const bar of bars) if (bar.getBoundingClientRect().bottom > floor + 1) problems.add('the keyboard covers the bar "' + bar.textContent.trim().slice(0, 30) + '"');
      field.blur();
    }
    __phone.keyboard(0);
    return JSON.stringify([...problems]);
  })()`)) as string;
  return JSON.parse(measured);
}

// checkReach opens every menu of the open screen and measures whether its
// items can be tapped where they are drawn; and holds that the page itself
// never scrolls, since the app's own regions do.
export async function checkReach(tab: Tab): Promise<string[]> {
  const measured = (await tab.evaluate(`(async () => {
    const problems = new Set();
    const wait = () => new Promise((resolve) => setTimeout(resolve, 250));
    if (document.scrollingElement.scrollHeight > innerHeight + 1) problems.add('the page scrolls behind the app: ' + document.scrollingElement.scrollHeight + 'px');
    const label = (el) => (el.getAttribute('aria-label') || el.textContent || '').trim().slice(0, 40);
    const triggers = [...document.querySelectorAll('[aria-haspopup], [aria-label^="Actions for"]')].filter((el) => el.checkVisibility() && !el.matches(':disabled') && !el.closest('[inert]'));
    for (const trigger of triggers) {
      if (!trigger.isConnected) continue;
      trigger.scrollIntoView({ block: 'nearest' });
      const before = new Set(document.querySelectorAll('button, [role^=menuitem]'));
      trigger.click();
      await wait();
      for (const item of document.querySelectorAll('button, [role^=menuitem]')) {
        if (before.has(item) || !item.checkVisibility()) continue;
        const box = item.getBoundingClientRect();
        const hit = document.elementFromPoint(box.left + box.width / 2, box.top + box.height / 2);
        if (!hit || !(item.contains(hit) || hit.contains(item))) problems.add('"' + label(item) + '" in the menu of "' + label(trigger) + '" cannot be reached');
      }
      if (trigger.isConnected) trigger.click();
      await wait();
    }
    return JSON.stringify([...problems]);
  })()`)) as string;
  return JSON.parse(measured);
}

// A second look at the drawer, which is a screen of its own on a phone.
export async function openDrawer(tab: Tab, origin: string): Promise<void> {
  await openScreen(tab, origin, { name: "drawer", path: "/", taps: ["Open sidebar"] });
}

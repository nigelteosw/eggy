import { auditPages, auditScreens, openScreen } from "./audit-pages";
import { inParallel, launch, signIn } from "./chrome";
import { PHONE, checkKeyboard, checkLoad, checkOpenChat, checkReach, checkSend, openDrawer } from "./phone-checks";

// Checks the panel at a phone width in headless Chrome and fails on any of the
// rules a small screen must keep: no sideways page scroll, no hit area under
// 44 px, no editable field under 16 px (iOS zooms on focus below it), no text
// spilling out of the box it sits in, and nothing that flashes, sits under the
// keyboard, opens out of reach or traps a scroll (phone-checks.ts). Every
// screen is measured in both themes. It needs a running panel and Chrome;
// tests/mobile-audit.test.ts runs it under bun test when EGGY_AUDIT_URL names
// one, and checks on every run that the page list covers every screen.
//
// With EGGY_AUDIT_USER and EGGY_AUDIT_PASSWORD set it signs in first, so the
// pages behind the session are measured too. `bun run panel` starts a panel
// with enough in it to measure; sending a message needs that one's model.
//
//   bun run audit:mobile [url] [width]

const url = process.argv[2] ?? "http://localhost:5173/";
const width = Number(process.argv[3] ?? 390);

// The page measures itself: wide elements, small hit areas, small fields, and
// boxes whose text is wider than they are.
//
// Every disclosure is opened first: what sits behind "Configure" or "Advanced
// options" is as much a screen as what shows on arrival, and the boxes in a
// closed one are not the ones a person sees.
const MEASURE = `(() => {
  document.querySelectorAll('details').forEach((details) => { details.open = true; });
  const viewport = document.documentElement.clientWidth;
  const rect = (el) => el.getBoundingClientRect();
  const label = (el) => el.tagName.toLowerCase() + (el.getAttribute('aria-label') ? '[' + el.getAttribute('aria-label') + ']' : '') + (el.textContent ? ' "' + el.textContent.trim().slice(0, 40) + '"' : '');
  const visible = (el) => rect(el).width > 0 && rect(el).height > 0 && el.checkVisibility();
  // What runs past the edge inside a strip or a code block that scrolls
  // sideways is reached by scrolling it, and what is off screen in the closed
  // drawer is not on the page.
  const scrolled = (el) => { for (let at = el.parentElement; at; at = at.parentElement) if (/auto|scroll/.test(getComputedStyle(at).overflowX) && at.scrollWidth > at.clientWidth && rect(at).right <= viewport + 1) return true; return false; };
  const wide = [...document.querySelectorAll('body *')].filter((el) => visible(el) && !el.closest('[inert]') && rect(el).right > viewport + 1 && !scrolled(el)).map((el) => 'overflows: ' + label(el));
  // A checkbox or radio is hit through the label around it, which is what a
  // switch's visually hidden input relies on, so the label is what is measured.
  const target = (el) => (el.matches('input') && el.closest('label')) || el;
  const small = [...document.querySelectorAll('button, a[href], [role="button"], input[type="checkbox"], input[type="radio"]')]
    .filter((el) => { const hit = target(el); return visible(hit) && (rect(hit).width < 44 || rect(hit).height < 44); })
    .map((el) => 'hit area under 44px: ' + label(el) + ' ' + Math.round(rect(el).width) + 'x' + Math.round(rect(el).height));
  const fields = [...document.querySelectorAll('input:not([type=checkbox]):not([type=radio]):not([type=range]), textarea, select')]
    .filter((el) => visible(el) && parseFloat(getComputedStyle(el).fontSize) < 16)
    .map((el) => 'field under 16px: ' + label(el) + ' ' + getComputedStyle(el).fontSize);
  // Spilled text: a box that lets its own text run past its edge. A box that
  // clips (truncate, line-clamp, a scroller) chose to, and an inline element
  // has no box of its own to spill out of, so neither is counted. Only boxes
  // holding text directly are measured, so a wide child is reported once, as
  // itself, rather than again by every ancestor.
  const spilled = [...document.querySelectorAll('body *')]
    .filter((el) => {
      if (!visible(el) || el.clientWidth === 0) return false;
      const style = getComputedStyle(el);
      if (style.display === 'inline' || style.overflowX !== 'visible') return false;
      if (![...el.childNodes].some((node) => node.nodeType === 3 && node.textContent.trim())) return false;
      return el.scrollWidth > el.clientWidth + 1;
    })
    .map((el) => 'text spills out of its box: ' + label(el) + ' ' + el.scrollWidth + '>' + el.clientWidth);
  const sideways = document.documentElement.scrollWidth > viewport;
  return JSON.stringify({ sideways, problems: [...(sideways ? ['page scrolls sideways: ' + document.documentElement.scrollWidth + 'px wide'] : []), ...wide, ...small, ...fields, ...spilled] });
})()`;

const origin = url.replace(/\/$/, "");
const size = { width, height: 844, mobile: true };
const browser = await launch();
const features = await signIn(browser, origin);
const screens = auditScreens(features);

const problems = new Set<string>();
const report = (where: string, found: string[]) => found.forEach((problem) => problems.add(`${where}: ${problem}`));
const jobs: { name: string; run: () => Promise<void> }[] = [];

for (const theme of ["light", "dark"]) {
  for (const screen of screens) {
    jobs.push({
      name: `${screen.name} (${theme})`,
      run: async () => {
        const tab = await browser.tab(size, PHONE);
        await tab.send("Emulation.setEmulatedMedia", { features: [{ name: "prefers-color-scheme", value: theme }] });
        await openScreen(tab, origin, screen);
        report(`${screen.name} (${theme})`, JSON.parse((await tab.evaluate(MEASURE)) as string).problems);
        // Layout is the same in both themes, so what moves is checked in one.
        if (theme === "light") {
          report(screen.name, await checkReach(tab));
          report(screen.name, await checkKeyboard(tab));
        }
        await tab.close();
      },
    });
  }
}
await inParallel(jobs, 4, async (job) => {
  await job.run().catch((error) => report(job.name, [`could not be checked: ${error.message}`]));
});

// Loading and sending are timed, so they run with nothing beside them.
const alone = await browser.tab(size, PHONE);
for (const path of auditPages()) report(path, await checkLoad(alone, origin, { name: path, path, taps: [] }));
const chat = await browser.tab(size, PHONE);
report("chat", await checkOpenChat(chat, origin));
if (process.env.EGGY_AUDIT_SEND) report("chat", await checkSend(chat, origin));
await openDrawer(chat, origin);
report("drawer", JSON.parse((await chat.evaluate(MEASURE)) as string).problems);
report("drawer", await checkReach(chat));
browser.close();

if (problems.size > 0) {
  console.error(`${problems.size} problem(s) at ${width}px on ${origin}:`);
  for (const problem of [...problems].slice(0, 80)) console.error(`  ${problem}`);
  process.exit(1);
}
console.log(`No problems at ${width}px on ${origin} across ${screens.length} screens in both themes`);

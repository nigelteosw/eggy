import { auditScreens, openScreen, tap } from "./audit-pages";
import { inParallel, launch, signIn } from "./chrome";
import { PHONE } from "./phone-checks";

// Screenshots of every screen the phone audit measures, at a phone, a tablet
// and two desktop widths, in both themes, and on the phone the states a still
// page does not show: the drawer open, and the keyboard up. It is for looking,
// not for passing: the audit catches what can be measured, and this shows what
// a change looks like before and after. Needs a running panel and Chrome, like
// the audit.
//
//   bun run screens [url] [outdir] [size...]
//
// With EGGY_AUDIT_USER and EGGY_AUDIT_PASSWORD set it signs in first. Naming
// sizes (phone, tablet, desktop, wide) takes only those.

const url = (process.argv[2] ?? "http://localhost:5173/").replace(/\/$/, "");
const outdir = process.argv[3] ?? "screens";
const only = process.argv.slice(4);

const SIZES = [
  { name: "phone", width: 390, height: 844, mobile: true },
  { name: "tablet", width: 820, height: 1180, mobile: true },
  { name: "desktop", width: 1440, height: 900, mobile: false },
  { name: "wide", width: 2000, height: 1100, mobile: false },
].filter((size) => only.length === 0 || only.includes(size.name));

const browser = await launch();
const screens = auditScreens(await signIn(browser, url));
const jobs = SIZES.flatMap((size) => ["light", "dark"].flatMap((theme) => screens.map((screen) => ({ size, theme, screen }))));
let written = 0;
const failed: string[] = [];

await inParallel(jobs, 4, async ({ size, theme, screen }) => {
  const phone = size.name === "phone";
  const tab = await browser.tab(size, phone ? PHONE : undefined);
  const save = async (name: string) => {
    await tab.screenshot(`${outdir}/${size.name}/${theme}/${name}.png`);
    written++;
  };
  try {
    await tab.send("Emulation.setEmulatedMedia", { features: [{ name: "prefers-color-scheme", value: theme }] });
    await openScreen(tab, url, screen);
    await save(screen.name);
    if (phone) {
      // The first field that can be typed in, edited, with the keyboard up. The
      // screenshot is of the layout, so the keyboard's own area shows as page.
      const typing = await tab.evaluate(`(() => {
        const field = [...document.querySelectorAll('textarea, input:not([type=checkbox]):not([type=radio]):not([type=range]):not([type=file])')].find((el) => el.checkVisibility() && !el.matches(':disabled') && !el.closest('[inert], [data-rail-frame]'));
        if (!field) return false;
        field.focus();
        field.dispatchEvent(new Event('input', { bubbles: true }));
        __phone.keyboard(336);
        return true;
      })()`);
      if (typing) {
        await tab.settle();
        await save(`${screen.name}-keyboard`);
      }
      if (screen.name === "chat") {
        await tab.evaluate("__phone.keyboard(0)");
        await tap(tab, "Open sidebar");
        await save("drawer");
      }
    }
  } catch (error) {
    failed.push(`${size.name} ${theme}: ${(error as Error).message}`);
  } finally {
    await tab.close();
  }
});
browser.close();
console.log(`Wrote ${written} screenshots to ${outdir}/`);
if (failed.length > 0) {
  console.error(failed.join("\n"));
  process.exit(1);
}

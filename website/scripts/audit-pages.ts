import { VIEW_PATHS } from "../src/app/routing";
import { TAB_IDS } from "../src/customize/CustomizePage";
import { runningExtensions } from "../src/extensions";
import { SECTIONS } from "../src/settings/ConfigPage";
import type { Tab } from "./chrome";

// auditPages is every screen a phone reaches by address: each rail view, and
// each Customize tab. Derived from the routes rather than listed, so a new
// screen is measured without anyone remembering to add it.
export function auditPages(): string[] {
  const views = Object.values(VIEW_PATHS);
  const tabs = TAB_IDS.filter((tab) => tab !== "skills").map((tab) => `${VIEW_PATHS.customize}?tab=${tab}`);
  return [...views, ...tabs];
}

// A screen is an address and the controls tapped, by name, to get from there
// to what is measured.
export type Screen = { name: string; path: string; taps: string[] };

// auditScreens adds the screens a phone reaches only by tapping: each settings
// section, and each running extension's page.
export function auditScreens(features: string[]): Screen[] {
  return [
    ...auditPages().map((path) => ({ name: path.replace(/^\//, "").replace(/[/?=]/g, "-") || "chat", path, taps: [] })),
    ...SECTIONS.map((section) => ({ name: `settings-${section.id}`, path: VIEW_PATHS.settings, taps: [section.label] })),
    ...runningExtensions(features).map((extension) => ({ name: `extension-${extension.id}`, path: VIEW_PATHS.home, taps: ["Open sidebar", "Extensions", extension.label] })),
  ];
}

// tap clicks the visible control with this accessible name, or whose text
// starts with it, and reports whether there was one.
export async function tap(tab: Tab, name: string): Promise<boolean> {
  const tapped = await tab.evaluate(`(() => {
    const wanted = ${JSON.stringify(name)};
    const controls = [...document.querySelectorAll('button, a[href], [role="menuitem"], [role="tab"]')].filter((el) => el.checkVisibility() && !el.closest('[inert]'));
    const text = (el) => (el.textContent || '').trim();
    const found = controls.find((el) => el.getAttribute('aria-label') === wanted) || controls.find((el) => text(el) === wanted) || controls.find((el) => text(el).startsWith(wanted));
    found?.click();
    return Boolean(found);
  })()`);
  await tab.settle();
  return tapped === true;
}

// openScreen goes to a screen. A control that is not there is an error: the
// screen left behind would be measured in its place and pass.
export async function openScreen(tab: Tab, origin: string, screen: Screen): Promise<void> {
  await tab.goto(origin + screen.path);
  // On a desktop the rail is open and Settings is a popup, so a control that
  // only a phone has is not missed there.
  for (const name of screen.taps) {
    if (!(await tap(tab, name)) && name !== "Open sidebar") throw new Error(`${screen.name}: nothing to tap called "${name}"`);
  }
}

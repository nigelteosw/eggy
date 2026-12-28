import { expect, test } from "bun:test";
import { VIEW_PATHS } from "../src/app/routing";
import { TAB_IDS } from "../src/customize/CustomizePage";
import { EXTENSIONS } from "../src/extensions";
import { SECTIONS } from "../src/settings/ConfigPage";
import { auditPages, auditScreens } from "../scripts/audit-pages";

// The phone audit measures every screen, so a screen added later cannot skip it.
test("the phone audit covers every view and every Customize tab", () => {
  const pages = auditPages();
  for (const path of Object.values(VIEW_PATHS)) expect(pages).toContain(path);
  for (const tab of TAB_IDS.filter((tab) => tab !== "skills")) expect(pages).toContain(`/customize?tab=${tab}`);
});

// Settings sections and extension pages have no address, so they are reached by
// tapping; they are as easy to leave out, and are held to the same rule.
test("the phone audit covers every settings section and every running extension", () => {
  const names = auditScreens(EXTENSIONS.map((extension) => extension.feature)).map((screen) => screen.name);
  for (const section of SECTIONS) expect(names).toContain(`settings-${section.id}`);
  for (const extension of EXTENSIONS) expect(names).toContain(`extension-${extension.id}`);
  expect(auditScreens([]).some((screen) => screen.name.startsWith("extension-"))).toBe(false);
});

// With a running panel named, the audit itself is part of the run: 390 px, both
// themes, no sideways scroll, no hit area under 44 px, no field under 16 px.
const url = process.env.EGGY_AUDIT_URL;
test.skipIf(!url)(
  "every screen passes the phone audit at 390 px in both themes",
  async () => {
    const run = Bun.spawn(["bun", "scripts/mobile-audit.ts", url!, "390"], { cwd: `${import.meta.dir}/..`, stdout: "pipe", stderr: "pipe", env: process.env });
    const [code, out, err] = await Promise.all([run.exited, new Response(run.stdout).text(), new Response(run.stderr).text()]);
    if (code !== 0) console.error(err || out);
    expect(code).toBe(0);
  },
  180_000,
);

import { expect, test } from "bun:test";
import { createElement } from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { PageHeader } from "../src/components/ui/page-header";
import { SaveBar } from "../src/components/ui/save-bar";

// A page's heading carries the rail's menu button on a phone only, so the
// menu and the title share one row and the work starts at the top.
test("the page heading carries the phone menu button beside the title", () => {
  const html = renderToStaticMarkup(createElement(PageHeader, { title: "Scheduled", onOpenSidebar: () => {}, action: createElement("button", null, "Refresh") }));
  expect(html).toContain('aria-label="Open sidebar"');
  // The rail is a drawer below lg, so the button shows until then.
  expect(html).toContain("lg:hidden");
  expect(html).toContain("Scheduled");
  expect(html).toContain("Refresh");
  expect(renderToStaticMarkup(createElement(PageHeader, { title: "Home" }))).not.toContain("Open sidebar");
});

// The phone's save bar appears only once a form has changes to keep, and never
// on a wide screen where the form's own button is in reach.
test("the save bar shows only while a form has changes, and only below md", () => {
  expect(renderToStaticMarkup(createElement(SaveBar, { dirty: false, saving: false, label: "Save", onSave: () => {} }))).toBe("");
  const html = renderToStaticMarkup(createElement(SaveBar, { dirty: true, saving: false, label: "Save soul", onSave: () => {} }));
  expect(html).toContain("Save soul");
  expect(html).toContain("md:hidden");
  // Above the home indicator, and above the keyboard while it is up.
  expect(html).toContain("var(--safe-bottom)");
  expect(html).toContain("bottom-[var(--keyboard-inset)]");
});

// An extension's page carries the menu button in its own heading row too, so
// no page on a phone opens with a bar holding only the menu.
test("an extension page puts the phone menu beside its title and close control", async () => {
  const { FinancePage } = await import("../src/extensions/finance/FinancePage");
  const html = renderToStaticMarkup(createElement(FinancePage, { onClose: () => {}, onOpenSidebar: () => {} }));
  const header = html.slice(html.indexOf("<header"), html.indexOf("</header>"));
  expect(header).toContain('aria-label="Open sidebar"');
  expect(header).toContain("Finance");
  expect(header).toContain('aria-label="Close Finance"');
});

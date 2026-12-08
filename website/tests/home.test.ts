import { expect, test } from "bun:test";
import { createElement } from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { HomePage } from "../src/chat/HomePage";
import { RestartBar } from "../src/app/RestartBar";
import { pathForView, viewForPath } from "../src/app/routing";

test("home is a destination with its own address", () => {
  expect(pathForView("home")).toBe("/home");
  expect(viewForPath("/home")).toBe("home");
});

test("home says what it is doing while it loads, and offers its three sections", () => {
  const html = renderToStaticMarkup(
    createElement(HomePage, {
      onSessionExpired: () => {},
      onNavigate: () => {},
      onOpenSettings: () => {},
      onNewChat: () => {},
    }),
  );
  expect(html).toContain('aria-label="Loading"');
  expect(html).not.toContain("Next up");
  expect(html).toContain('aria-labelledby="home-watching"');
  expect(html).toContain('aria-labelledby="home-coming-up"');
});

test("the restart bar names the change and offers one action that applies it", () => {
  const html = renderToStaticMarkup(createElement(RestartBar, { onSessionExpired: () => {} }));
  expect(html).toContain("take effect after a restart");
  expect(html).toContain("Restart now");
  expect(html).toContain('role="status"');
});

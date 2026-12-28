import { expect, test } from "bun:test";
import { readFileSync } from "node:fs";
import { join } from "node:path";
import { LOOK_CACHE_KEY, THEME_CACHE_KEY, fontHref, gradientStop, isTheme, lookProperties, resolveTheme } from "../src/lib/theme";

test("system follows the device's preference, and dark and light are fixed", () => {
  expect(resolveTheme("system", true)).toBe("dark");
  expect(resolveTheme("system", false)).toBe("light");
  expect(resolveTheme("dark", false)).toBe("dark");
  expect(resolveTheme("light", true)).toBe("light");
});

test("only the three stored names are themes; anything else falls back to system", () => {
  expect(isTheme("system")).toBe(true);
  expect(isTheme("solarized")).toBe(false);
  expect(isTheme(undefined)).toBe(false);
});

test("the cache key is one stable name the first-paint script can read", () => {
  // index.html repeats this name in a plain script that runs before the app,
  // so it cannot be imported. If it drifts, the page flashes the wrong theme.
  expect(THEME_CACHE_KEY).toBe("eggy.theme");
});

test("the first-paint script reads both cached keys", () => {
  const html = readFileSync(join(import.meta.dir, "../index.html"), "utf8");
  expect(html).toContain(`"${THEME_CACHE_KEY}"`);
  expect(html).toContain(`"${LOOK_CACHE_KEY}"`);
});

test("a look paints only its own palette's tokens and the faces it changes", () => {
  const look = { dark: { primary: "62% 0.15 155" }, text_font: "Inter", code_font: "JetBrains Mono" };
  expect(lookProperties(look, "dark")).toEqual({ "--primary": "62% 0.15 155", "--font-sans": expect.stringContaining('"Inter"') });
  // The light palette has no overrides here, and the default code face needs
  // no property: the stylesheet already sets it.
  expect(Object.keys(lookProperties(look, "light"))).toEqual(["--font-sans"]);
  expect(lookProperties({}, "light")).toEqual({});
});

test("a font request names one family from Google Fonts", () => {
  expect(fontHref("IBM Plex Sans")).toBe("https://fonts.googleapis.com/css2?family=IBM+Plex+Sans:wght@400;700&display=swap");
});

test("a near-grey gradient end takes the accent's hue so OKLCH does not sweep the wheel", () => {
  expect(gradientStop("19.3% 0 0", "79.5")).toBe("oklch(19.3% 0.002 79.5)");
  expect(gradientStop("15.5% 0.006 264.4", "79.5")).toBe("oklch(15.5% 0.006 79.5)");
  expect(gradientStop("79% 0.105 300", "79.5")).toBe("oklch(79% 0.105 300)");
});

// The status bar is painted from these before the app runs. A colour left from
// an older palette shows as a band above the page.
test("index.html's theme colours are the default palettes' backgrounds", () => {
  const html = readFileSync(join(import.meta.dir, "../index.html"), "utf8");
  const themes = JSON.parse(readFileSync(join(import.meta.dir, "../../internal/themes/themes.json"), "utf8"));
  const css = (triple: string) => {
    const [l, c, h] = triple.split(" ");
    const [L, C, H] = [parseFloat(l) / 100, Number(c), (Number(h) * Math.PI) / 180];
    const [a, b] = [C * Math.cos(H), C * Math.sin(H)];
    const [x, y, z] = [L + 0.3963377774 * a + 0.2158037573 * b, L - 0.1055613458 * a - 0.0638541728 * b, L - 0.0894841775 * a - 1.291485548 * b].map((v) => v ** 3);
    return [4.0767416621 * x - 3.3077115913 * y + 0.2309699292 * z, -1.2684380046 * x + 2.6097574011 * y - 0.3413193965 * z, -0.0041960863 * x - 0.7034186147 * y + 1.707614701 * z]
      .map((v) => Math.round((v <= 0.0031308 ? 12.92 * v : 1.055 * v ** (1 / 2.4) - 0.055) * 255).toString(16).padStart(2, "0"))
      .join("")
      .toUpperCase();
  };
  for (const scheme of ["light", "dark"] as const) {
    expect(html).toContain(`media="(prefers-color-scheme: ${scheme})" content="#${css(themes[0][scheme].background)}"`);
  }
});

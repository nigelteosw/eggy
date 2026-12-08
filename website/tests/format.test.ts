import { expect, test } from "bun:test";
import { formatDuration, formatTokens } from "../src/lib/format";

test("durations read the same for a trace span and an agent run", () => {
  expect(formatDuration(320)).toBe("320ms");
  expect(formatDuration(7500)).toBe("7.5s");
  expect(formatDuration(45000)).toBe("45s");
  expect(formatDuration(192000)).toBe("3m 12s");
  expect(formatDuration(119600)).toBe("2m 0s");
  expect(formatDuration(7500000)).toBe("2h 5m");
});

test("token counts are compact", () => {
  expect(formatTokens(950)).toBe("950");
  expect(formatTokens(42000)).toBe("42K");
  expect(formatTokens(1234567)).toBe("1.2M");
});

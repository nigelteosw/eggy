import { expect, test } from "bun:test";
import { displayName, generatePassword, rowStatus, suggestUsername } from "../src/lib/people";

test("a row says the most urgent thing about a person first", () => {
  expect(rowStatus({ password_state: "pending", active_sessions: 3 })).toBe("Password not set");
  expect(rowStatus({ password_state: "set", active_sessions: 0 })).toBe("Hasn't signed in yet");
  expect(rowStatus({ password_state: "set", active_sessions: 1 })).toBe("Signed in on 1 device");
  expect(rowStatus({ password_state: "environment", active_sessions: 2 })).toBe("Signed in on 2 devices");
});

test("a username is suggested from the first word of a name", () => {
  expect(suggestUsername("Lauren Tan")).toBe("lauren");
  expect(suggestUsername("  Zoë  ")).toBe("zoe");
  expect(suggestUsername("O'Brien")).toBe("obrien");
  expect(suggestUsername("")).toBe("");
});

test("a generated password is long enough and different each time", () => {
  const one = generatePassword();
  expect(one.length).toBe(20);
  expect(one.length).toBeGreaterThanOrEqual(12);
  expect(generatePassword()).not.toBe(one);
});

test("a person is called by name first, then username", () => {
  expect(displayName({ id: "lauren", username: "lauren", name: "Lauren Tan" })).toBe("Lauren Tan");
  expect(displayName({ id: "lauren", username: "lt" })).toBe("lt");
});

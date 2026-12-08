import type { AccountRow } from "./api";

// What the People page says about a person, worked out here so it can be read
// and tested without drawing anything.

// displayName is what the page calls someone: their name, else their username.
export function displayName(row: Pick<AccountRow, "name" | "username" | "id">): string {
  return row.name?.trim() || row.username || row.id;
}

// rowStatus is the one thing most worth knowing about a person, most urgent
// first: a setup that failed partway, then someone who never signed in, then
// where they are signed in now.
export function rowStatus(row: Pick<AccountRow, "password_state" | "active_sessions">): string {
  if (row.password_state === "pending") return "Password not set";
  if (row.active_sessions === 0) return "Hasn't signed in yet";
  return `Signed in on ${row.active_sessions} ${row.active_sessions === 1 ? "device" : "devices"}`;
}

// suggestUsername turns a name into a username to start from: the first word,
// lowercased, keeping only what a new username may hold.
export function suggestUsername(name: string): string {
  const first = name.trim().split(/\s+/)[0] ?? "";
  return first
    .normalize("NFKD")
    .toLowerCase()
    .replace(/[^a-z0-9._-]/g, "")
    .slice(0, 64);
}

// generatePassword makes a temporary password in the browser: 20 characters
// from an alphabet without look-alikes, so it survives being read aloud.
const ALPHABET = "abcdefghjkmnpqrstuvwxyzABCDEFGHJKLMNPQRSTUVWXYZ23456789";
export function generatePassword(length = 20): string {
  const bytes = new Uint32Array(length);
  crypto.getRandomValues(bytes);
  return Array.from(bytes, (value) => ALPHABET[value % ALPHABET.length]).join("");
}

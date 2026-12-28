import { expect, test } from "bun:test";
import { reconcile } from "../src/chat/ChatPage";

type Role = "user" | "assistant";
const recorded = (n: number, role: Role, text: string) => ({ id: `history-${n}`, role, text });
const live = (id: string, role: Role, text: string) => ({ id, role, text, live: true });
const ids = (rows: { id: string }[]) => rows.map((row) => row.id);

// A message keeps the row it was first drawn in when history catches up with
// it. A new id would remove the row and draw it in again: a flash each turn.
test("history takes over a sent message and its reply without redrawing them", () => {
  const old = [recorded(0, "user", "hi"), recorded(1, "assistant", "hello")];
  const next = reconcile([...old, recorded(2, "user", "and now?"), recorded(3, "assistant", "done")], [...old, live("a", "user", "and now?"), live("b", "assistant", "done")]);
  expect(ids(next)).toEqual(["history-0", "history-1", "a", "b"]);
  expect(next.some((row) => row.live)).toBe(false);
});

// History is written when a turn ends, so a refetch in the middle of one must
// not lose what was just typed, even when it says what an old message said.
test("a message history does not hold yet stays, even if an earlier one said the same", () => {
  const old = [recorded(0, "user", "yes"), recorded(1, "assistant", "ok")];
  const midTurn = reconcile(old, [...old, live("a", "user", "yes")]);
  expect(ids(midTurn)).toEqual(["history-0", "history-1", "a"]);
  expect(ids(reconcile([...old, recorded(2, "user", "yes")], midTurn))).toEqual(["history-0", "history-1", "a"]);
});

// The server sends a reply's text, then its image, and records them as one.
test("a reply with an image is one row once recorded, whichever arrives first", () => {
  const asked = live("a", "user", "draw a cat");
  const fetched = [recorded(0, "user", "draw a cat"), recorded(1, "assistant", "Here.\n\n[image:1]")];
  expect(ids(reconcile(fetched, [asked, live("b", "assistant", "Here."), live("c", "assistant", "[image:1]")]))).toEqual(["a", "b"]);
  const early = reconcile(fetched, [asked, live("b", "assistant", "Here.")]);
  expect(ids(reconcile(fetched, [...early, live("c", "assistant", "[image:1]")]))).toEqual(["a", "b"]);
});

test("reasoning goes once its reply is recorded, and not before", () => {
  const shown = [live("a", "user", "why?"), live("t", "assistant", "Thinking:\nhmm"), live("b", "assistant", "because")];
  expect(ids(reconcile([], shown))).toEqual(["a", "t", "b"]);
  expect(ids(reconcile([recorded(0, "user", "why?"), recorded(1, "assistant", "because")], shown))).toEqual(["a", "b"]);
});

// A failure notice is never recorded. It belongs under the message that
// failed, not under everything said since.
test("a notice stays beside the message it answers as later turns are recorded", () => {
  const shown = [live("a", "user", "one"), live("n", "assistant", "Sorry, I couldn't answer that."), live("b", "user", "two"), live("c", "assistant", "fine")];
  const next = reconcile([recorded(0, "user", "one"), recorded(1, "user", "two"), recorded(2, "assistant", "fine")], shown);
  expect(ids(next)).toEqual(["a", "n", "b", "c"]);
});

// A reminder is delivered before it is recorded, and answers nothing.
test("an unprompted message stays until history has it", () => {
  const old = [recorded(0, "user", "hi"), recorded(1, "assistant", "hello")];
  const shown = [...old, live("r", "assistant", "Call the bank")];
  expect(ids(reconcile(old, shown))).toEqual(["history-0", "history-1", "r"]);
  expect(ids(reconcile([...old, recorded(2, "assistant", "Call the bank")], shown))).toEqual(["history-0", "history-1", "r"]);
});

test("no two rows share an id, and live steps stand in until the trace has them", () => {
  const activity = { steps: [{ label: "Searching" }], seconds: 3 };
  const next = reconcile([recorded(0, "user", "new"), recorded(1, "assistant", "b")], [{ ...recorded(0, "assistant", "b"), activity }]);
  expect(new Set(ids(next)).size).toBe(2);
  expect(next[1].activity).toEqual(activity);
});

import { expect, test } from "bun:test";
import { reconcile } from "../src/chat/ChatPage";

const row = (id: string, role: "user" | "assistant", text: string) => ({ id, role, text });

// A message keeps the row it was first drawn in when history catches up with
// it. A new id would remove the row and draw it in again: a flash each turn.
test("history takes over a sent message and its reply without redrawing them", () => {
  const shown = [row("history-0", "user", "hi"), row("history-1", "assistant", "hello")];
  const pending = [row("local-1", "user", "and now?"), row("msg-1", "assistant", "done")];
  const fetched = [...shown, row("history-2", "user", "and now?"), row("history-3", "assistant", "done")];
  const next = reconcile(fetched, shown, pending);
  expect(next.history.map((message) => message.id)).toEqual(["history-0", "history-1", "local-1", "msg-1"]);
  expect(next.unrecorded).toEqual([]);
});

// History is written when a turn ends, so a refetch in the middle of one must
// not lose what was just typed, even when it says what an old message said.
test("a message history does not hold yet stays, even if an earlier one said the same", () => {
  const shown = [row("history-0", "user", "yes"), row("history-1", "assistant", "ok")];
  const pending = [row("local-1", "user", "yes")];
  const midTurn = reconcile(shown, shown, pending);
  expect(midTurn.unrecorded).toEqual(pending);
  const after = reconcile([...shown, row("history-2", "user", "yes")], midTurn.history, midTurn.unrecorded);
  expect(after.history.map((message) => message.id)).toEqual(["history-0", "history-1", "local-1"]);
  expect(after.unrecorded).toEqual([]);
});

test("no two rows share an id, and live steps stand in until the trace has them", () => {
  const steps = { steps: [{ label: "Searching" }], seconds: 3 };
  const next = reconcile(
    [row("history-0", "user", "new"), row("history-1", "assistant", "b")],
    [{ ...row("history-0", "assistant", "b"), activity: steps }],
    [],
  );
  expect(new Set(next.history.map((message) => message.id)).size).toBe(2);
  expect(next.history[1].activity).toEqual(steps);
});

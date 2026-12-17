import { CACHE, recall, remember } from "../lib/cache";
import { SkeletonRows } from "../components/ui/skeleton";
import { PageShell } from "../components/ui/page-shell";
import { EmptyNote, greeting } from "../components/ui/voice";
import { useCallback, useEffect, useState } from "react";
import { cancelSchedule, getAgent, getWatchList, listSchedules, listThreads, saveWatchList, type AgentSelection, type CommandResult, type Thread } from "../lib/api";
import { ApprovalsCard } from "../settings/ApprovalsCard";
import { ID, INSTRUCTION, NEXT_RUN, NEXT_RUN_AT } from "../schedules/SchedulesCard";
import { relativeTime } from "../lib/time";
import { cn, errorMessage } from "../lib/utils";
import { buttonVariants } from "../components/ui/button";
import { GROUP_ROW } from "../components/ui/group";
import { useConfirm } from "../components/ui/confirm";
import { ReturnIcon, TrashIcon } from "../components/ui/icons";
import { FIELD_COMPACT } from "../components/ui/form";
import { rewriteWatch, watchItems, type WatchItem } from "./watch-edit";
import { WeatherCard } from "../weather/WeatherCard";
import { NeedsYouCard } from "../extensions/NeedsYouCard";

// The home page answers what a person wants when they open Eggy: what the
// weather is doing, what needs them, what Eggy is keeping an eye on, and what
// is coming up. All but the weather are read from state the panel already
// holds; the weather is a shared live report from data.gov.sg.
//
// It also teaches a new owner what Eggy is for, through a short checklist that
// ticks itself off from real state and disappears once every item is done.

type Checklist = { chatted: boolean; watching: boolean; checkins: boolean };

const watchText = (result: CommandResult) => result.fields?.find((field) => field.label === "watch")?.value ?? "";

const HEADER_BUTTON = "inline-flex min-w-11 items-center justify-center text-caption font-medium text-neutral-700 underline-offset-2 hover:underline disabled:pointer-events-none disabled:opacity-50";
const TRASH_BUTTON =
  "flex h-8 w-8 shrink-0 items-center justify-center rounded-control text-neutral-700 transition-colors hover:bg-tomato-soft hover:text-tomato disabled:pointer-events-none disabled:opacity-50";

export function HomePage({
  onNavigate,
  onOpenSettings,
  onNewChat,
  onAsk,
  onOpenSidebar,
  name,
  features = [],
  onOpenExtension,
}: {
  // The running features, so Home asks only extensions that are on.
  features?: string[];
  onOpenExtension?: (id: string) => void;
  onOpenSidebar?: () => void;
  // The signed-in person's name, for the greeting.
  name?: string;
  onNavigate: (view: "scheduled" | "chat") => void;
  onOpenSettings: (section: "automation") => void;
  onNewChat: () => void;
  // Sends text as the first message of a new chat, or with send false opens
  // a new chat with it waiting in the box.
  onAsk?: (text: string, send: boolean) => void;
}) {
  // The watch list is kept as the document it is, so an edit made here can be
  // written back without disturbing the lines Home does not show.
  const [watchDoc, setWatchDoc] = useState<string | null>(() => recall<string>(CACHE.watch) ?? null);
  const [watchDraft, setWatchDraft] = useState<WatchItem[] | null>(null);
  const [savingWatch, setSavingWatch] = useState(false);
  const [schedules, setSchedules] = useState<string[][] | null>(() => recall<CommandResult>(CACHE.schedules)?.table_rows ?? null);
  const [editingSchedules, setEditingSchedules] = useState(false);
  const [cancelling, setCancelling] = useState<string | null>(null);
  const [threadCount, setThreadCount] = useState<number | null>(() => recall<Thread[]>(CACHE.threads)?.length ?? null);
  const [agent, setAgent] = useState<AgentSelection | null>(() => recall<AgentSelection>(CACHE.agent) ?? null);
  const [error, setError] = useState<string | null>(null);
  const [confirm, confirmDialog] = useConfirm();

  const fail = useCallback(
    (fallback: string) => (err: unknown) => {
      setError(errorMessage(err, fallback));
    },
    [],
  );
  const loadSchedules = useCallback(
    () => listSchedules().then((result) => setSchedules(remember(CACHE.schedules, result).table_rows ?? [])).catch(fail("Some of Home could not load")),
    [fail],
  );

  useEffect(() => {
    const failed = fail("Some of Home could not load");
    listThreads().then((threads) => setThreadCount(remember(CACHE.threads, threads).length)).catch(failed);
    getWatchList().then((result) => setWatchDoc(remember(CACHE.watch, watchText(result)))).catch(failed);
    loadSchedules();
    getAgent().then((next) => setAgent(remember(CACHE.agent, next))).catch(failed);
  }, [fail, loadSchedules]);

  const watch = watchDoc === null ? null : watchItems(watchDoc);

  function editWatch(withNewItem: boolean) {
    setError(null);
    const items = watch ?? [];
    setWatchDraft(withNewItem || items.length === 0 ? [...items, { line: null, text: "" }] : items);
  }

  function changeWatchItem(index: number, text: string) {
    setWatchDraft((draft) => draft?.map((item, at) => (at === index ? { ...item, text } : item)) ?? null);
  }

  // Saving rewrites the document it was edited from. Eggy writes to the same
  // file between turns, so the save first checks nothing changed underneath it
  // rather than overwriting a check-in's notes with a stale copy.
  async function saveWatch() {
    if (watchDraft === null || watchDoc === null) return;
    setSavingWatch(true);
    setError(null);
    try {
      const current = watchText(await getWatchList());
      if (current !== watchDoc) {
        setWatchDoc(current);
        setWatchDraft(null);
        setError("Eggy updated the watch list while you were editing. It has been reloaded; make your change again.");
        return;
      }
      const next = rewriteWatch(watchDoc, watchDraft);
      await saveWatchList(next);
      setWatchDoc(next);
      setWatchDraft(null);
    } catch (err) {
      fail("Could not save the watch list")(err);
    } finally {
      setSavingWatch(false);
    }
  }

  async function removeSchedule(row: string[]) {
    if (!(await confirm({ title: "Cancel this schedule?", body: row[INSTRUCTION], confirmLabel: "Cancel schedule", destructive: true }))) return;
    setCancelling(row[ID]);
    setError(null);
    try {
      await cancelSchedule(row[ID]);
      await loadSchedules();
    } catch (err) {
      fail("Could not cancel schedule")(err);
    } finally {
      setCancelling(null);
    }
  }

  const checklist: Checklist = {
    chatted: (threadCount ?? 0) > 0,
    watching: (watch?.length ?? 0) > 0,
    checkins: agent?.heartbeat === true,
  };
  const checklistDone = checklist.chatted && checklist.watching && checklist.checkins;
  const loaded = watch !== null && schedules !== null && threadCount !== null && agent !== null;
  const upcoming = schedules?.slice(0, 3) ?? [];


  return (
    <PageShell width="wide" className="gap-8 pt-3 md:pt-6">
      {/* Home's header is the weather card, so it starts a little lower than
          a title row would; on a wide screen the page widens and the sections
          below the sky sit side by side. */}
        <WeatherCard heading={{ title: greeting(new Date().getHours(), name), onOpenSidebar }} />

        {onAsk && <AskEggy onAsk={onAsk} />}

        {error && <p className="rounded-control bg-tomato-soft px-3 py-2 text-small text-tomato" role="alert">{error}</p>}

        <div className="grid gap-8 xl:grid-cols-2 xl:items-start xl:gap-10">
        <div className="flex min-w-0 flex-col gap-8">

        {!checklistDone && loaded && (
          <section aria-label="Getting started" className="flex flex-col gap-3">
            <h2 className={SECTION_HEADING}>Getting started</h2>
            <ul className="flex flex-col overflow-hidden rounded-control bg-neutral-100">
              <ChecklistRow done={checklist.chatted} label="Ask Eggy something" action="Start a chat" onAction={onNewChat} />
              <ChecklistRow done={checklist.watching} label="Add something to keep an eye on" action="Add one" onAction={() => editWatch(true)} />
              <ChecklistRow done={checklist.checkins} label="Turn on check-ins, so Eggy can tell you when something needs you" action="Open check-ins" onAction={() => onOpenSettings("automation")} />
            </ul>
          </section>
        )}

        <section aria-label="Needs you" className="flex flex-col gap-3">
          {onOpenExtension && <NeedsYouCard features={features} onOpenExtension={onOpenExtension} />}
          <ApprovalsCard />
        </section>

        <section aria-labelledby="home-coming-up" className="flex flex-col gap-3">
          {confirmDialog}
          <div className="flex items-baseline justify-between gap-3">
            <h2 id="home-coming-up" className={SECTION_HEADING}>Coming up</h2>
            <span className="flex items-baseline gap-4">
              {upcoming.length > 0 && (
                <button type="button" onClick={() => setEditingSchedules((editing) => !editing)} className={HEADER_BUTTON}>
                  {editingSchedules ? "Done" : "Edit"}
                </button>
              )}
              <button type="button" onClick={() => onNavigate("scheduled")} className={HEADER_BUTTON}>
                All scheduled
              </button>
            </span>
          </div>
          {schedules === null ? (
            <SkeletonRows rows={3} />
          ) : upcoming.length === 0 ? (
            <EmptyNote>Nothing is scheduled.</EmptyNote>
          ) : (
            <ul className="flex flex-col">
              {upcoming.map((row) => (
                <li key={row[ID]} className="flex items-center justify-between gap-4 py-2.5 text-small shadow-[inset_0_1px_0_var(--hairline)]">
                  <span className="min-w-0 break-words">{row[INSTRUCTION]}</span>
                  <span className="flex shrink-0 items-center gap-2">
                    <span title={row[NEXT_RUN]} className="text-caption tabular-nums text-neutral-700">
                      {row[NEXT_RUN_AT] ? relativeTime(row[NEXT_RUN_AT], Date.now()) : row[NEXT_RUN]}
                    </span>
                    {editingSchedules && (
                      <button
                        type="button"
                        aria-label="Cancel this schedule"
                        title="Cancel schedule"
                        disabled={cancelling === row[ID]}
                        onClick={() => removeSchedule(row)}
                        className={TRASH_BUTTON}
                      >
                        <TrashIcon />
                      </button>
                    )}
                  </span>
                </li>
              ))}
            </ul>
          )}
        </section>
        </div>

        <section aria-labelledby="home-watching" className="flex min-w-0 flex-col gap-3">
          <div className="flex items-baseline justify-between gap-3">
            <h2 id="home-watching" className={SECTION_HEADING}>Keeping an eye on</h2>
            {watchDraft === null ? (
              <button type="button" onClick={() => editWatch(false)} disabled={watch === null} className={HEADER_BUTTON}>
                Edit
              </button>
            ) : (
              <span className="flex items-baseline gap-4">
                <button type="button" onClick={() => setWatchDraft(null)} disabled={savingWatch} className={HEADER_BUTTON}>
                  Cancel
                </button>
                <button type="button" onClick={saveWatch} disabled={savingWatch} className={`${HEADER_BUTTON} text-foreground`}>
                  {savingWatch ? "Saving…" : "Save"}
                </button>
              </span>
            )}
          </div>
          {watchDraft !== null ? (
            // Editing shows every item, not the first five: an item past the
            // fold is as likely to be the one that is done.
            <ul className="flex flex-col">
              {watchDraft.map((item, index) => (
                <li key={item.line ?? `new-${index}`} className="flex items-center gap-2 py-1.5 shadow-[inset_0_1px_0_var(--hairline)]">
                  <input
                    aria-label={`Watch item ${index + 1}`}
                    value={item.text}
                    autoFocus={item.line === null && index === watchDraft.length - 1}
                    placeholder="Something for Eggy to keep an eye on"
                    onChange={(event) => changeWatchItem(index, event.target.value)}
                    onKeyDown={(event) => {
                      if (event.key === "Enter") void saveWatch();
                      if (event.key === "Escape") setWatchDraft(null);
                    }}
                    disabled={savingWatch}
                    className={FIELD_COMPACT}
                  />
                  <button
                    type="button"
                    aria-label="Delete this item"
                    title="Delete"
                    disabled={savingWatch}
                    onClick={() => setWatchDraft((draft) => draft?.filter((_, at) => at !== index) ?? null)}
                    className={TRASH_BUTTON}
                  >
                    <TrashIcon />
                  </button>
                </li>
              ))}
              <li className="pt-2">
                <button
                  type="button"
                  disabled={savingWatch}
                  onClick={() => setWatchDraft((draft) => [...(draft ?? []), { line: null, text: "" }])}
                  className={HEADER_BUTTON}
                >
                  Add an item
                </button>
              </li>
            </ul>
          ) : watch === null ? (
            <SkeletonRows rows={3} />
          ) : watch.length === 0 ? (
            <EmptyNote>Nothing yet. Tell me what to keep an eye on, and I'll check on it between your conversations.</EmptyNote>
          ) : (
            <ul className="flex flex-col">
              {watch.slice(0, 5).map((item) => (
                <li key={item.line} className="py-2.5 text-small shadow-[inset_0_1px_0_var(--hairline)]">
                  {item.text}
                </li>
              ))}
              {watch.length > 5 && <li className="pt-2.5 text-caption text-neutral-700">and {watch.length - 5} more</li>}
            </ul>
          )}
        </section>

        </div>
    </PageShell>
  );
}

// Home's section headings match CardHeader's, so "Waiting on you" -- drawn by
// ApprovalsCard -- and the sections around it read as one set.
const SECTION_HEADING = "text-body font-semibold tracking-tight";

function ChecklistRow({ done, label, action, onAction }: { done: boolean; label: string; action: string; onAction: () => void }) {
  return (
    <li className={cn(GROUP_ROW, "text-small")}>
      <span
        aria-hidden="true"
        className={done ? "flex h-5 w-5 shrink-0 items-center justify-center rounded-full bg-primary text-caption text-primary-foreground" : "h-5 w-5 shrink-0 rounded-full border border-neutral-400"}
      >
        {done ? "✓" : ""}
      </span>
      <span className={done ? "min-w-0 flex-1 text-neutral-700 line-through" : "min-w-0 flex-1"}>{label}</span>
      {!done && (
        <button type="button" onClick={onAction} className={cn(buttonVariants({ variant: "ghost", size: "sm" }), "-mr-2 shrink-0 text-foreground")}>
          {action}
        </button>
      )}
    </li>
  );
}

// Starter ideas under the Ask box. One that ends in "…" is the start of a
// sentence, so it opens a chat with the words waiting to be finished; the rest
// are whole questions and are sent as they are.
export const STARTERS = ["Remind me to…", "Plan dinners for this week", "What's on this weekend?", "Add to the shopping list…"];

// AskEggy is the front door on Home: the person types what they want and it
// becomes the first message of a new chat, without finding New chat first.
export function AskEggy({ onAsk }: { onAsk: (text: string, send: boolean) => void }) {
  const [text, setText] = useState("");
  const ask = () => {
    const trimmed = text.trim();
    if (trimmed) onAsk(trimmed, true);
  };
  return (
    <section aria-label="Ask Eggy" className="flex flex-col gap-3 rounded-card border border-border bg-card p-4 shadow-card sm:p-5">
      <form
        className="flex items-center gap-2"
        onSubmit={(event) => {
          event.preventDefault();
          ask();
        }}
      >
        <label htmlFor="home-ask" className="sr-only">
          Ask Eggy
        </label>
        <input
          id="home-ask"
          value={text}
          onChange={(event) => setText(event.target.value)}
          placeholder="Ask Eggy anything"
          autoComplete="off"
          enterKeyHint="send"
          className="min-w-0 flex-1 bg-transparent py-2 text-field outline-none placeholder:text-muted-foreground/70"
        />
        <button
          type="submit"
          aria-label="Send"
          disabled={text.trim() === ""}
          className="flex h-11 w-11 shrink-0 items-center justify-center rounded-control bg-primary text-primary-foreground transition-opacity hover:opacity-90 disabled:bg-neutral-200 disabled:text-muted-foreground"
        >
          <ReturnIcon className="h-4 w-4" />
        </button>
      </form>
      <div className="flex flex-wrap gap-2">
        {STARTERS.map((starter) => (
          <button
            key={starter}
            type="button"
            onClick={() => (starter.endsWith("…") ? onAsk(starter.slice(0, -1).trimEnd() + " ", false) : onAsk(starter, true))}
            className="inline-flex min-h-9 items-center rounded-full bg-neutral-200 px-3.5 text-small text-foreground transition-colors hover:bg-yolk-soft hover:text-yolk-ink"
          >
            {starter}
          </button>
        ))}
      </div>
    </section>
  );
}

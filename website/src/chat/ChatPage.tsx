import { CACHE, recall, remember } from "../lib/cache";
import { useEffect, useLayoutEffect, useRef, useState } from "react";
import Markdown from "react-markdown";
import remarkGfm from "remark-gfm";
import { ChatEvent, approveChatDecision, createThread, getChatHistory, renameThread, sendChatMessage, stopChatTurn, expireSession } from "../lib/api";
import { Composer, Quote } from "./Composer";
import { Button } from "../components/ui/button";
import { ArrowDownIcon, CheckIcon, ChevronDownIcon, CopyIcon, LockIcon, MenuIcon, PaperclipIcon, PlusIcon, ReplyIcon, RetryIcon } from "../components/ui/icons";
import { IconSwap } from "../components/ui/icon-swap";
import { usesTouchKeyboard } from "../lib/composer";
import { attachmentOf, encodeUpload, recordedText, splitAttachments, uploadPlaceholder } from "../lib/uploads";
import { replyQuote } from "../lib/reply";
import { timeAgo } from "../lib/time";
import { cn, errorMessage } from "../lib/utils";
import { imageIdsIn, isDrawing, withImages } from "./images";
import { imageURL } from "../lib/images";
import { ImagePlaceholder, ImageThumb, ImageViewer } from "../components/ui/image-viewer";

// One tool call of a turn, as the owner reads it: what it was doing and what
// it was asked for (internal/core/toolsteps).
type Step = { label: string; detail?: string };

// The steps a turn went through, and how long it ran, kept on the reply the
// turn produced. The history carries them from the trace; a turn that has
// just finished keeps its live steps until the next history load replaces
// them.
type Activity = { steps: Step[]; seconds: number | null };

// readActivity parses the history's activity column, empty when the reply's
// turn left no trace.
function readActivity(raw: string | undefined): Activity | undefined {
  if (!raw) return undefined;
  try {
    const parsed = JSON.parse(raw) as { seconds?: number; steps?: Step[] };
    return { steps: parsed.steps ?? [], seconds: parsed.seconds ?? null };
  } catch {
    return undefined;
  }
}
// at is when the message was written, as an ISO time. A reply that has not come
// back from history yet has none, so its footer shows no time.
// live marks one sent or received here that history has not been seen to hold,
// and eventId is the server's name for it, which an edit refers to.
type ChatMessage = { id: string; role: "user" | "assistant"; text: string; at?: string; activity?: Activity; live?: boolean; eventId?: string };

// The backend delivers a model's reasoning as its own assistant message with
// this prefix when the owner has thinking shown (see turns.run). The web view
// draws it as a collapsed thought rather than as a reply.
const THINKING_PREFIX = "Thinking:\n";

// The reasoning messages that run up to position end, newest last, with the
// prefix removed: the working-out of the reply at end.
function thoughtsBefore(messages: { role: string; text: string }[], end: number): string[] {
  const thoughts: string[] = [];
  for (let i = end - 1; i >= 0; i--) {
    const message = messages[i];
    if (message.role !== "assistant" || !message.text.startsWith(THINKING_PREFIX)) break;
    thoughts.unshift(message.text.slice(THINKING_PREFIX.length));
  }
  return thoughts;
}

// The reply prefix as events.Message.Prompt builds it on the backend. The
// optimistic bubble must be the exact string history will later hold, or the
// reconcile in loadHistory never drops it; and a recorded user turn is
// split back apart here so the transcript shows a quote, not brackets.
const REPLY_PREFIX = /^\[Replying to( your previous message)?: "([\s\S]*?)"\]\n\n([\s\S]*)$/;

function withQuote(quote: Quote | null, text: string): string {
  if (!quote) return text;
  return `[Replying to${quote.ownMessage ? " your previous message" : ""}: "${quote.text}"]\n\n${text}`;
}

function splitQuote(text: string): { quote: string | null; ownMessage: boolean; body: string } {
  const match = REPLY_PREFIX.exec(text);
  return match ? { quote: match[2], ownMessage: match[1] !== undefined, body: match[3] } : { quote: null, ownMessage: false, body: text };
}

// Before the browser paints, where there is one; the server render that tests
// use has none.
const usePaintEffect = typeof window === "undefined" ? useEffect : useLayoutEffect;

// A row's id is the browser's own. The server's message ids start again at a
// restart, so a chat left open through one would see the same id twice.
let liveRows = 0;
const liveId = () => `live-${++liveRows}`;

// reconcile lays a fresh history over what the chat is showing. A message
// keeps the id it is already drawn under, so its row stays the same row: a new
// id would remove it and draw it in again, a flash on every turn.
//
// Rows match by who wrote them and what they say, the earliest first, so a
// second "yes" is not taken for the first. A turn is not always recorded as it
// was sent: text and its image become one row, and a "noted" line may be left
// off. So a recorded reply may also take over a live one of the same turn when
// one's words hold the other's, and any other live row those words cover goes.
// What history will never hold (a failure notice) or does not hold yet stays,
// after the row it followed. Reasoning goes once its reply is recorded.
export function reconcile(fetched: ChatMessage[], shown: ChatMessage[]): ChatMessage[] {
  const words = fetched.map((row) => row.text.trim());
  const from = new Map<number, number>(); // fetched index -> shown index
  const to = new Map<number, number>(); // shown index -> fetched index
  const match = (recorded: number, drawn: number) => {
    from.set(recorded, drawn);
    to.set(drawn, recorded);
  };
  fetched.forEach((row, index) => {
    const at = shown.findIndex((other, k) => !to.has(k) && other.role === row.role && other.text.trim() === words[index]);
    if (at >= 0) match(index, at);
  });

  // The recorded replies to the owner message a shown row came after.
  const repliesFor = (at: number): number[] => {
    for (let k = at - 1; k >= 0; k--) {
      const asked = shown[k].role === "user" ? to.get(k) : undefined;
      if (asked === undefined) continue;
      const replies: number[] = [];
      for (let n = asked + 1; n < fetched.length && fetched[n].role === "assistant"; n++) replies.push(n);
      return replies;
    }
    return [];
  };
  const kept = new Map<number, ChatMessage[]>(); // the fetched index they follow, -1 for before all
  let anchor = -1;
  shown.forEach((row, at) => {
    const recorded = to.get(at);
    if (recorded !== undefined) {
      anchor = Math.max(anchor, recorded);
      return;
    }
    if (!row.live) return;
    if (row.role === "assistant") {
      const replies = repliesFor(at);
      if (replies.length > 0 && row.text.startsWith(THINKING_PREFIX)) return;
      const said = row.text.trim();
      const same = replies.filter((n) => said !== "" && words[n] !== "" && (words[n].includes(said) || said.includes(words[n])));
      const free = same.find((n) => !from.has(n));
      if (free !== undefined) {
        match(free, at);
        anchor = Math.max(anchor, free);
        return;
      }
      if (same.some((n) => words[n].includes(said))) return;
    }
    kept.set(anchor, [...(kept.get(anchor) ?? []), row]);
  });

  const used = new Set([...to.keys()].map((at) => shown[at].id));
  const rows = [...(kept.get(-1) ?? [])];
  fetched.forEach((row, index) => {
    const at = from.get(index);
    let id = at === undefined ? row.id : shown[at].id;
    while (at === undefined && used.has(id)) id += "+";
    used.add(id);
    // The trace may not have the turn's steps yet; the live ones stand in.
    rows.push({ ...row, id, activity: row.activity ?? (at === undefined ? undefined : shown[at].activity) }, ...(kept.get(index) ?? []));
  });
  return rows;
}

// A message that arrives while the chat is open eases in. One that was there
// when it opened does not: history's own ids mark those.
const entrance = (id: string) => (id.startsWith("history-") ? "" : "animate-fade-in-up");

type PendingApproval = { id: string; summary: string; details?: string; expires_at?: string };
// How long a finger rests on a message before its actions open.
const LONG_PRESS_MS = 500;
// Where the floating Reply button sits, relative to the scrolling transcript.
type SelectionAnchor = { text: string; ownMessage: boolean; top: number; left: number };

// Watches text selection within `container` and reports the selected text
// with a spot to hang a button on, or null when nothing useful is selected.
function useSelectionAnchor(container: React.RefObject<HTMLElement | null>) {
  const [anchor, setAnchor] = useState<SelectionAnchor | null>(null);

  useEffect(() => {
    let timer: ReturnType<typeof setTimeout> | undefined;
    let selecting = false;

    function hide() {
      clearTimeout(timer);
      setAnchor(null);
    }

    function schedule() {
      hide();
      if (!selecting) timer = setTimeout(update, 150);
    }

    function pointerDown() {
      selecting = true;
      hide();
    }

    function pointerUp() {
      if (!selecting) return;
      selecting = false;
      schedule();
    }

    function update() {
      const selection = document.getSelection();
      const host = container.current;
      if (!selection || selection.isCollapsed || !host || selection.rangeCount === 0) {
        setAnchor(null);
        return;
      }
      const range = selection.getRangeAt(0);
      const text = selection.toString().trim();
      if (!text || !host.contains(range.commonAncestorContainer)) {
        setAnchor(null);
        return;
      }
      // Position from the first line of the selection so the button stays
      // near where the drag started, not somewhere below a long block.
      // "Own" from the model's side: a quote of an assistant message tells
      // it that it is being pointed back at something it said.
      const start = range.startContainer instanceof Element ? range.startContainer : range.startContainer.parentElement;
      const ownMessage = start?.closest("[data-role]")?.getAttribute("data-role") === "assistant";
      const rects = range.getClientRects();
      const first = rects.length > 0 ? rects[0] : range.getBoundingClientRect();
      const hostRect = host.getBoundingClientRect();
      setAnchor({
        text,
        ownMessage,
        top: first.top - hostRect.top + host.scrollTop,
        left: Math.max(0, first.left - hostRect.left + host.scrollLeft),
      });
    }
    // Read geometry only after the selection settles, never mid-drag.
    document.addEventListener("pointerdown", pointerDown);
    document.addEventListener("pointerup", pointerUp);
    document.addEventListener("pointercancel", pointerUp);
    document.addEventListener("keyup", schedule);
    document.addEventListener("selectionchange", schedule);
    return () => {
      clearTimeout(timer);
      document.removeEventListener("pointerdown", pointerDown);
      document.removeEventListener("pointerup", pointerUp);
      document.removeEventListener("pointercancel", pointerUp);
      document.removeEventListener("keyup", schedule);
      document.removeEventListener("selectionchange", schedule);
    };
  }, [container]);

  return [anchor, () => setAnchor(null)] as const;
}

// copyText puts a message on the clipboard. It reports whether that worked: a
// refused clipboard (an insecure page, a locked-down browser) leaves the text on
// screen to select by hand.
async function copyText(text: string): Promise<boolean> {
  try {
    await navigator.clipboard.writeText(text);
    return true;
  } catch {
    return false;
  }
}

// MessageSheet is a long press's menu: the message's actions, at the thumb.
// On a touch screen it is also where an earlier message's time is read, since
// only the latest reply keeps its footer there.
function MessageSheet({ at, onReply, onCopy, onClose }: { at?: string; onReply: () => void; onCopy: () => void; onClose: () => void }) {
  useEffect(() => {
    const onKey = (event: KeyboardEvent) => {
      if (event.key === "Escape") onClose();
    };
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, [onClose]);
  return (
    <div className="scrim fixed inset-0 bottom-[var(--keyboard-inset)] z-50 flex items-end justify-center" onClick={onClose}>
      <div
        role="dialog"
        aria-label="Message actions"
        onClick={(event) => event.stopPropagation()}
        className="flex w-full flex-col gap-1 rounded-t-card bg-card p-3 pb-[max(0.75rem,var(--safe-bottom))] shadow-lift"
      >
        {at && (
          <p className="px-4 pb-1 pt-2 text-caption text-muted-foreground">
            <time dateTime={at}>{new Date(at).toLocaleString(undefined, { dateStyle: "medium", timeStyle: "short" })}</time>
          </p>
        )}
        <button type="button" onClick={onReply} className="flex min-h-12 items-center gap-3 rounded-card px-4 text-left text-small font-medium transition-colors hover:bg-neutral-100">
          <ReplyIcon className="h-4 w-4" />
          Reply
        </button>
        <button type="button" onClick={onCopy} className="flex min-h-12 items-center gap-3 rounded-card px-4 text-left text-small font-medium transition-colors hover:bg-neutral-100">
          <CopyIcon className="h-4 w-4" />
          Copy
        </button>
        <button type="button" onClick={onClose} className="min-h-12 rounded-card px-4 text-small font-medium text-neutral-700 transition-colors hover:bg-neutral-100">
          Cancel
        </button>
      </div>
    </div>
  );
}

// MessageFooter is the row under a message: copy it, retry the turn behind it,
// and when it was written. Desktop shows it on hover, except that the latest
// reply keeps it; a finger has no hover, so a touch screen always shows it.
// Copy swaps its icon for a check for a moment, because a toast would sit over
// the composer the thumb is about to use.
function MessageFooter({
  text,
  at,
  touch,
  alwaysVisible,
  onRetry,
}: {
  text: string;
  at?: string;
  touch: boolean;
  alwaysVisible: boolean;
  onRetry?: () => void;
}) {
  const [copied, setCopied] = useState(false);
  async function copy() {
    if (!(await copyText(text))) return;
    setCopied(true);
    window.setTimeout(() => setCopied(false), 1500);
  }
  const action = cn(
    "flex items-center justify-center rounded-control text-muted-foreground transition-colors hover:text-foreground",
    touch ? "h-11 w-11" : "h-7 w-7",
  );
  return (
    <div
      className={cn(
        "flex items-center gap-1 transition-opacity",
        !alwaysVisible && "opacity-0 group-hover:opacity-100 focus-within:opacity-100",
      )}
    >
      <button type="button" onClick={copy} aria-label={copied ? "Copied" : "Copy message"} title="Copy" className={action}>
        <IconSwap on={copied} onIcon={<CheckIcon className="h-4 w-4" />} offIcon={<CopyIcon className="h-4 w-4" />} />
      </button>
      {onRetry && (
        <button type="button" onClick={onRetry} aria-label="Retry" title="Retry" className={action}>
          <RetryIcon className="h-4 w-4" />
        </button>
      )}
      {at && <MessageTime at={at} />}
    </div>
  );
}

// MessageTime shows how long ago a message was written. Its exact time is on
// hover for a mouse, and on a tap for a finger.
function MessageTime({ at }: { at: string }) {
  const [exact, setExact] = useState(false);
  const full = new Date(at).toLocaleString(undefined, { dateStyle: "medium", timeStyle: "short" });
  return (
    <button
      type="button"
      title={full}
      onClick={() => setExact((current) => !current)}
      className="flex min-h-7 items-center rounded-control px-2 text-caption text-muted-foreground transition-colors hover:text-foreground"
    >
      <time dateTime={at}>{exact ? full : timeAgo(at, Date.now())}</time>
    </button>
  );
}

function MessageBody({ text, isUserBubble }: { text: string; isUserBubble: boolean }) {
  // The reply's images, so the viewer can step through all of them from
  // whichever one was opened.
  const images = imageIdsIn(text);
  const [viewing, setViewing] = useState<number | null>(null);
  return (
    <div
      className={cn(
        "prose max-w-none break-words text-body leading-6 sm:leading-7",
        "[&>*:first-child]:mt-0 [&>*:last-child]:mb-0",
        "prose-pre:rounded-control prose-pre:text-small prose-pre:overscroll-x-contain prose-code:font-mono prose-code:text-[0.85em] prose-code:before:content-none prose-code:after:content-none",
        isUserBubble
          ? "user-message prose-pre:bg-black/20"
          : "markdown prose-pre:bg-muted [&_:not(pre)>code]:rounded-mark [&_:not(pre)>code]:bg-muted [&_:not(pre)>code]:px-1 [&_:not(pre)>code]:py-0.5",
      )}
    >
      <Markdown
        remarkPlugins={[remarkGfm]}
        components={{
          a: ({ children, ...props }: React.ComponentPropsWithoutRef<"a">) => (
            <a {...props} target="_blank" rel="noreferrer noopener">
              {children}
            </a>
          ),
          // A drawn image opens in the viewer over the chat, never in a tab of
          // its own. Only the panel's own image route is drawn this way.
          img: ({ src, alt }: React.ComponentPropsWithoutRef<"img">) => {
            const at = images.findIndex((id) => src === imageURL(id));
            if (at < 0) return <img src={src} alt={alt ?? ""} loading="lazy" className="my-2 max-h-[28rem] max-w-full rounded-control mix-blend-multiply dark:mix-blend-normal" />;
            return <ImageThumb id={images[at]} onOpen={() => setViewing(at)} />;
          },
        }}
      >
        {withImages(text)}
      </Markdown>
      {viewing !== null && <ImageViewer ids={images} index={viewing} onClose={() => setViewing(null)} />}
    </div>
  );
}

// A turn's working-out, drawn the way Claude draws it: one line that opens onto
// a card. While the turn runs the line names what it is doing now; once the
// reply is in it says how long the turn took and how many tools it used. The
// card holds the model's reasoning, when the provider sent any, and then every
// tool the turn called, in order.
function TurnActivity({
  thoughts,
  steps,
  seconds,
  live,
  onOpenTraces,
}: {
  thoughts: string[];
  steps: Step[];
  seconds: number | null;
  live: boolean;
  onOpenTraces?: () => void;
}) {
  const [open, setOpen] = useState(false);
  const tools = steps.length > 0 ? `${steps.length} ${steps.length === 1 ? "tool" : "tools"}` : "";
  const duration = seconds !== null ? `${seconds}s` : "";
  const summary = live
    ? (steps[steps.length - 1]?.label ?? (thoughts.length > 0 ? "Thinking" : "I'm typing"))
    : thoughts.length > 0
      ? [`Thought${duration ? ` for ${duration}` : ""}`, tools && `used ${tools}`].filter(Boolean).join(" · ")
      : [`Used ${tools}`, duration].filter(Boolean).join(" · ");
  const hasDetail = thoughts.length > 0 || steps.length > 0;
  return (
    <div className="text-small">
      <button
        type="button"
        onClick={() => hasDetail && setOpen((current) => !current)}
        aria-expanded={open}
        className="flex max-w-full items-center gap-2 rounded-control py-1 text-left text-muted-foreground transition-colors hover:text-foreground"
      >
        {live && (
          <span className="flex shrink-0 gap-1" aria-hidden="true">
            <span className="h-1.5 w-1.5 animate-blink rounded-full bg-accent-500" />
            <span className="h-1.5 w-1.5 animate-blink rounded-full bg-accent-500 [animation-delay:0.15s]" />
            <span className="h-1.5 w-1.5 animate-blink rounded-full bg-accent-500 [animation-delay:0.3s]" />
          </span>
        )}
        <span className="truncate">{summary}</span>
        {hasDetail && <ChevronDownIcon className={cn("h-3.5 w-3.5 shrink-0 transition-transform", open && "rotate-180")} />}
      </button>
      {open && hasDetail && (
        <div className="mt-2 space-y-3 rounded-card border border-border px-4 py-3.5 text-muted-foreground">
          {!live && duration && <p className="text-caption">{thoughts.length > 0 ? "Thought" : "Worked"} for {duration}</p>}
          {thoughts.map((thought, index) => (
            <div key={`thought-${index}`} className="text-muted-foreground">
              <MessageBody text={thought} isUserBubble={false} />
            </div>
          ))}
          {steps.length > 0 && (
            <ul className="space-y-2">
              {steps.map((step, index) => {
                const running = live && index === steps.length - 1;
                return (
                  <li key={`${index}-${step.label}`} className="flex items-start gap-2 leading-5">
                    {running ? (
                      <span className="mt-[7px] h-1.5 w-1.5 shrink-0 animate-blink rounded-full bg-accent-500" aria-hidden="true" />
                    ) : (
                      <CheckIcon className="mt-[3px] h-3.5 w-3.5 shrink-0 text-muted-foreground/70" />
                    )}
                    <span className="min-w-0">
                      {step.label}
                      {step.detail && <span className="mt-0.5 block break-words font-mono text-caption text-muted-foreground/80">{step.detail}</span>}
                    </span>
                  </li>
                );
              })}
            </ul>
          )}
          {!live && onOpenTraces && (
            <div className="pt-1">
              <button
                type="button"
                onClick={onOpenTraces}
                className="text-caption font-medium text-neutral-700 underline-offset-2 hover:text-foreground hover:underline"
              >
                View trace
              </button>
            </div>
          )}
        </div>
      )}
    </div>
  );
}

// The conversation title, seamless with the page. Clicking it opens a small
// menu; Rename turns it into an input that saves on Enter or blur.
function ThreadTitle({ title, renamable, onRename }: { title: string; renamable: boolean; onRename: (next: string) => void }) {
  const [editing, setEditing] = useState(false);
  const [menuOpen, setMenuOpen] = useState(false);
  const [draft, setDraft] = useState(title);
  // Enter and Escape both end the edit, and the blur that follows must not
  // save or cancel a second time. The ref is the one place that knows.
  const editingRef = useRef(false);

  function startEditing() {
    setMenuOpen(false);
    setDraft(title);
    editingRef.current = true;
    setEditing(true);
  }

  function finish(save: boolean) {
    if (!editingRef.current) return;
    editingRef.current = false;
    setEditing(false);
    const next = draft.trim();
    if (save && next && next !== title) onRename(next);
  }

  if (editing) {
    return (
      <input
        autoFocus
        aria-label="Chat name"
        value={draft}
        onChange={(event) => setDraft(event.target.value)}
        onFocus={(event) => event.currentTarget.select()}
        onBlur={() => finish(true)}
        onKeyDown={(event) => {
          if (event.key === "Enter") finish(true);
          if (event.key === "Escape") finish(false);
        }}
        className="min-w-0 max-w-full rounded-control bg-neutral-100 px-2 py-1 text-field font-medium tracking-tight outline-none ring-2 ring-ring/40"
      />
    );
  }

  return (
    <div className="relative min-w-0">
      <button
        type="button"
        disabled={!renamable}
        onClick={() => setMenuOpen((open) => !open)}
        aria-haspopup="menu"
        aria-expanded={menuOpen}
        className="flex max-w-full items-center gap-1 rounded-control px-2 py-1 text-body font-medium tracking-tight transition-colors hover:bg-neutral-100 disabled:hover:bg-transparent"
      >
        <span className="truncate">{title}</span>
        {renamable && <ChevronDownIcon className="h-3.5 w-3.5 shrink-0 text-muted-foreground" />}
      </button>
      {menuOpen && (
        <>
          <div className="fixed inset-0 z-10" aria-hidden="true" onClick={() => setMenuOpen(false)} />
          <div role="menu" className="absolute left-0 top-full z-20 mt-1 min-w-[11rem] rounded-card border border-border bg-background p-1.5 shadow-lift">
            <button
              type="button"
              role="menuitem"
              onClick={startEditing}
              className="flex w-full items-center rounded-control px-3 py-2 text-left text-small transition-colors hover:bg-neutral-100"
            >
              Rename
            </button>
          </div>
        </>
      )}
    </div>
  );
}

// The approval card: the sentence the owner is deciding on, the arguments
// behind it one tap away for anyone who wants to check, and the two answers.
// Details stay closed by default so the decision reads as one plain sentence.
function formatApprovalExpiry(expiresAt?: string): string | null {
  if (!expiresAt) return null;
  const date = new Date(expiresAt);
  if (Number.isNaN(date.getTime())) return null;
  const mins = Math.max(0, Math.round((date.getTime() - Date.now()) / 60000));
  if (mins === 0) return "Expiring soon";
  if (mins <= 60) return `Expires in ${mins} min`;
  return `Expires at ${date.toLocaleTimeString([], { hour: "2-digit", minute: "2-digit" })}`;
}

export function ApprovalCard({ approval, onDecide }: { approval: PendingApproval; onDecide: (approved: boolean) => void }) {
  const [showDetails, setShowDetails] = useState(false);
  const expiry = formatApprovalExpiry(approval.expires_at);
  return (
    <div className="ml-[2.6rem] max-w-lg animate-fade-in-up self-start rounded-card bg-yolk-soft p-[18px] text-small text-yolk-ink">
      <div className="mb-2 flex items-center justify-between gap-2 text-caption font-semibold">
        <span className="flex items-center gap-2">
          <LockIcon className="h-3.5 w-3.5" />
          Needs your approval
        </span>
        {expiry && <span className="font-normal opacity-80">{expiry}</span>}
      </div>
      <p className="mb-3 leading-relaxed">{approval.summary}</p>
      {approval.details && (
        <div className="mb-3.5">
          <button
            type="button"
            aria-expanded={showDetails}
            onClick={() => setShowDetails((open) => !open)}
            className="flex items-center gap-1 text-caption font-medium underline-offset-2 hover:underline"
          >
            {showDetails ? "Hide details" : "Show details"}
            <ChevronDownIcon className={cn("h-3.5 w-3.5 transition-transform", showDetails && "rotate-180")} />
          </button>
          {showDetails && (
            <pre className="mt-2 max-h-64 overflow-auto whitespace-pre-wrap break-words rounded-control bg-background/70 p-3 font-mono text-caption text-foreground">
              {approval.details}
            </pre>
          )}
        </div>
      )}
      <div className="flex gap-2">
        <Button type="button" size="sm" className="rounded-control" onClick={() => onDecide(true)}>
          Allow
        </Button>
        <Button type="button" size="sm" className="rounded-control bg-neutral-100 text-foreground hover:bg-neutral-200" onClick={() => onDecide(false)}>
          Don't allow
        </Button>
      </div>
    </div>
  );
}

export function ChatPage({
  threadId,
  title,
  onMessageResolved,
  onThreadCreated,
  onRenamed,
  onOpenSidebar,
  onNewChat,
  onOpenTraces,
  initialMessage,
  onInitialMessageSent,
}: {
  threadId: string | null;
  title: string;
  onMessageResolved?: () => void;
  onThreadCreated?: (threadId: string) => void;
  onRenamed?: (title: string) => void;
  // Passed only while the rail is closed. On a phone the header carries the
  // menu control, so the chat does not leave an empty gutter for it.
  onOpenSidebar?: () => void;
  // Shown on a phone beside the title, so starting over takes one tap.
  onNewChat?: () => void;
  onOpenTraces?: () => void;
  // A question asked on Home, sent once as this new chat's first message.
  initialMessage?: { text: string; key: number };
  onInitialMessageSent?: () => void;
}) {
  // Every message on screen, in the order it happened: history, and what was
  // just sent or received and is not in history yet. The backend records a turn
  // only once it finishes, so a refetch in the middle of one -- an SSE
  // reconnect while the model thinks -- must not erase what was just typed;
  // reconcile keeps it.
  const [messages, setMessages] = useState<ChatMessage[]>([]);
  // Whether the primary pointer is a finger, which decides whether a message's
  // footer is always shown (a finger has no hover to reveal it).
  const touch = usesTouchKeyboard();
  // Whether this chat's history has answered, so an empty one is not greeted as
  // a new chat in the moment before its messages land.
  const [loaded, setLoaded] = useState(threadId === null);
  const [typing, setTyping] = useState(false);
  // liveSteps is the running turn's status lines ("Calling web_search..."),
  // shown as the turn's working-out. liveRef mirrors it for the SSE handlers,
  // which are bound once per thread and would otherwise read a stale copy.
  const [liveSteps, setLiveSteps] = useState<Step[]>([]);
  const liveRef = useRef<Step[]>([]);
  const turnStartRef = useRef<number | null>(null);
  const [approvals, setApprovals] = useState<PendingApproval[]>([]);
  // Decided approvals, kept as a one-line record in the transcript so the
  // owner can see what they allowed after the card is gone.
  const [decisions, setDecisions] = useState<{ id: string; summary: string; approved: boolean }[]>([]);
  const [error, setError] = useState<string | null>(null);
  const transcriptRef = useRef<HTMLDivElement | null>(null);
  const contentRef = useRef<HTMLDivElement | null>(null);
  // Whether the transcript is scrolled to its end. New replies follow the end
  // only while the owner is there; scrolled up, they keep their place.
  const [atBottom, setAtBottom] = useState(true);
  const atBottomRef = useRef(true);
  // Whether the transcript is on its way to the end after Jump to latest, when
  // passing through the middle does not mean the owner scrolled there.
  const jumpingRef = useRef(false);
  const [selection, clearSelection] = useSelectionAnchor(transcriptRef);
  const [quote, setQuote] = useState<Quote | null>(null);
  // The message a long press opened, on a touch screen: its actions in a sheet.
  const [pressedMessage, setPressedMessage] = useState<string | null>(null);
  const pressTimer = useRef<number | null>(null);
  function startMessagePress(event: React.PointerEvent<HTMLDivElement>) {
    const item = (event.target as Element).closest<HTMLElement>("[data-message-id]");
    cancelMessagePress();
    if (!item) return;
    const id = item.dataset.messageId ?? null;
    pressTimer.current = window.setTimeout(() => {
      pressTimer.current = null;
      setPressedMessage(id);
    }, LONG_PRESS_MS);
  }
  function cancelMessagePress() {
    if (pressTimer.current !== null) window.clearTimeout(pressTimer.current);
    pressTimer.current = null;
  }
  const threadRef = useRef<string | null>(threadId);
  const previousThreadId = useRef<string | null>(threadId);
  const lastAssistantIndex = messages.map((message) => message.role).lastIndexOf("assistant");
  // previousUserIndex is the owner message a reply answers, or -1 if there is none.
  function previousUserIndex(index: number): number {
    for (let i = index - 1; i >= 0; i--) if (messages[i].role === "user") return i;
    return -1;
  }

  function loadHistory(targetThreadId = threadId) {
    if (!targetThreadId) return;
    getChatHistory(targetThreadId)
      .then((result) => {
        const rows = result.table_rows ?? [];
        const fetched = rows.map((row, index) => ({
          id: `history-${index}`,
          role: row[0] === "user" ? ("user" as const) : ("assistant" as const),
          text: row[1] ?? "",
          at: row[2] || undefined,
          activity: readActivity(row[3]),
        }));
        remember(CACHE.history(targetThreadId), fetched);
        // An answer for a chat that has since been left is only remembered.
        if (threadRef.current !== targetThreadId) return;
        setMessages((shown) => reconcile(fetched, shown));
        setLoaded(true);
      })
      .catch(() => setLoaded(true));
  }

  useEffect(() => {
    const createdFromDraft = previousThreadId.current === null && threadId !== null;
    threadRef.current = threadId;
    // A chat opened before draws what it showed then, while loadHistory below
    // fetches what is new.
    const remembered = threadId ? recall<ChatMessage[]>(CACHE.history(threadId)) : [];
    setLoaded(remembered !== undefined);
    // The first send creates the durable thread and changes this prop while
    // its message is still in flight. Keep that optimistic message visible;
    // a normal switch between existing chats should reset the pane.
    if (!createdFromDraft) setMessages(remembered ?? []);
    setApprovals([]);
    setDecisions([]);
    setTyping(false);
    liveRef.current = [];
    turnStartRef.current = null;
    setLiveSteps([]);
    setQuote(null);
    previousThreadId.current = threadId;
    if (!threadId) return;
    loadHistory();
    const source = new EventSource(`/api/chat/threads/${encodeURIComponent(threadId)}/stream`);

    // Records one status line of the running turn, skipping an immediate repeat.
    function pushStep(label: string | undefined, detail: string | undefined) {
      const last = liveRef.current[liveRef.current.length - 1];
      if (!label || (last?.label === label && last?.detail === detail)) return;
      liveRef.current = [...liveRef.current, { label, detail }];
      setLiveSteps(liveRef.current);
    }

    source.addEventListener("open", () => loadHistory());

    source.addEventListener("message", (raw) => {
      const event = JSON.parse((raw as MessageEvent).data) as ChatEvent;
      const text = event.text ?? "";
      let activity: Activity | undefined;
      // Reasoning arrives before the reply it belongs to, so the turn's steps
      // and its typing line are only closed off by the reply itself.
      if (!text.startsWith(THINKING_PREFIX)) {
        setTyping(false);
        if (liveRef.current.length > 0) {
          const seconds = turnStartRef.current === null ? null : Math.round((Date.now() - turnStartRef.current) / 1000);
          activity = { steps: liveRef.current, seconds };
        }
        liveRef.current = [];
        turnStartRef.current = null;
        setLiveSteps([]);
      }
      // After the message it answers, which may not be in history yet either.
      // A picture whose reply is already here, recorded with it, adds nothing.
      setMessages((current) => {
        const last = current[current.length - 1];
        if (last?.role === "assistant" && !last.live && text.trim() !== "" && last.text.includes(text.trim())) return current;
        return [...current, { id: liveId(), eventId: event.id, live: true, role: "assistant", text, activity }];
      });
      // A reply means the turn that recorded our pending send has finished;
      // reconcile now rather than waiting for the next reconnect.
      loadHistory();
      onMessageResolved?.();
    });

    source.addEventListener("typing", () => {
      turnStartRef.current ??= Date.now();
      setTyping(true);
    });

    source.addEventListener("progress", (raw) => {
      const event = JSON.parse((raw as MessageEvent).data) as ChatEvent;
      turnStartRef.current ??= Date.now();
      setTyping(true);
      pushStep(event.text, event.detail);
    });

    source.addEventListener("edit", (raw) => {
      const event = JSON.parse((raw as MessageEvent).data) as ChatEvent;
      setMessages((current) => {
        // The newest with this id: the server's ids repeat after a restart.
        const at = current.map((message) => message.eventId).lastIndexOf(event.id);
        return event.id === undefined || at < 0 ? current : current.map((message, index) => (index === at ? { ...message, text: event.text ?? "" } : message));
      });
    });

    source.addEventListener("approval", (raw) => {
      const event = JSON.parse((raw as MessageEvent).data) as ChatEvent;
      if (event.approval) {
        setApprovals((current) => [...current, event.approval as PendingApproval]);
      }
    });

    source.onerror = () => {
      if (source.readyState === EventSource.CLOSED) expireSession();
    };

    return () => source.close();
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [threadId]);

  // While the owner is at the end, the end stays in view: a chat opens there, a
  // reply grows into view, and the keyboard opening or an image loading leaves
  // the last line where it was. It is placed before the frame is painted, not
  // scrolled to, so none of that is seen moving.
  usePaintEffect(() => {
    const host = transcriptRef.current;
    const content = contentRef.current;
    if (!host || !content || typeof ResizeObserver === "undefined") return;
    const pin = () => {
      if (!atBottomRef.current) return;
      // A jump under way was aimed at the old end, so it is aimed again.
      if (jumpingRef.current) host.scrollTo({ top: host.scrollHeight, behavior: "smooth" });
      else host.scrollTop = host.scrollHeight;
    };
    const observer = new ResizeObserver(pin);
    observer.observe(host);
    observer.observe(content);
    return () => observer.disconnect();
  }, []);

  // Another chat opens at its own end, wherever the last one was left.
  usePaintEffect(() => {
    atBottomRef.current = true;
    jumpingRef.current = false;
    setAtBottom(true);
    const host = transcriptRef.current;
    if (host) host.scrollTop = host.scrollHeight;
  }, [threadId]);

  function onTranscriptScroll() {
    const host = transcriptRef.current;
    if (!host) return;
    const near = host.scrollHeight - host.scrollTop - host.clientHeight < 96;
    if (jumpingRef.current && !near) return;
    jumpingRef.current = false;
    atBottomRef.current = near;
    setAtBottom(near);
  }

  // Scrolls the transcript alone. scrollIntoView also scrolled every ancestor,
  // overflow-hidden ones included, so opening a chat pushed the whole app's
  // shell, rail and all, up the window.
  function scrollTranscriptToEnd(behavior: ScrollBehavior = "auto") {
    const host = transcriptRef.current;
    host?.scrollTo({ top: host.scrollHeight, behavior });
  }

  function jumpToBottom() {
    atBottomRef.current = true;
    jumpingRef.current = true;
    setAtBottom(true);
    scrollTranscriptToEnd("smooth");
  }

  function rename(next: string) {
    if (!threadId) return;
    const previous = title;
    onRenamed?.(next);
    renameThread(threadId, next).catch((err) => {
      onRenamed?.(previous);
      setError(errorMessage(err, "Could not rename chat"));
    });
  }

  async function handleSend(text: string, quote: Quote | null, files: File[] = []) {
    // Sending is the owner asking to see the reply, so it brings them to the end.
    atBottomRef.current = true;
    jumpingRef.current = false;
    setAtBottom(true);
    scrollTranscriptToEnd();
    // The bubble is what history will record, so the recorded one replaces it:
    // the prompt the model reads, with a marker line per file.
    const attachments = files.map(attachmentOf);
    const prompt = withQuote(quote, text || (quote && attachments.length ? uploadPlaceholder(attachments) : text));
    setMessages((current) => [...current, { id: liveId(), live: true, role: "user", text: recordedText(prompt, attachments), at: new Date().toISOString() }]);
    try {
      const uploads = await Promise.all(files.map(encodeUpload));
      let target = threadRef.current;
      if (!target) {
        target = await createThread();
        threadRef.current = target;
        onThreadCreated?.(target);
      }
      await sendChatMessage(target, text, quote ? { text: quote.text, own_message: quote.ownMessage } : null, uploads);
    } catch (err) {
      setError(errorMessage(err, "Failed to send"));
    }
  }

  const sentInitial = useRef<number | null>(null);
  useEffect(() => {
    if (!initialMessage || threadId || sentInitial.current === initialMessage.key) return;
    sentInitial.current = initialMessage.key;
    onInitialMessageSent?.();
    void handleSend(initialMessage.text, null);
    // handleSend reads refs and setters only; the key is what decides a send.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [initialMessage?.key, threadId]);

  // retry sends the owner's message behind a reply again, as a new turn. The
  // earlier exchange stays in the transcript, so a retry never rewrites history.
  // A message's files are not kept, so one sent with files and no words has
  // nothing to send again; retryable says whether there is.
  function retryText(userIndex: number) {
    const { quote: quoted, ownMessage, body } = splitQuote(messages[userIndex].text);
    return { quote: quoted === null ? null : { text: quoted, ownMessage }, body: splitAttachments(body).body };
  }

  function retry(userIndex: number) {
    const { quote: quoted, body } = retryText(userIndex);
    handleSend(body, quoted);
  }

  async function handleStop() {
    if (!threadId) return;
    try {
      await stopChatTurn(threadId);
    } catch (err) {
      setError(errorMessage(err, "Could not stop the reply"));
    }
  }

  async function handleApproval(approvalId: string, approved: boolean) {
    const decided = approvals.find((approval) => approval.id === approvalId);
    if (decided) setDecisions((current) => [...current, { id: decided.id, summary: decided.summary, approved }]);
    setApprovals((current) => current.filter((approval) => approval.id !== approvalId));
    try {
      await approveChatDecision(approvalId, approved);
    } catch (err) {
      setError(errorMessage(err, "Failed to record decision"));
    }
  }

  const pressed = messages.find((message) => message.id === pressedMessage) ?? null;
  const pressedBody = pressed ? (pressed.role === "user" ? splitQuote(pressed.text).body : pressed.text) : "";
  return (
    <div className="app-canvas flex h-full flex-col">
      {/* No rule or fill: the header sits on the page, and only the title shows a
          soft highlight when hovered. */}
      <header className="flex h-14 shrink-0 items-center gap-2 px-4 sm:px-8">
        {onOpenSidebar && (
          <button
            type="button"
            onClick={onOpenSidebar}
            className="-ml-2 flex h-11 w-11 shrink-0 items-center justify-center rounded-control text-neutral-700 transition-colors hover:bg-neutral-100 hover:text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring/40 lg:hidden"
            aria-label="Open sidebar"
            title="Open sidebar"
          >
            <MenuIcon />
          </button>
        )}
        <ThreadTitle title={title} renamable={threadId !== null} onRename={rename} />
        {onNewChat && (
          <button
            type="button"
            onClick={onNewChat}
            className="ml-auto flex h-11 w-11 shrink-0 items-center justify-center rounded-control text-neutral-700 transition-colors hover:bg-neutral-100 hover:text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring/40 lg:hidden"
            aria-label="New chat"
            title="New chat"
          >
            <PlusIcon />
          </button>
        )}
      </header>
      <div className="relative flex min-h-0 flex-1 flex-col">
      <div
        ref={transcriptRef}
        onScroll={onTranscriptScroll}
        onPointerDown={(event) => {
          // A finger or a wheel takes the scroll back from Jump to latest.
          jumpingRef.current = false;
          if (touch) startMessagePress(event);
        }}
        onWheel={() => {
          jumpingRef.current = false;
        }}
        onPointerUp={cancelMessagePress}
        onPointerMove={cancelMessagePress}
        onPointerCancel={cancelMessagePress}
        onPointerLeave={cancelMessagePress}
        onContextMenu={touch ? (event) => event.preventDefault() : undefined}
        className="scrollbar-slim relative min-h-0 flex-1 overflow-y-auto"
      >
        {pressed && (
          <MessageSheet
            at={pressed.at}
            onReply={() => {
              setQuote(replyQuote(pressedBody, pressed.role === "assistant"));
              setPressedMessage(null);
            }}
            onCopy={async () => {
              await copyText(pressedBody);
              setPressedMessage(null);
            }}
            onClose={() => setPressedMessage(null)}
          />
        )}
        {selection && !touch && (
          <button
            type="button"
            // mousedown would collapse the selection before click fires.
            onPointerDown={(event) => event.stopPropagation()}
            onMouseDown={(event) => event.preventDefault()}
            onClick={() => {
              setQuote({ text: selection.text, ownMessage: selection.ownMessage });
              document.getSelection()?.removeAllRanges();
              clearSelection();
            }}
            style={{ top: selection.top, left: selection.left }}
            className={cn(
              "absolute z-10 flex -translate-y-[calc(100%+8px)] items-center gap-2 rounded-control bg-foreground px-3.5 py-2 text-small font-medium text-background shadow-lg",
              "hover:opacity-90 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring/40",
            )}
          >
            Reply
            <ReplyIcon className="h-4 w-4" />
          </button>
        )}
        <div ref={contentRef} className="mx-auto flex w-full max-w-4xl flex-col gap-5 px-4 py-6 sm:gap-7 sm:px-8 sm:py-10">
          {messages.length === 0 && !typing && loaded && (
            <div className="py-16 text-center">
              <p className="font-voice text-title text-neutral-700">What can I do for you?</p>
            </div>
          )}
          {messages.map((message, index) => {
            const isUser = message.role === "user";
            if (isUser) {
              const { quote: quoted, body: recorded } = splitQuote(message.text);
              const { body, attachments } = splitAttachments(recorded);
              const isQueued = typing && message.id.startsWith("pending-");
              return (
                <div key={message.id} data-message-id={message.id} data-role="user" className={cn("group flex flex-col items-end gap-1", entrance(message.id))}>
                  <div className="max-w-[88%] rounded-card bg-surface px-4 py-3 text-small text-foreground sm:max-w-[72%] sm:px-5">
                    {quoted !== null && (
                      <div className="mb-2.5 flex items-start rounded-control bg-black/5 px-3 py-2">
                        <span aria-hidden="true" className="mr-2.5 w-0.5 shrink-0 self-stretch rounded-full bg-muted-foreground/50" />
                        <p className="line-clamp-4 whitespace-pre-line break-words text-caption text-foreground/75">{quoted}</p>
                      </div>
                    )}
                    {attachments.length > 0 && (
                      <div className={cn("flex flex-wrap gap-1.5", body.trim() && "mb-2")}>
                        {attachments.map((attachment, i) => (
                          <span key={i} className="flex max-w-full items-center gap-1.5 rounded-control bg-black/5 px-2 py-1 text-caption text-foreground/80">
                            <PaperclipIcon className="h-3.5 w-3.5 shrink-0" />
                            <span className="truncate">{attachment.name || (attachment.kind === "image" ? "Image" : "File")}</span>
                          </span>
                        ))}
                      </div>
                    )}
                    {body.trim() && <MessageBody text={body} isUserBubble />}
                  </div>
                  {isQueued && (
                    <span className="px-1 text-caption text-muted-foreground">Queued for next step</span>
                  )}
                  {/* A finger has no hover to reveal a footer with, and a 44 px
                      row under every message made the phone scroll mostly
                      chrome; a long press opens the same actions and the time. */}
                  {!touch && <MessageFooter text={body} at={message.at} touch={touch} alwaysVisible={false} />}
                </div>
              );
            }
            // Reasoning is drawn inside the activity of the reply it led to
            // (or the running turn's), never as a block of its own.
            if (message.text.startsWith(THINKING_PREFIX)) {
              const hasReply = messages.slice(index + 1).some((next) => next.role === "user" || !next.text.startsWith(THINKING_PREFIX));
              if (hasReply || typing) return null;
              return (
                <div key={message.id} data-role="assistant" className={entrance(message.id)}>
                  <TurnActivity thoughts={thoughtsBefore(messages, index + 1)} steps={[]} seconds={null} live={false} onOpenTraces={onOpenTraces} />
                </div>
              );
            }
            const activity = message.activity;
            const thoughts = thoughtsBefore(messages, index);
            const isLatest = index === lastAssistantIndex;
            // Retry re-sends the owner message before this reply, and only on the
            // latest reply once the turn has finished.
            const previous = isLatest && !typing ? previousUserIndex(index) : -1;
            const retryFrom = previous >= 0 && retryText(previous).body.trim() !== "" ? previous : -1;
            return (
              <div key={message.id} data-message-id={message.id} data-role="assistant" className={cn("group flex flex-col gap-3 text-small", entrance(message.id))}>
                {((activity?.steps.length ?? 0) > 0 || thoughts.length > 0) && (
                  <TurnActivity thoughts={thoughts} steps={activity?.steps ?? []} seconds={activity?.seconds ?? null} live={false} onOpenTraces={onOpenTraces} />
                )}
                <MessageBody text={message.text} isUserBubble={false} />
                {(!touch || isLatest) && (
                  <MessageFooter
                    text={message.text}
                    at={message.at}
                    touch={touch}
                    alwaysVisible={touch || isLatest}
                    onRetry={retryFrom >= 0 ? () => retry(retryFrom) : undefined}
                  />
                )}
              </div>
            );
          })}
          {typing && <TurnActivity thoughts={thoughtsBefore(messages, messages.length)} steps={liveSteps} seconds={null} live />}
          {typing && isDrawing(liveSteps) && <ImagePlaceholder />}
          {approvals.map((approval) => (
            <ApprovalCard key={approval.id} approval={approval} onDecide={(approved) => handleApproval(approval.id, approved)} />
          ))}
          {decisions.map((decision) => (
            <p key={decision.id} className="flex items-center gap-2 text-caption text-muted-foreground">
              <span className="font-medium text-foreground">
                {decision.approved ? "Allowed" : "Not allowed"}
              </span>
              <span className="truncate">{decision.summary}</span>
            </p>
          ))}
          {error && (
            <p className="rounded-control bg-tomato-soft px-3 py-2 text-small text-tomato" role="alert">
              {error}
            </p>
          )}
        </div>
      </div>
      {/* The fade lets the transcript dissolve into the composer rather than
          stopping at a hard edge; the jump control appears once the owner has
          scrolled away from the latest reply. */}
      <div aria-hidden="true" className="pointer-events-none absolute inset-x-0 bottom-0 h-12 bg-gradient-to-t from-background to-transparent" />
      {!atBottom && (
        <button
          type="button"
          onClick={jumpToBottom}
          aria-label="Jump to latest"
          title="Jump to latest"
          className="absolute bottom-3 left-1/2 z-10 flex h-9 w-9 -translate-x-1/2 items-center justify-center rounded-full border border-border bg-background text-foreground shadow-lift transition-colors hover:bg-neutral-100 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring/40"
        >
          <ArrowDownIcon className="h-4 w-4" />
        </button>
      )}
      </div>
      <Composer
        onSend={handleSend}
        onStop={handleStop}
        running={typing}
        quote={quote}
        onClearQuote={() => setQuote(null)}
        draftKey={threadId ?? "new"}
      />
    </div>
  );
}

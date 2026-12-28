import { useCallback, useEffect, useState, type CSSProperties, type ReactNode } from "react";
import { applyLook, applyTheme, checkSession, clearLook, clearSession, getAgent, getMode, logout, sessionEvents, writes, type Account, type Login, type Mode, type Theme } from "../lib/api";
import { isTheme } from "../lib/theme";
import { LoginPage } from "../auth/LoginPage";
import { WebLoginLinkPage, afterWebLoginLink, currentUsernameFor, takeWebLoginToken } from "../auth/WebLoginLinkPage";
import { ChatPage } from "../chat/ChatPage";
import { ConfigPage, type SectionId } from "../settings/ConfigPage";
import { SettingsDialog } from "../settings/SettingsDialog";
import { TracesPage } from "../traces/TracesPage";
import { SafeModePage } from "./SafeModePage";
import { runningExtensions, visibleFeatures } from "../extensions";
import { SchedulesPage } from "../schedules/SchedulesPage";
import { CustomizePage } from "../customize/CustomizePage";
import { SetupPage } from "../auth/SetupPage";
import { HomePage } from "../chat/HomePage";
import { RestartBar } from "./RestartBar";
import { ThreadSidebar } from "../chat/ThreadSidebar";
import { PanelIcon } from "../components/ui/icons";
import { useStoredFlag } from "../components/ui/sidebar";
import { pathForThread, pathForView, threadIdForPath, viewForPath, type View } from "./routing";
import { isEdgeSwipe, useMediaQuery, useVisibleFrame, useWide } from "../lib/viewport";

type Status = "checking" | "setup" | "authenticated" | "unauthenticated";

// The rail is pinned beside the page from lg (1024 px) up and is a drawer
// below it. At md it was pinned, and on an iPad held upright it took 244 of
// 820 px from the page; as a drawer the page gets the whole width there.
const RAIL_PINNED = "(min-width: 1024px)";

export function App() {
  const [status, setStatus] = useState<Status>("checking");
  const [mode, setMode] = useState<Mode>("normal");
  const [theme, setTheme] = useState<Theme>("system");
  const [loginKind, setLoginKind] = useState<Login>("password");
  const [account, setAccount] = useState<Account | undefined>(undefined);
  // What the server says is switched on. Null until the session answers, so the
  // rail does not offer Finance before the page knows it exists.
  const [features, setFeatures] = useState<string[] | null>(null);
  // Whether the signed-in account is an admin. A courtesy for what the panel
  // draws: the server answers 403 to a user whatever the panel offers.
  const [admin, setAdmin] = useState(false);
  // Whether config.yaml has changed since this process started. The panel
  // shows one restart bar for it, rechecked after each write.
  const [restartPending, setRestartPending] = useState(false);
  // A Telegram /web link lands on /auth/link#token=…: the token is taken
  // out of the address bar once, on the first render, and held in memory
  // until the person clicks Continue. A refresh afterwards finds no token
  // and has to ask Telegram for a new link, which is the intended cost.
  const [webLoginToken, setWebLoginToken] = useState<string | null>(() => {
    if (typeof window === "undefined" || window.location.pathname !== "/auth/link") return null;
    return takeWebLoginToken(window.location, window.history);
  });
  const [view, setView] = useState<View>(() =>
    viewForPath(typeof window === "undefined" ? "/" : window.location.pathname),
  );
  const [activeThreadId, setActiveThreadId] = useState<string | null>(() =>
    typeof window === "undefined" ? null : threadIdForPath(window.location.pathname),
  );
  const [activeThreadTitle, setActiveThreadTitle] = useState("New chat");
  const [draftChatOpen, setDraftChatOpen] = useState(false);
  // Whether a chat has been picked, or could not be. The rail picks the first
  // one when its list lands; until then the work area stays blank rather than
  // asking for a choice that is about to be made.
  const [chatPicked, setChatPicked] = useState(false);
  const [sidebarReloadKey, setSidebarReloadKey] = useState(0);
  // The extension window open over the current view, by extension id. An extension opens
  // as a popup rather than replacing the view, so the owner returns to the same
  // chat or page when it closes.
  const [activeExtension, setActiveExtension] = useState<string | null>(null);
  // Whether the rail is showing. Two layouts, two flags. At lg and up the rail
  // is an inline column the owner can close to give the content the whole
  // window; that choice is remembered per device and starts open. Below lg the
  // rail is an off-canvas drawer, and it always starts closed and is never
  // remembered: one flag for both meant that leaving the column open on a
  // laptop opened the drawer over the page on the next phone-sized visit (an
  // iPad turned upright, a narrowed window), and closing the drawer on a phone
  // closed the column on the desktop too.
  const railPinned = useMediaQuery(RAIL_PINNED);
  const [pinnedOpen, setPinnedOpen] = useStoredFlag("eggy.chat.sidebar", true);
  const [drawerOpen, setDrawerOpen] = useState(false);
  const sidebarOpen = railPinned ? pinnedOpen : drawerOpen;
  const setSidebarOpen = useCallback(
    (next: boolean) => (railPinned ? setPinnedOpen(next) : setDrawerOpen(next)),
    [railPinned, setPinnedOpen],
  );
  // Crossing the breakpoint closes the drawer, so growing a window past lg and
  // back never brings the drawer back on its own.
  useEffect(() => {
    if (railPinned) setDrawerOpen(false);
  }, [railPinned]);

  // The phone's gestures for the rail: a swipe from the left edge opens it, and
  // a swipe left closes it. Only a touch starts either, so a mouse is unaffected.
  const visible = useVisibleFrame();
  useEffect(() => {
    let start: { x: number; y: number } | null = null;
    const down = (event: TouchEvent) => {
      const touch = event.touches[0];
      start = touch ? { x: touch.clientX, y: touch.clientY } : null;
    };
    const up = (event: TouchEvent) => {
      const touch = event.changedTouches[0];
      if (!start || !touch || window.matchMedia(RAIL_PINNED).matches) return;
      const end = { x: touch.clientX, y: touch.clientY };
      if (!sidebarOpen && isEdgeSwipe(start, end)) setSidebarOpen(true);
      else if (sidebarOpen && start.x - end.x >= 60 && Math.abs(end.y - start.y) <= (start.x - end.x) / 2) setSidebarOpen(false);
      start = null;
    };
    window.addEventListener("touchstart", down, { passive: true });
    window.addEventListener("touchend", up, { passive: true });
    return () => {
      window.removeEventListener("touchstart", down);
      window.removeEventListener("touchend", up);
    };
  }, [sidebarOpen, setSidebarOpen]);

  useEffect(() => {
    const handlePopState = () => {
      setView(viewForPath(window.location.pathname));
      setActiveThreadId(threadIdForPath(window.location.pathname));
    };
    window.addEventListener("popstate", handlePopState);
    return () => window.removeEventListener("popstate", handlePopState);
  }, []);

  // On a wide screen Settings is a popup over the page the owner was on, so
  // that page is remembered and stays drawn underneath; closing the popup
  // returns to it. On a phone Settings is a page of its own.
  const wide = useWide();
  const [underView, setUnderView] = useState<View>(() => (view === "settings" ? "chat" : view));
  const shownView: View = view === "settings" && wide ? underView : view;

  function openThread(id: string | null) {
    setActiveThreadId(id);
    setDraftChatOpen(id === null);
    setChatPicked(true);
    const nextPath = id ? pathForThread(id) : pathForView("chat");
    if (window.location.pathname !== nextPath) window.history.pushState({}, "", nextPath);
  }

  // A question asked on Home, waiting for the new chat to send it. It is held
  // here rather than in storage so a reload never sends it twice.
  const [askOnOpen, setAskOnOpen] = useState<{ text: string; key: number } | null>(null);
  function askFromHome(text: string, send: boolean) {
    if (!send) return startNewChatWithDraft(text);
    setAskOnOpen((current) => ({ text, key: (current?.key ?? 0) + 1 }));
    openThread(null);
    goTo("chat");
  }

  function startNewChatWithDraft(draft?: string) {
    if (draft) {
      try {
        sessionStorage.setItem("eggy.draft.new", draft);
      } catch {
        // Ignore storage errors.
      }
    }
    openThread(null);
    goTo("chat");
  }

  function navigate(next: View) {
    const path = next === "chat" && activeThreadId ? pathForThread(activeThreadId) : pathForView(next);
    if (window.location.pathname !== path) window.history.pushState({}, "", path);
    if (next === "settings" && view !== "settings") setUnderView(view);
    setView(next);
  }

  // Settings opens on My settings, or on the section a link elsewhere names.
  // The key remounts the page, so a second link to another section lands there.
  const [settingsSection, setSettingsSection] = useState<{ id: SectionId; key: number }>({ id: "personal", key: 0 });
  function openSettings(section: SectionId = "personal") {
    setSettingsSection((current) => ({ id: section, key: current.key + 1 }));
    goTo("settings");
  }

  // A write may have put config.yaml out of step with the running process, so
  // each one asks the server again. Several saves in a row cost one check.
  useEffect(() => {
    let timer: ReturnType<typeof setTimeout> | undefined;
    const recheck = () => {
      clearTimeout(timer);
      timer = setTimeout(() => {
        checkSession()
          .then((session) => setRestartPending(session.restartPending === true))
          .catch(() => {});
      }, 300);
    };
    writes.addEventListener("write", recheck);
    return () => {
      clearTimeout(timer);
      writes.removeEventListener("write", recheck);
    };
  }, []);

  function goTo(next: View) {
    // Picking a destination leaves any extension that was filling the work area.
    setActiveExtension(null);
    navigate(next);
    setDrawerOpen(false);
  }

  function openExtension(extensionId: string) {
    setActiveExtension(extensionId);
    setDrawerOpen(false);
  }

  useEffect(() => {
    // The mode probe decides which app this is before the session decides
    // which screen: in safe mode chat and settings do not exist, so rendering
    // them and letting each request fail would be noise around the one thing
    // the owner can act on. A probe that itself fails is treated as normal --
    // an old server that predates the route still runs the agent.
    getMode()
      .then((probe) => {
        setMode(probe.mode);
        setTheme(probe.theme);
        setLoginKind(probe.login);
        applyTheme(probe.theme);
        if (probe.mode === "setup") {
          setStatus("setup");
          return false;
        }
        return true;
      })
      .catch(() => {
        setMode("normal");
        applyTheme("system");
        return true;
      })
      .then((needsSession) => {
        if (!needsSession) return;
        checkSession()
          .then((session) => {
            setAccount(session.account);
            setFeatures(session.features ?? []);
            setAdmin(session.admin === true);
            setRestartPending(session.restartPending === true);
            setStatus("authenticated");
          })
          .catch(() => {
            // Nobody is signed in, so no one's look applies: the cached one
            // belonged to whoever used this browser last.
            clearLook();
            setStatus("unauthenticated");
          });
      });
  }, []);

  // Once signed in, the person's own palette replaces the deployment default
  // the probe applied, so a Dark choice follows them to every browser. An
  // account that has not chosen keeps the default.
  useEffect(() => {
    if (status !== "authenticated") return;
    getAgent()
      .then((selection) => {
        if (isTheme(selection.theme)) {
          setTheme(selection.theme);
          applyTheme(selection.theme);
        }
        if (selection.look) applyLook(selection.look);
      })
      .catch(() => {});
  }, [status]);

  // A request anywhere that finds the session gone announces it once, here,
  // so no page or card has to check for an expired session itself.
  useEffect(() => {
    const expired = () => endSession();
    sessionEvents.addEventListener("expired", expired);
    return () => sessionEvents.removeEventListener("expired", expired);
    // endSession only calls state setters, which React keeps stable.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, []);

  // Leaving a session -- by choice or because the server said it is gone --
  // forgets everything the previous person had open: the thread, the draft,
  // the cached session. The next sign-in on this tab starts from nothing.
  function endSession() {
    clearSession();
    clearLook();
    setAccount(undefined);
    setFeatures(null);
    setActiveThreadId(null);
    setActiveThreadTitle("New chat");
    setDraftChatOpen(false);
    setChatPicked(false);
    setActiveExtension(null);
    setSidebarReloadKey((key) => key + 1);
    setStatus("unauthenticated");
  }

  async function signOut() {
    try {
      await logout();
    } finally {
      endSession();
    }
  }

  if (webLoginToken !== null) {
    return (
      <WebLoginLinkPage
        token={webLoginToken}
        currentUsername={account?.username ?? currentUsernameFor()}
        onSignedIn={() => {
          setWebLoginToken(null);
          afterWebLoginLink()
            .then((session) => {
              setAccount(session.account);
              setFeatures(session.features ?? []);
            setAdmin(session.admin === true);
            setRestartPending(session.restartPending === true);
              setStatus("authenticated");
            })
            .catch(() => setStatus("unauthenticated"));
          navigate("home");
        }}
      />
    );
  }

  if (status === "checking") {
    return (
      <div className="app-canvas flex min-h-dvh flex-col items-center justify-center gap-3 text-muted-foreground">
        <span className="h-6 w-6 animate-spin rounded-full border-2 border-border border-t-primary" />
        <span className="text-small">Loading...</span>
      </div>
    );
  }
  if (status === "setup") return <SetupPage />;
  if (status === "unauthenticated") {
    return (
      <LoginPage
        login={loginKind}
        onLoggedIn={() => {
          checkSession()
            .then((session) => {
              setAccount(session.account);
              setFeatures(session.features ?? []);
            setAdmin(session.admin === true);
            setRestartPending(session.restartPending === true);
            })
            .catch(() => {});
          // Signing in always lands on Home, whatever page was showing before.
          navigate("home");
          setStatus("authenticated");
        }}
      />
    );
  }

  if (mode === "safe") {
    return <SafeModePage />;
  }

  // Only an extension whose feature is running can be open; a stale id from before
  // a restart finds nothing and the view underneath shows.
  const shownFeatures = visibleFeatures(features ?? [], admin);
  const activeExtensionDef = runningExtensions(shownFeatures).find((extension) => extension.id === activeExtension);
  // A chat with a thread or draft open draws its own header, which carries the
  // menu control on a phone; every other view gets the top bar instead.

  // viewport-fit=cover lets the page run under a phone's notch or Dynamic
  // Island when it is turned sideways; the root keeps its content out of those
  // side insets. The top inset stays zero because the home-screen app keeps
  // the default (opaque) status bar, declared in index.html.
  return (
    <div data-keyboard={visible?.keyboard ? "open" : undefined} className="relative flex h-dvh flex-col overflow-hidden bg-background pl-[env(safe-area-inset-left)] pr-[env(safe-area-inset-right)] lg:flex-row" style={visible ? ({ height: visible.height, top: visible.top, "--keyboard-inset": `${visible.below}px` } as CSSProperties) : undefined}>
      {sidebarOpen && (
        <div
          className="scrim absolute inset-0 z-20 backdrop-blur-[2px] lg:hidden"
          onClick={() => setSidebarOpen(false)}
          aria-hidden="true"
        />
      )}
      {/* The rail slides in and out from the left; RailFrame says how. */}
      <RailFrame open={sidebarOpen}>
        <ThreadSidebar
          activeThreadId={activeThreadId}
          onSelect={(id) => openThread(id)}
          onStartNew={() => openThread(null)}
          onListFailed={() => setChatPicked(true)}
          onActiveTitleChange={setActiveThreadTitle}
          onCollapse={() => setSidebarOpen(false)}
          onDeleted={(id) => {
            // Only the open chat needs clearing; deleting some other row
            // should leave the current conversation alone.
            if (activeThreadId === id) openThread(null);
          }}
          reloadKey={sidebarReloadKey}
          draftOpen={draftChatOpen}
          view={shownView}
          onNavigate={goTo}
          features={shownFeatures}
          onOpenExtension={openExtension}
          onOpenSettings={() => openSettings()}
          account={account}
          onLogout={signOut}
          theme={theme}
          onThemeChange={setTheme}
        />
      </RailFrame>

      {/* At lg and up, the reopen control holds its own gutter, so no page has to
          leave room for it under its heading. On a phone that gutter would be
          empty width, so the control becomes a menu button in a top bar instead,
          and a chat's own header carries it. */}
      {/* The reopen control's gutter widens as the rail closes and narrows as
          it opens, on the rail's curve, so the page moves once, not twice. */}
      <div
        {...({ inert: sidebarOpen ? "" : undefined } as Record<string, string | undefined>)}
        className={`hidden shrink-0 justify-center overflow-hidden pt-1.5 transition-[width,opacity] duration-300 ease-[cubic-bezier(0.32,0.72,0,1)] motion-reduce:transition-none lg:flex ${
          sidebarOpen ? "w-0 opacity-0" : "w-14 opacity-100"
        }`}
      >
        <button
          type="button"
          onClick={() => setSidebarOpen(true)}
          className="flex h-11 w-11 shrink-0 items-center justify-center rounded-control text-muted-foreground transition-colors hover:bg-neutral-100 hover:text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring/40"
          aria-label="Open sidebar"
          title="Open sidebar"
        >
          <PanelIcon />
        </button>
      </div>

      {/* Under an open drawer the page is out of reach, for a screen reader and
          the tab key as much as for a finger. */}
      <div {...({ inert: drawerOpen && !railPinned ? "" : undefined } as Record<string, string | undefined>)} className="flex min-h-0 min-w-0 flex-1 flex-col">
        {restartPending && <RestartBar />}
        <div className="flex min-h-0 min-w-0 flex-1">
        {activeExtensionDef ? (
          // An extension takes the whole work area beside the rail. It draws its
          // own heading and close control, so there is no shared top bar.
          <div className="min-h-0 min-w-0 flex-1 overflow-hidden">
            <activeExtensionDef.Panel onClose={() => setActiveExtension(null)} onOpenSidebar={() => setSidebarOpen(true)} />
          </div>
        ) : shownView === "home" ? (
          <div className="min-h-0 min-w-0 flex-1">
            <HomePage
              name={account?.name || account?.username}
              features={shownFeatures}
              onOpenExtension={openExtension}
              onOpenSidebar={() => setSidebarOpen(true)}
              onNavigate={(next) => goTo(next)}
              onOpenSettings={openSettings}
              onNewChat={() => startNewChatWithDraft()}
              onAsk={askFromHome}
            />
          </div>
        ) : shownView === "chat" ? (
          activeThreadId || draftChatOpen ? (
            <div className="min-w-0 flex-1">
              <ChatPage
                threadId={activeThreadId}
                title={activeThreadTitle}
                onMessageResolved={() => setSidebarReloadKey((key) => key + 1)}
                onRenamed={(next) => {
                  setActiveThreadTitle(next);
                  setSidebarReloadKey((key) => key + 1);
                }}
                onThreadCreated={(id) => {
                  setActiveThreadId(id);
                  setDraftChatOpen(false);
                  const nextPath = pathForThread(id);
                  if (window.location.pathname !== nextPath) window.history.replaceState({}, "", nextPath);
                }}
                onOpenSidebar={sidebarOpen ? undefined : () => setSidebarOpen(true)}
                onNewChat={() => openThread(null)}
                onOpenTraces={() => goTo("traces")}
                initialMessage={activeThreadId ? undefined : askOnOpen ?? undefined}
                onInitialMessageSent={() => setAskOnOpen(null)}
              />
            </div>
          ) : !chatPicked ? (
            <div className="app-canvas flex-1" role="status" aria-label="Loading chats" />
          ) : (
            <div className="app-canvas flex flex-1 flex-col items-center justify-center gap-4 px-6 text-center">
              <p className="text-small text-muted-foreground">Select a chat or start a new one.</p>
              <div className="flex flex-wrap items-center justify-center gap-2">
                <button
                  type="button"
                  onClick={() => openThread(null)}
                  className="inline-flex h-9 items-center justify-center rounded-control bg-foreground px-4 text-small font-medium text-background transition-opacity hover:opacity-90"
                >
                  New chat
                </button>
                {!sidebarOpen && (
                  <button
                    type="button"
                    onClick={() => setSidebarOpen(true)}
                    className="inline-flex h-9 items-center justify-center rounded-control border border-border px-4 text-small font-medium text-foreground transition-colors hover:bg-neutral-100"
                  >
                    Open sidebar
                  </button>
                )}
              </div>
            </div>
          )
        ) : shownView === "scheduled" ? (
          <div className="min-h-0 min-w-0 flex-1">
            <SchedulesPage
              onOpenSidebar={() => setSidebarOpen(true)}
              onNewSchedule={() => startNewChatWithDraft("Remind me ")}
            />
          </div>
        ) : shownView === "customize" ? (
          <div className="min-h-0 min-w-0 flex-1">
            <CustomizePage features={shownFeatures} admin={admin} onOpenSidebar={() => setSidebarOpen(true)} />
          </div>
        ) : shownView === "traces" ? (
          <div className="min-h-0 min-w-0 flex-1">
            <TracesPage
              onOpenSidebar={() => setSidebarOpen(true)}
              onOpenTracingSettings={admin ? () => openSettings("advanced") : undefined}
            />
          </div>
        ) : shownView === "settings" ? (
          <div className="min-h-0 min-w-0 flex-1">
            <ConfigPage
              key={settingsSection.key}
              initialSection={settingsSection.id}
              theme={theme}
              onThemeChange={setTheme}
              admin={admin}
              onOpenSidebar={() => setSidebarOpen(true)}
            />
          </div>
        ) : null}
        </div>
      </div>

      {view === "settings" && wide && (
        <SettingsDialog
          section={settingsSection.id}
          sectionKey={settingsSection.key}
          onClose={() => goTo(underView)}
          theme={theme}
          onThemeChange={setTheme}
          restartPending={restartPending}
          admin={admin}
        />
      )}
    </div>
  );
}

// RailFrame holds the rail. Below lg it is an overlay pinned to the viewport's
// height (absolute inset-y-0), and the inner wrapper passes that height on
// (h-full) so ThreadSidebar's own h-full resolves: without it the sidebar grows
// with its chat list and the account footer falls off the screen. At lg and up
// its grid column grows from 0fr to 1fr while the rail inside translates from
// -100% to 0 on the same curve, so the rail's right edge rides the column's
// edge: the page beside it gives up and reclaims the width smoothly, and
// nothing overlaps. A closed rail stays mounted (so it can animate) but inert,
// out of the tab order and the accessibility tree.
export function RailFrame({ open, children }: { open: boolean; children: ReactNode }) {
  return (
    <div
      {...({ inert: open ? undefined : "" } as Record<string, string | undefined>)}
      data-rail-frame
      className={`absolute inset-y-0 left-0 z-30 shrink-0 transition-[transform,grid-template-columns] duration-300 ease-[cubic-bezier(0.32,0.72,0,1)] motion-reduce:transition-none lg:static lg:grid lg:grid-rows-[minmax(0,1fr)] lg:translate-x-0 ${
        open ? "translate-x-0 shadow-lift lg:grid-cols-[minmax(0,1fr)] lg:shadow-none" : "-translate-x-full lg:grid-cols-[minmax(0,0fr)]"
      }`}
    >
      {/* w-max keeps the rail its own width, so -100% is the rail's width,
          not the column's. The column's floor is 0 (minmax), not the rail's
          min-content: a bare 0fr track floors at its item's width, so the
          column never closed and left an empty rail-wide gutter. */}
      <div
        data-rail-inner
        className={`h-full w-max min-w-0 transition-transform duration-300 ease-[cubic-bezier(0.32,0.72,0,1)] motion-reduce:transition-none ${
          open ? "lg:translate-x-0" : "lg:-translate-x-full"
        }`}
      >
        {children}
      </div>
    </div>
  );
}

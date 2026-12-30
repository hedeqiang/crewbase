import { installExitGhosts } from "./lib/motion";
import { Suspense, useCallback, useEffect, useRef, useState } from "react";
import { lazyRetry } from "./lib/chunks";
import { Bell, CircleAlert, CircleCheck, X } from "lucide-react";
import { API, MemAPI, type AgentView, desktop, initToken, mobile, openExternal, setUnauthorizedHandler, setToken } from "./api";
import { t } from "./i18n";
import { applyTheme, connectEvents, disconnectEvents, dismissToast, docsEmbeddable, getState, isDocsLink, openDesk, openDocs, resync, sessionAgent, setOpenTopic, setState, type Toast, useStore } from "./store";
import { leaveTo, setOverlayCloser, startRouter } from "./router";
import { navigateTabs } from "./lib/tabNavigation";
import { actionOf } from "./shortcuts";
import { isComposing } from "./ime";
import { runShortcut } from "./actions";
import { ConvHeader, useNeedsYou } from "./components/Header";
import { SessionList } from "./components/SessionList";
import { Conversation } from "./components/Conversation";
import { emptyDraft, type Draft } from "./components/agentDraft";
import { pairParams } from "./lib/pairParams";
import { savedRelay, enableRelay } from "./tunnel";
import { ConfirmHost } from "./components/Confirm";
import { Logo } from "./components/Logo";
import { Skeleton } from "./components/Skeleton";
import { ErrorBoundary } from "./components/ErrorBoundary";
import { useUpdateNotesOpen } from "./updates";

// Loaded when first opened: most sessions never visit these screens/modals.
const Panel = lazyRetry(() => import("./components/Panel").then((m) => ({ default: m.Panel })));
const Settings = lazyRetry(() => import("./components/Settings").then((m) => ({ default: m.Settings })));
const Desk = lazyRetry(() => import("./components/Desk").then((m) => ({ default: m.Desk })));
const StudioSync = lazyRetry(() => import("./components/office/StudioSync"));
const StudioBall = lazyRetry(() => import("./components/StudioBall"));
const AchievementToastHost = lazyRetry(() => import("./components/AchievementToast").then((m) => ({ default: m.AchievementToastHost })));
const AddProviderDialog = lazyRetry(() => import("./components/settings/AddProvider").then((m) => ({ default: m.AddProviderDialog })));
const NewAgent = lazyRetry(() => import("./components/NewAgent").then((m) => ({ default: m.NewAgent })));
const Palette = lazyRetry(() => import("./components/Palette").then((m) => ({ default: m.Palette })));
const NewChannel = lazyRetry(() => import("./components/NewChannel").then((m) => ({ default: m.NewChannel })));
const UpdateNotes = lazyRetry(() => import("./components/Update").then((m) => ({ default: m.UpdateNotes })));
const TokenScreen = lazyRetry(() => import("./components/TokenScreen").then((m) => ({ default: m.TokenScreen })));
const PairScreen = lazyRetry(() => import("./components/PairScreen").then((m) => ({ default: m.PairScreen })));

const MODAL_SELECTOR = ".modal, [role=alertdialog], [role=dialog][aria-modal=true]";

export function App() {
  const authed = useStore((s) => s.authed);
  const lang = useStore((s) => s.lang);

  useEffect(() => {
    installExitGhosts();
    applyTheme(getState().theme);
    setUnauthorizedHandler(() => {
      disconnectEvents();
      setToken(null);
      setState({ authed: false, connected: false });
    });
    // opened from a relay before: every call goes through the tunnel
    const rl = savedRelay();
    if (rl && !desktop()) enableRelay(rl);
    if (pairParams()) return; // the pairing screen takes over
    const tok = initToken();
    if (!tok) {
      setState({ authed: false });
      return;
    }
    API.agents()
      .then((r) => {
        // the list the check fetched is shown at once (no second wait)
        const agents: Record<string, AgentView> = {};
        for (const a of r.agents) agents[a.id] = a;
        setState({ agents, agentsLoaded: true });
        start();
      })
      .catch((e) => {
        // 401 is handled above; network errors: keep trying via SSE reconnects.
        if (e?.status !== 401) start();
      });
  }, []);

  const [pairing, setPairing] = useState(() => pairParams());
  if (pairing)
    return (
      <Suspense fallback={null}>
        <PairScreen
          key={lang}
          code={pairing.code}
          relay={pairing.relay}
          onPaired={() => {
            setPairing(null);
            start();
          }}
        />
      </Suspense>
    );
  if (authed === null)
    return (
      <div className="boot" role="status" aria-label={t("common.loading")}>
        <Logo size={40} />
        <i className="bootbar" />
      </div>
    );
  if (!authed)
    return (
      <Suspense fallback={null}>
        <TokenScreen key={lang} onAuthed={start} />
      </Suspense>
    );
  return <Shell key={lang} />;
}

function start() {
  setState({ authed: true });
  // The address says where to be (a reload, a deep link): followed once
  // the first data is in, then kept in step (router.ts).
  void resync().then(() => startRouter());
  connectEvents();
}

function Shell() {
  const view = useStore((s) => s.view);
  // Wait for the initial chat route before showing either sidebar.
  const listOpen = useStore((s) => s.listOpen && (s.routed || s.view !== "chat"));
  const panelOpen = useStore((s) => s.panelOpen && s.routed);
  const connected = useStore((s) => s.connected);
  const current = useStore((s) => s.current);
  // a boolean, so the shell does not re-render on every agent/session change
  const hasAgent = useStore((s) => !!sessionAgent(s.current));
  const [draft, setDraft] = useState<Draft>(emptyDraft);
  const onTemplate = useCallback((d: Partial<Draft>) => setDraft({ ...emptyDraft(), ...d }), []);
  const showPanel = view === "chat" && panelOpen && hasAgent;
  const showList = listOpen && view !== "settings";
  const studioHost = useStore((s) => s.tier === "desktop" && s.routed && !!desktop()?.onStudioRequest);
  const studioBall = useStore((s) => s.tier === "desktop" && s.studioShortcut && s.routed);
  const { n: needs } = useNeedsYou();

  // A hidden login window never triggers the native first-show check.
  const ready = useStore((s) => s.routed && s.agentsLoaded && s.connected);
  useEffect(() => {
    if (ready) desktop()?.workbenchReady?.();
  }, [ready]);

  // Back first closes what is open on top (a dialog, ⌘K, an overlay), like
  // a native app: the same as Esc.
  useEffect(() => {
    setOverlayCloser(closeTopOverlay);
  }, []);

  // Desktop / mobile shell: dock / app icon badge = things waiting for the person.
  useEffect(() => {
    try {
      desktop()?.setBadge?.(needs);
      mobile()?.setBadge?.(needs);
    } catch {
      /* shell without badge support */
    }
  }, [needs]);

  // Links to the connected docs open them in the right panel.
  useEffect(() => {
    const click = (e: MouseEvent) => {
      if (e.button !== 0 || e.metaKey || e.ctrlKey || e.shiftKey || e.altKey) return;
      const a = (e.target as HTMLElement | null)?.closest?.("a[href]") as HTMLAnchorElement | null;
      if (!a || !isDocsLink(a.href) || !docsEmbeddable()) return;
      e.preventDefault();
      openDocs(a.href);
    };
    document.addEventListener("click", click, true);
    return () => document.removeEventListener("click", click, true);
  }, []);

  // Desktop / mobile shell: open external links in the system browser.
  useEffect(() => {
    if (!desktop()?.openExternal && !mobile()?.openExternal) return;
    const click = (e: MouseEvent) => {
      if (e.defaultPrevented) return;
      const a = (e.target as HTMLElement | null)?.closest?.("a[href]") as HTMLAnchorElement | null;
      if (!a || a.target !== "_blank" || !/^https?:/.test(a.href)) return;
      e.preventDefault();
      openExternal(a.href);
    };
    document.addEventListener("click", click);
    return () => document.removeEventListener("click", click);
  }, []);

  useEffect(() => {
    const key = (e: KeyboardEvent) => {
      if (e.defaultPrevented || isComposing(e)) return;
      const el = e.target as HTMLElement | null;
      const typing = !!el && (el.tagName === "INPUT" || el.tagName === "TEXTAREA" || el.tagName === "SELECT" || el.isContentEditable);
      // while a shortcut is being recorded in settings, keys belong to it
      if (el?.closest?.("[data-recording]") || navigateTabs(e, el)) return;
      if (e.key === "Tab") {
        // a <Dialog> keeps Tab inside itself (Dialog.tsx): not trapped twice
        if (el?.closest?.("[data-focus-trap]")) return;
        // Tab moving inside an open menu (a popover with fields) is the menu's
        if (document.activeElement?.closest(".menu[role=menu]")) return;
        // focus stays in the topmost dialog
        const dlgs = Array.from(document.querySelectorAll<HTMLElement>(MODAL_SELECTOR));
        const dlg = dlgs[dlgs.length - 1];
        if (!dlg) return;
        const f = Array.from(dlg.querySelectorAll<HTMLElement>('button:not([disabled]), [href], input:not([disabled]):not([type=hidden]), select:not([disabled]), textarea:not([disabled]), [tabindex]:not([tabindex="-1"])')).filter((x) => x.tabIndex >= 0 && x.offsetParent !== null);
        if (f.length === 0) return;
        const i = f.indexOf(document.activeElement as HTMLElement);
        if (i === -1 || (e.shiftKey && i === 0) || (!e.shiftKey && i === f.length - 1)) {
          e.preventDefault();
          (e.shiftKey ? f[f.length - 1] : f[0]).focus();
        }
        return;
      }
      if (e.key === "Escape") {
        const s = getState();
        // the new-agent page is a step aside: Esc goes back (the draft stays)
        if (!closeTopOverlay(e) && s.view === "newAgent" && !typing) leaveTo("chat");
        return;
      }
      const id = actionOf(e, typing);
      if (!id) return;
      // a bare key or Alt+arrow pressed in an open menu is not a shortcut for what is behind it
      if (!e.metaKey && !e.ctrlKey && document.querySelector(".menu[role=menu]")) return;
      e.preventDefault();
      // Global navigation would unmount the open editor and discard its form.
      if (document.querySelector(MODAL_SELECTOR) && !(id === "palette" && getState().palette)) return;
      runShortcut(id);
    };
    window.addEventListener("keydown", key);
    return () => window.removeEventListener("keydown", key);
  }, []);

  // Close overlays when shrinking into the overlay breakpoints, and restore
  // the sidebar when expanding back (e.g. after closing the built-in browser).
  useEffect(() => {
    const mqPanel = window.matchMedia("(max-width: 960px)");
    const onPanel = () => mqPanel.matches && setState({ panelOpen: false });
    mqPanel.addEventListener("change", onPanel);

    const mqList = window.matchMedia("(max-width: 820px)");
    let foldedForNarrow = false;
    const onList = () => {
      const s = getState();
      if (mqList.matches) {
        if (s.listOpen && (s.current || s.view !== "chat")) {
          foldedForNarrow = true;
          setState({ listOpen: false });
        }
      } else if (foldedForNarrow) {
        foldedForNarrow = false;
        setState({ listOpen: true });
      }
    };
    mqList.addEventListener("change", onList);
    return () => {
      mqPanel.removeEventListener("change", onPanel);
      mqList.removeEventListener("change", onList);
    };
  }, []);

  // on a phone with no conversation open the list is the page, not a drawer
  const listHome = showList && view === "chat" && !current;
  const cls = ["inner", showList ? "" : "nolist", showPanel ? "" : "nopanel", listHome ? "listhome" : ""].filter(Boolean).join(" ");
  return (
    <div className="app">
      {!connected && <div className="offline">{t("conn.offline")}</div>}
      <div className={cls}>
        {view === "settings" ? (
          <ErrorBoundary>
            <Suspense fallback={<div className="center"><div className="vb"><Skeleton /></div></div>}>
              <Settings />
            </Suspense>
          </ErrorBoundary>
        ) : (
          <>
            {showList && <SessionList />}
            {showList && <div className="ovscrim list-scrim" onClick={() => setState({ listOpen: false })} />}
            {view === "desk" ? (
              <ErrorBoundary>
                <Suspense fallback={<div className="center"><div className="vb"><Skeleton /></div></div>}>
                  <Desk />
                </Suspense>
              </ErrorBoundary>
            ) : (
              <div className="center">
                <ConvHeader panelVisible={showPanel} draftColor={draft.color} draftShape={draft.shape} draftFace={draft.face} draftLook={draft} />
                <ErrorBoundary resetKey={view === "newAgent" ? view : current}>
                  {view === "newAgent" ? (
                    <Suspense fallback={<div className="main"><div className="vb"><Skeleton /></div></div>}>
                      <NewAgent draft={draft} setDraft={setDraft} />
                    </Suspense>
                  ) : (
                    <Conversation onTemplate={onTemplate} />
                  )}
                </ErrorBoundary>
              </div>
            )}
            {showPanel && (
              <ErrorBoundary className="panel" resetKey={current}>
                <Suspense fallback={<aside className="panel"><div className="pbody"><Skeleton /></div></aside>}>
                  <Panel />
                </Suspense>
              </ErrorBoundary>
            )}
            {showPanel && <div className="ovscrim panel-scrim" onClick={() => setState({ panelOpen: false })} />}
          </>
        )}
      </div>
      {studioHost && <Suspense fallback={null}><StudioSync /></Suspense>}
      {studioBall && <Suspense fallback={null}><StudioBall /></Suspense>}
      <LazyPalette />
      <ConnectModel />
      <LazyNewChannel />
      <Toasts />
      <LazyAchievementToasts />
      <LazyUpdateNotes />
      <ConfirmHost />
    </div>
  );
}

function LazyPalette() {
  const open = useStore((s) => s.palette);
  if (!open) return null;
  return (
    <Suspense fallback={null}>
      <Palette />
    </Suspense>
  );
}

function LazyNewChannel() {
  const open = useStore((s) => s.newChannel);
  if (!open) return null;
  return (
    <Suspense fallback={null}>
      <NewChannel />
    </Suspense>
  );
}

function LazyAchievementToasts() {
  const pending = useStore((s) => s.achToasts.length > 0);
  if (!pending) return null;
  return (
    <Suspense fallback={null}>
      <AchievementToastHost />
    </Suspense>
  );
}

function LazyUpdateNotes() {
  const open = useUpdateNotesOpen();
  if (!open) return null;
  return (
    <Suspense fallback={null}>
      <UpdateNotes />
    </Suspense>
  );
}

// Never put private text in a toast or browser storage. A snooze or new
// development changes the delivery key and can be surfaced again.
function PersonalReminders() {
  const connected = useStore((s) => s.connected && s.tier === "desktop");
  const tick = useStore((s) => s.memoryTick);
  const team = useStore((s) => s.team);
  const viewing = useStore((s) => s.view === "desk" && s.desk === "memory");
  const dismissed = useRef(new Set<string>());
  const [due, setDue] = useState<string[]>([]);
  useEffect(() => {
    if (!connected || viewing) return;
    let live = true;
    let fetching = false;
    const poll = async () => {
      if (fetching || document.hidden) return;
      fetching = true;
      try {
        const keys = await MemAPI.due(team);
        if (live) {
          dismissed.current = new Set(keys.filter((k) => dismissed.current.has(k)));
          setDue(keys.filter((k) => !dismissed.current.has(k)));
        }
      } catch {
        if (live) setDue([]);
      } finally { fetching = false; }
    };
    void poll();
    const id = window.setInterval(poll, 30000);
    window.addEventListener("focus", poll);
    return () => {
      live = false;
      window.clearInterval(id);
      window.removeEventListener("focus", poll);
    };
  }, [connected, team, tick, viewing]);
  if (!connected || viewing || !due.length) return null;
  const dismiss = () => {
    due.forEach((k) => dismissed.current.add(k));
    setDue([]);
  };
  return (
    <div className="toast t-info">
      <Bell size={14} aria-hidden />
      <span className="toast-text">{t("pm.reminder", { n: due.length })}</span>
      <button type="button" className="linkbtn" onClick={() => { dismiss(); openDesk("memory", { pending: true }); }}>{t("pm.open")}</button>
      <button type="button" className="toast-x" aria-label={t("pm.dismiss")} onClick={dismiss}><X size={13} /></button>
    </div>
  );
}

function Toasts() {
  const toasts = useStore((s) => s.toasts);
  return (
    <div className="toasts" aria-live="polite">
      <PersonalReminders />
      {toasts.map((x) => (
        <ToastItem key={x.id} toast={x} />
      ))}
    </div>
  );
}

/** One toast: goes after its time, paused while the pointer or focus is on
 *  it; errors are announced at once (role=alert). */
function ToastItem({ toast: x }: { toast: Toast }) {
  const [paused, setPaused] = useState(false);
  const left = useRef(x.ms);
  useEffect(() => {
    if (paused) return;
    const started = Date.now();
    const id = window.setTimeout(() => dismissToast(x.id), left.current);
    return () => {
      window.clearTimeout(id);
      left.current = Math.max(1200, left.current - (Date.now() - started));
    };
  }, [paused, x.id]);
  return (
    <div
      className={"toast t-" + x.kind}
      role={x.kind === "error" ? "alert" : undefined}
      onMouseEnter={() => setPaused(true)}
      onMouseLeave={() => setPaused(false)}
      onFocus={() => setPaused(true)}
      onBlur={() => setPaused(false)}
    >
      {x.kind === "error" && <CircleAlert size={14} aria-hidden />}
      {x.kind === "success" && <CircleCheck size={14} aria-hidden />}
      <span className="toast-text">{x.text}</span>
      <button type="button" className="toast-x" aria-label={t("toast.dismiss")} title={t("toast.dismiss")} onClick={() => dismissToast(x.id)}>
        <X size={13} />
      </button>
    </div>
  );
}

/** 连接模型, opened from wherever a missing model is noticed. */
function ConnectModel() {
  const on = useStore((s) => s.connecting);
  const providers = useStore((s) => s.models?.providers);
  if (!on) return null;
  return (
    <Suspense fallback={null}>
      <AddProviderDialog existing={(providers ?? []).map((p) => p.id)} onClose={() => setState({ connecting: false })} />
    </Suspense>
  );
}

/** Closes the topmost dialog or overlay, as Esc and back do; false when
 *  nothing is open on top. With e (an Esc), dialogs that handle Esc
 *  themselves have their say first. */
function closeTopOverlay(e?: KeyboardEvent): boolean {
  // lightbox viewer sits above modals: close it first
  const viewer = document.querySelector<HTMLElement>(".mviewer");
  if (viewer) {
    if (!e) viewer.dispatchEvent(new MouseEvent("mousedown", { bubbles: true }));
    return true;
  }
  // a dialog: what clicking its backdrop does (the topmost one)
  const scrims = Array.from(document.querySelectorAll<HTMLElement>(".scrim, .ovscrim.show")).filter((x) => !x.classList.contains("list-scrim") && !x.classList.contains("panel-scrim"));
  const top = scrims[scrims.length - 1];
  if (top) {
    const close = () => top.dispatchEvent(new MouseEvent(top.classList.contains("ovscrim") ? "mousedown" : "click", { bubbles: true }));
    if (e) {
      // after the dialog's own handlers (later listeners on window): one
      // that handled Esc marks it, and a dialog that closed is gone
      setTimeout(() => {
        if (e.defaultPrevented || !top.isConnected) return;
        close();
      }, 0);
    } else close();
    return true;
  }
  const s = getState();
  if (s.palette) return setState({ palette: false }), true;
  if (s.newChannel) return setState({ newChannel: false }), true;
  if (s.hostConfirm) return setState({ hostConfirm: null }), true;
  // a channel's topic (话题) open beside its feed
  if (s.view === "chat" && s.current && s.openTopic[s.current] !== undefined) return setOpenTopic(s.current, null), true;
  // the list and the panel as overlays on a narrow window (aligned with 06-responsive.css)
  if (window.matchMedia("(max-width: 820px)").matches && s.listOpen) return setState({ listOpen: false }), true;
  if (window.matchMedia("(max-width: 960px)").matches && s.panelOpen && s.view === "chat") return setState({ panelOpen: false }), true;
  return false;
}

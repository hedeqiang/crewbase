import "../styles/30a-studio-ball.css";
import { useEffect, useRef, useState, type PointerEvent } from "react";
import { desktop } from "../api";
import { t } from "../i18n";
import { openDesk, useStore } from "../store";
import { dockAt, readDock, type Dock, type Point } from "../lib/studioBall";

const storageKey = "crewbase.studioBallPosition";

function read() {
  try { return readDock(localStorage.getItem(storageKey)); }
  catch { return readDock(null); }
}

export default function StudioBall() {
  const bridge = desktop();
  const native = bridge?.platform === "darwin" && bridge.setStudioBall && bridge.onStudioOpen;
  const [fallback, setFallback] = useState(false);
  // The native panel can be on a different display and stays available to
  // restore the workbench. Only the in-page button follows the current view.
  const inline = useStore(s => !s.palette && s.view !== "settings" &&
    s.view !== "newAgent" && !(s.view === "desk" && s.desk === "office"));
  useEffect(() => {
    if (!native || !bridge?.setStudioBall) return;
    const setVisible = bridge.setStudioBall;
    const motion = window.matchMedia("(prefers-reduced-motion: reduce)");
    const off = native(() => openDesk("office"));
    let active = true;
    const show = () => {
      void setVisible(true, motion.matches).catch(() => false).then(ok => {
        if (active) setFallback(!ok);
      });
    };
    const hide = () => { void setVisible(false, motion.matches).catch(() => {}); };
    show();
    motion.addEventListener("change", show);
    window.addEventListener("pagehide", hide);
    window.addEventListener("pageshow", show);
    return () => {
      active = false;
      off();
      motion.removeEventListener("change", show);
      window.removeEventListener("pagehide", hide);
      window.removeEventListener("pageshow", show);
      hide();
    };
  }, [native, bridge]);
  return inline && (!native || fallback) ? <WebBall /> : null;
}

type Drag = { id: number; start: Point; origin: Point; moved: boolean };

function WebBall() {
  const [dock, setDock] = useState(read);
  const frame = useRef<HTMLDivElement>(null);
  const ball = useRef<HTMLButtonElement>(null);
  const drag = useRef<Drag | null>(null);
  const suppress = useRef(false);

  useEffect(() => {
    const area = frame.current!;
    const viewport = window.visualViewport;
    const update = () => {
      if (!viewport) return;
      area.style.setProperty("--ball-top", viewport.offsetTop + "px");
      area.style.setProperty("--ball-height", viewport.height + "px");
    };
    viewport?.addEventListener("resize", update);
    viewport?.addEventListener("scroll", update);
    update();
    return () => {
      viewport?.removeEventListener("resize", update);
      viewport?.removeEventListener("scroll", update);
    };
  }, []);

  function remember(next: Dock) {
    setDock(next);
    try { localStorage.setItem(storageKey, JSON.stringify(next)); }
    catch { /* still movable in this tab */ }
  }
  function range() {
    return { x: frame.current!.clientWidth - ball.current!.offsetWidth, y: frame.current!.clientHeight - ball.current!.offsetHeight };
  }
  function start(e: PointerEvent<HTMLButtonElement>) {
    if (e.button !== 0 || !e.isPrimary || drag.current) return;
    const el = e.currentTarget;
    const r = el.getBoundingClientRect(), bounds = frame.current!.getBoundingClientRect();
    drag.current = { id: e.pointerId, start: { x: e.clientX, y: e.clientY }, origin: { x: r.x - bounds.x, y: r.y - bounds.y }, moved: false };
    suppress.current = false;
    el.setPointerCapture(e.pointerId);
  }
  function move(e: PointerEvent<HTMLButtonElement>) {
    const d = drag.current;
    if (!d && e.pointerType === "mouse") {
      const el = e.currentTarget, r = el.getBoundingClientRect();
      el.style.setProperty("--gaze-x", ((e.clientX - r.left) / r.width - .5) * 10 + "px");
      el.style.setProperty("--gaze-y", ((e.clientY - r.top) / r.height - .5) * 8 + "px");
      return;
    }
    if (d?.id !== e.pointerId) return;
    const dx = e.clientX - d.start.x, dy = e.clientY - d.start.y;
    if (!d.moved && Math.hypot(dx, dy) < 5) return;
    const el = e.currentTarget, max = range();
    suppress.current = d.moved = true;
    el.dataset.moving = "";
    el.style.left = Math.max(0, Math.min(max.x, d.origin.x + dx)) + "px";
    el.style.top = Math.max(0, Math.min(max.y, d.origin.y + dy)) + "px";
  }
  function release(e: PointerEvent<HTMLButtonElement>) {
    const d = drag.current;
    if (d?.id !== e.pointerId) return;
    drag.current = null;
    if (!d.moved) return;
    const el = e.currentTarget;
    if (e.type !== "pointercancel") remember(dockAt({ x: el.offsetLeft, y: el.offsetTop }, range(), dock));
    delete el.dataset.moving;
    el.style.removeProperty("left");
    el.style.removeProperty("top");
  }
  return (
    <div className="studio-orbit" ref={frame}>
      <button type="button" className="studio-ball" data-side={dock.side} ref={ball}
        aria-label={t("office.nav")} title={t("office.orbHint")}
        style={{ "--dock-y": dock.y } as React.CSSProperties}
        onPointerDown={start} onPointerMove={move} onPointerUp={release} onLostPointerCapture={release} onPointerCancel={release}
        onClick={e => { if (!suppress.current || !e.detail) openDesk("office"); }}
        onKeyDown={e => {
          if (e.ctrlKey || e.metaKey || e.altKey) return;
          const step = 24 / Math.max(1, range().y);
          if (e.key === "ArrowLeft" || e.key === "ArrowRight") remember({ ...dock, side: e.key === "ArrowLeft" ? "left" : "right" });
          else if (e.key === "ArrowUp" || e.key === "ArrowDown") remember({ ...dock, y: Math.max(0, Math.min(1, dock.y + (e.key === "ArrowUp" ? -step : step))) });
          else return;
          e.preventDefault();
          e.stopPropagation();
        }}>
        <span aria-hidden="true"><i /><i /></span>
      </button>
    </div>
  );
}

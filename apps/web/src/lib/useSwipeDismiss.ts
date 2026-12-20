import { useRef, type MouseEvent, type PointerEvent } from "react";
import { dismissDrag } from "./dismissDrag";
import { reducedMotion } from "./motion";

/** Drag a temporary overlay by its handle. Permanent columns and the
 * phone's full-page conversation list have no underlying view to reveal. */
export function useSwipeDismiss(direction: -1 | 1, dismiss: () => void) {
  const panel = useRef<HTMLElement>(null);
  const drag = useRef<{ id: number; move: ReturnType<typeof dismissDrag>; offset: number } | null>(null);
  const suppressClick = useRef(false);
  const settling = useRef<{ closing: boolean; interrupt: () => number } | null>(null);
  const takeOver = () => settling.current?.interrupt() ?? 0;
  const overlay = () => {
    const el = panel.current;
    return el && getComputedStyle(el).position === "absolute" && !el.matches(".listhome > .list") ? el : null;
  };
  const settle = (end: boolean, offset: number) => {
    const el = panel.current;
    if (!el || settling.current?.closing) return;
    if (settling.current) offset = takeOver();
    const clear = () => {
      settling.current = null;
      delete el.dataset.sliding;
      el.style.removeProperty("translate");
    };
    if (reducedMotion() || !overlay() || (!end && !offset)) {
      clear();
      if (end) dismiss();
      return;
    }
    el.dataset.sliding = "";
    const animation = el.animate(
      [{ translate: direction * offset + "px" }, { translate: end ? direction * 100 + "%" : "0px" }],
      { duration: end ? 165 : 210, easing: "cubic-bezier(.22,1,.36,1)" },
    );
    // Let a new drag pick up a springing panel exactly where it is.
    // Vertical scrolling and taps can leave the return animation running.
    settling.current = {
      closing: end,
      interrupt() {
        const position = Math.abs(parseFloat(getComputedStyle(el).translate)) || 0;
        animation.oncancel = animation.onfinish = null;
        animation.cancel();
        clear();
        return position;
      },
    };
    animation.oncancel = clear;
    animation.onfinish = () => {
      clear();
      if (end && el === overlay()) dismiss();
    };
  };
  const finish = (e: PointerEvent) => {
    const d = drag.current;
    if (!d || e.pointerId !== d.id || (e.type === "lostpointercapture" && e.target !== e.currentTarget)) return;
    drag.current = null;
    if (!suppressClick.current) return;
    const result = e.type === "pointerup" && d.move(e);
    settle(typeof result === "object" && result.dismiss && !!overlay(), d.offset);
  };
  return {
    panel,
    close: () => settle(true, 0),
    handle: {
      onPointerDown(e: PointerEvent) {
        if (!e.isPrimary || e.button !== 0 || settling.current?.closing) return;
        drag.current = null;
        suppressClick.current = false;
        if (!(e.target instanceof Element) || !e.currentTarget.contains(e.target) ||
            e.target.closest("input, textarea, select, a, [contenteditable], [draggable=true]")) return;
        const el = overlay();
        if (el) drag.current = { id: e.pointerId, move: dismissDrag(direction, el.clientWidth, e, takeOver), offset: 0 };
      },
      onPointerMove(e: PointerEvent) {
        const d = drag.current;
        const el = panel.current;
        if (!el || !d || e.pointerId !== d.id || e.buttons === 0) return;
        const step = d.move(e);
        if (step === "pending") return;
        if (step === "ignore") {
          suppressClick.current = true;
          drag.current = null;
          return;
        }
        if (!suppressClick.current) {
          suppressClick.current = true;
          e.currentTarget.setPointerCapture(d.id);
          el.dataset.sliding = "";
        }
        d.offset = step.offset;
        el.style.translate = direction * d.offset + "px";
      },
      onPointerUp: finish,
      onPointerCancel: finish,
      onLostPointerCapture: finish,
      onClickCapture(e: MouseEvent) {
        if (e.detail > 0 && (suppressClick.current || settling.current?.closing)) {
          e.preventDefault();
          e.stopPropagation();
        }
      },
    },
  };
}

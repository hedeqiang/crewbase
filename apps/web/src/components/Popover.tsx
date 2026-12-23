import { useEffect, useLayoutEffect, useRef, useState, type ReactNode } from "react";
import { createPortal } from "react-dom";
import { isComposing } from "../ime";
import { focusables, setMenuAnchor } from "./Dialog";

// with one of these inside, a popover is a small form, not a plain menu
const FIELD = "input:not([type=hidden]):not([type=checkbox]):not([type=radio]):not([type=button]):not([type=submit]):not([type=file]), textarea, select, [contenteditable]:not([contenteditable=false])";

interface Props {
  anchor: HTMLElement | null;
  /** Context menus open at the pointer but return keyboard focus to the row. */
  point?: { x: number; y: number };
  open: boolean;
  onClose: () => void;
  children: ReactNode;
  placement?: "top" | "bottom";
  align?: "start" | "end";
  className?: string;
  width?: number;
}

/** Anchored menu rendered in a portal; closes on outside click and Esc. */
export function Popover({ anchor, point, open, onClose, children, placement = "bottom", align = "start", className = "", width }: Props) {
  const ref = useRef<HTMLDivElement>(null);
  const [pos, setPos] = useState<{ left: number; top: number; maxH: number; up: boolean } | null>(null);

  useLayoutEffect(() => {
    if (!open || !anchor) return;
    const place = () => {
      const r = point ? new DOMRect(point.x, point.y, 0, 0) : anchor.getBoundingClientRect();
      const el = ref.current;
      const w = el?.offsetWidth ?? width ?? 260;
      const h = point && el ? el.scrollHeight + 2 : el?.offsetHeight ?? 200;
      const vw = window.innerWidth;
      const vh = window.innerHeight;
      let left = align === "end" ? r.right - w : r.left;
      left = Math.max(8, Math.min(left, vw - w - 8));
      let top: number;
      let maxH: number;
      const below = vh - r.bottom - 12;
      const above = r.top - 12;
      const up = point ? below < h && above > below : placement === "top" ? above > 160 || above > below : below < Math.min(h, 240) && above > below;
      if (up) {
        maxH = above;
        top = r.top - 6 - Math.min(h, maxH);
      } else {
        maxH = below;
        top = r.bottom + 6;
      }
      if (point && maxH < h) {
        maxH = vh - 16;
        top = Math.min(top, vh - Math.min(h, maxH) - 8);
      }
      setPos({ left, top: Math.max(8, top), maxH: Math.max(point ? 0 : 120, maxH), up });
    };
    place();
    const ro = new ResizeObserver(place);
    if (ref.current) ro.observe(ref.current);
    const onScroll = (e: Event) => {
      if (ref.current && e.target instanceof Node && ref.current.contains(e.target)) return;
      if (point) return onClose();
      const r = anchor.getBoundingClientRect();
      if (r.bottom < 0 || r.top > window.innerHeight || r.right < 0 || r.left > window.innerWidth) {
        onClose();
        return;
      }
      place();
    };
    window.addEventListener("resize", place);
    window.addEventListener("scroll", onScroll, true);
    return () => {
      ro.disconnect();
      window.removeEventListener("resize", place);
      window.removeEventListener("scroll", onScroll, true);
    };
  }, [open, anchor, point, placement, align, width, onClose]);

  // focus that was in the menu goes back to the button that opened it when
  // the menu closes (Esc, an item chosen), instead of falling to <body>
  const inside = useRef(false);
  const opener = useRef(anchor);
  opener.current = anchor;
  useLayoutEffect(() => {
    if (!open) return;
    // WebKit leaves focus where it was when a button is clicked: a field
    // behind the menu would go on taking the typing (and Enter would send it)
    const at = document.activeElement;
    if ((at instanceof HTMLInputElement || at instanceof HTMLTextAreaElement || (at instanceof HTMLElement && at.isContentEditable)) && !ref.current?.contains(at) && !opener.current?.contains(at)) opener.current?.focus({ preventScroll: true });
    inside.current = !!ref.current?.contains(document.activeElement);
    const el = ref.current;
    const track = (e: FocusEvent) => {
      inside.current = !!el && e.target instanceof Node && el.contains(e.target);
    };
    document.addEventListener("focusin", track);
    return () => {
      document.removeEventListener("focusin", track);
      // only when the menu took the focus with it: never from what the
      // person (or the item chosen) moved to meanwhile
      const now = document.activeElement;
      const to = opener.current;
      if (inside.current && to?.isConnected && (!now || now === document.body || el?.contains(now))) to.focus({ preventScroll: true });
    };
  }, [open]);

  // a dialog opened from one of the items returns focus to the button
  useLayoutEffect(() => {
    if (open && anchor && ref.current) setMenuAnchor(ref.current, anchor);
  }, [open, anchor]);

  // autoFocus runs while the menu is still hidden for measuring, and a
  // hidden field cannot take focus: [data-autofocus] gets it once placed
  const placed = pos !== null;
  useLayoutEffect(() => {
    if (open && placed) ref.current?.querySelector<HTMLElement>("[data-autofocus]")?.focus({ preventScroll: true });
  }, [open, placed]);

  useEffect(() => {
    if (!open) return;
    const down = (e: PointerEvent) => {
      const t = e.target as Node;
      if (ref.current?.contains(t) || (!point && anchor?.contains(t))) return;
      // a press elsewhere takes the focus where it lands
      inside.current = false;
      onClose();
    };
    const key = (e: KeyboardEvent) => {
      if (e.defaultPrevented || isComposing(e)) return;
      if (e.key === "Escape") {
        e.preventDefault();
        e.stopPropagation();
        onClose();
        return;
      }
      if (menuArrowKey(e, ref.current, anchor)) e.preventDefault();
    };
    // The menu is a portal at the end of the page, so Tab would walk out of
    // it into nothing while it stays open. A plain menu closes and Tab goes
    // on from its button; one with fields keeps Tab inside, and closes back
    // onto its button when Tab would leave. Heard while capturing, so a
    // dialog's own Tab handling sees focus already on the button.
    const tab = (e: KeyboardEvent) => {
      if (e.key !== "Tab" || e.defaultPrevented || e.metaKey || e.ctrlKey || e.altKey || isComposing(e)) return;
      const root = ref.current;
      if (!root) return;
      const at = document.activeElement instanceof HTMLElement ? document.activeElement : null;
      const within = !!at && root.contains(at);
      // focus starts on the button; it is on nothing when what had it went away (a submenu closed)
      const outside = !at || at === document.body || !!anchor?.contains(at);
      if (!within && !outside) return;
      const toAnchor = () => {
        if (!anchor?.contains(at)) anchor?.focus({ preventScroll: true });
      };
      if (!root.querySelector(FIELD)) {
        toAnchor();
        onClose();
        return;
      }
      const f = focusables(root);
      if (outside) {
        // forward from the button: into the fields; backward: away
        if (e.shiftKey || f.length === 0) {
          toAnchor();
          onClose();
        } else {
          e.preventDefault();
          f[0].focus();
        }
        return;
      }
      const i = at ? f.indexOf(at) : -1;
      if (i === -1 || (e.shiftKey ? i === 0 : i === f.length - 1)) {
        e.preventDefault();
        toAnchor();
        onClose();
      }
    };
    document.addEventListener("pointerdown", down, true);
    document.addEventListener("keydown", tab, true);
    document.addEventListener("keydown", key, false);
    return () => {
      document.removeEventListener("pointerdown", down, true);
      document.removeEventListener("keydown", tab, true);
      document.removeEventListener("keydown", key, false);
    };
  }, [open, anchor, point, onClose]);

  if (!open) return null;
  return createPortal(
    <div
      ref={ref}
      className={"menu " + className}
      role="menu"
      data-side={pos?.up ? "top" : "bottom"}
      data-align={align}
      style={{
        left: pos?.left ?? -9999,
        top: pos?.top ?? -9999,
        maxHeight: pos?.maxH,
        width,
        visibility: pos ? "visible" : "hidden",
      }}
    >
      {children}
    </div>,
    document.body,
  );
}

/**
 * Arrow keys, Home and End walk the items of an open menu. Focus starts on
 * the button that opened it, so the first ArrowDown enters the list. A
 * submenu (a .menu inside the menu) is walked on its own, and a search
 * field in it hands ArrowDown / ArrowUp to the list while keeping Home / End.
 * Menus that handle these keys themselves call preventDefault first.
 */
export function menuArrowKey(e: KeyboardEvent, root: HTMLElement | null, anchor: HTMLElement | null): boolean {
  if (!root || !["ArrowDown", "ArrowUp", "Home", "End"].includes(e.key) || e.metaKey || e.ctrlKey || e.altKey) return false;
  const active = document.activeElement instanceof HTMLElement ? document.activeElement : null;
  const inside = !!active && root.contains(active);
  const typing = !!active && (active instanceof HTMLInputElement || active instanceof HTMLTextAreaElement || active instanceof HTMLSelectElement || active.isContentEditable);
  // only a one-line text field gives its arrows away: they step a number, move a slider or change a select
  const oneLine = active instanceof HTMLInputElement && ["text", "search"].includes(active.type);
  if (typing && (!inside || !oneLine || e.key === "Home" || e.key === "End")) return false;
  if (!inside && active && active !== document.body && !anchor?.contains(active)) return false;
  const subs = root.querySelectorAll<HTMLElement>(".menu");
  const scope = (inside && active.closest<HTMLElement>(".menu")) || subs[subs.length - 1] || root;
  const items = Array.from(scope.querySelectorAll<HTMLElement>("button:not(:disabled), a[href], [role='menuitem']")).filter((el) => el.closest(".menu") === scope && el.getClientRects().length > 0);
  if (items.length === 0) return false;
  const i = active ? items.indexOf(active) : -1;
  const n = items.length;
  const next = e.key === "Home" ? 0 : e.key === "End" ? n - 1 : e.key === "ArrowDown" ? (i + 1) % n : i < 0 ? n - 1 : (i + n - 1) % n;
  items[next].focus();
  items[next].scrollIntoView({ block: "nearest" });
  return true;
}

/** useState + ref helper for anchored menus. */
export function useMenu() {
  const [el, setEl] = useState<HTMLElement | null>(null);
  const [open, setOpen] = useState(false);
  return {
    ref: setEl,
    anchor: el,
    open,
    toggle: () => setOpen((o) => !o),
    close: () => setOpen(false),
    setOpen,
  };
}

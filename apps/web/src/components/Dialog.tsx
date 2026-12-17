// The shared modal dialog: a scrim and a .modal box, with what every dialog
// needs done once —
//  - the backdrop closes it only when the press both started and ended on
//    the scrim (selecting text in a field and letting go outside does not);
//  - Esc closes it (unless something inside handled Esc first);
//  - canClose can hold Esc / the backdrop back (e.g. "discard changes?");
//  - focus moves in when it opens, stays inside while Tab cycles, and goes
//    back to what had it (the button that opened it) when it closes;
//  - role=dialog, aria-modal and aria-labelledby wired to its <DialogTitle>.
// The global key handler in App.tsx leaves Tab to dialogs marked
// data-focus-trap (this one), and its Esc / back-button handling clicks the
// topmost .scrim, which this dialog accepts as a close.
import { createContext, useContext, useId, useLayoutEffect, useMemo, useRef, useState, type CSSProperties, type KeyboardEvent as ReactKeyboardEvent, type MouseEvent as ReactMouseEvent, type ReactNode, type RefObject } from "react";
import { createPortal } from "react-dom";
import { isComposing } from "../ime";

const TitleCtx = createContext<{ id: string; mounted: (on: boolean) => void } | null>(null);

const FOCUSABLE = 'button:not([disabled]), [href], input:not([disabled]):not([type=hidden]), select:not([disabled]), textarea:not([disabled]), [tabindex]:not([tabindex="-1"])';

/** The focusable elements inside el that are shown, in tab order. */
export function focusables(el: HTMLElement): HTMLElement[] {
  return Array.from(el.querySelectorAll<HTMLElement>(FOCUSABLE)).filter((x) => (x.tabIndex >= 0 && x.offsetParent !== null) || x === document.activeElement);
}

// A menu's box → the button that opened it. What had focus inside a menu
// (the item that was chosen) is gone once the menu closes, so whoever wants
// to give focus back to it later (a dialog that item opened) asks here for
// the button instead. Lives here so Popover imports Dialog, not both ways.
const menuAnchors = new WeakMap<Element, HTMLElement>();

/** Records the button a menu was opened from (Popover, while it is open). */
export function setMenuAnchor(menu: Element, anchor: HTMLElement) {
  menuAnchors.set(menu, anchor);
}

/** The button that opened the menu el sits in, if it sits in one. */
export function menuAnchorOf(el: Element | null): HTMLElement | null {
  for (let n = el; n; n = n.parentElement) {
    const a = menuAnchors.get(n);
    if (a) return a;
  }
  return null;
}

export type DialogProps = {
  onClose: () => void;
  children: ReactNode;
  /** classes added to .modal (its width / look: "wide", "sm", "imdlg", …) */
  className?: string;
  /** classes added to the scrim ("cfmscrim", …) */
  scrimClassName?: string;
  /** "overlay": the darker settings-overlay scrim (.ovscrim.show) */
  scrim?: "scrim" | "overlay";
  /** the accessible name when there is no <DialogTitle> */
  label?: string;
  /** the id of the element that names it (default: its <DialogTitle>) */
  labelledBy?: string;
  role?: "dialog" | "alertdialog";
  /** rendered into document.body (when an ancestor would clip or contain the fixed box) */
  portal?: boolean;
  /** what gets focus first (default: [autofocus] / [data-autofocus], else the first field, else the dialog) */
  initialFocus?: RefObject<HTMLElement | null>;
  /** false: the backdrop does not close it (Esc and the close button still do) */
  dismissable?: boolean;
  style?: CSSProperties;
  onKeyDown?: (e: ReactKeyboardEvent<HTMLDivElement>) => void;
  /** asked before Esc or the backdrop closes it (not before onClose called
   *  directly, e.g. by a Cancel button): false (or a promise of false) keeps
   *  it open. While a promise is pending, further requests are ignored. */
  canClose?: () => boolean | Promise<boolean>;
};

export function Dialog({ onClose, children, className, scrimClassName, scrim = "scrim", label, labelledBy, role = "dialog", portal = false, initialFocus, dismissable = true, style, onKeyDown, canClose }: DialogProps) {
  const titleId = useId();
  const box = useRef<HTMLDivElement>(null);
  const downOnScrim = useRef(false);
  const close = useRef(onClose);
  close.current = onClose;
  const guard = useRef(canClose);
  guard.current = canClose;
  const asking = useRef(false);
  // Esc / the backdrop: through canClose, when there is one
  const requestClose = () => {
    const g = guard.current;
    if (!g) return close.current();
    if (asking.current) return;
    const ok = g();
    if (typeof ok === "boolean") {
      if (ok) close.current();
      return;
    }
    asking.current = true;
    ok.then(
      (yes) => {
        asking.current = false;
        if (yes) close.current();
      },
      () => {
        asking.current = false;
      },
    );
  };
  // read once: what gets focus first is decided when it opens
  const firstFocus = useRef(initialFocus);

  // what had focus before it opened (read while rendering, before a field
  // inside takes focus with autoFocus)
  const [opener] = useState(() => (typeof document !== "undefined" && document.activeElement instanceof HTMLElement ? document.activeElement : null));
  // opened from a menu item: the item goes away with its menu, so the
  // button that opened the menu stands in for it (looked up now, while the
  // item is still in its menu)
  const [behind] = useState(() => menuAnchorOf(opener));
  // focus in on open, back to the opener on close
  useLayoutEffect(() => {
    const el = box.current;
    if (!el) return;
    if (!el.contains(document.activeElement)) {
      const first =
        firstFocus.current?.current ??
        el.querySelector<HTMLElement>("[autofocus], [data-autofocus]") ??
        focusables(el).find((x) => x.matches("input:not([type=checkbox]):not([type=radio]), textarea, select")) ??
        el;
      first.focus({ preventScroll: true });
    }
    return () => {
      // only when focus was inside (or lost with it): never steal it from
      // what the person moved to meanwhile
      const now = document.activeElement;
      const to = opener?.isConnected ? opener : behind?.isConnected ? behind : null;
      if (to && (!now || now === document.body || el.contains(now))) to.focus({ preventScroll: true });
    };
  }, [opener, behind]);

  // a title rendered later (after loading) still names the dialog
  const [named, setNamed] = useState(false);
  const title = useMemo(() => ({ id: titleId, mounted: setNamed }), [titleId]);

  const keyDown = (e: ReactKeyboardEvent<HTMLDivElement>) => {
    onKeyDown?.(e);
    if (e.defaultPrevented || isComposing(e)) return;
    // a menu opened from the dialog (after it in the document) closes
    // first: its own listener (Popover, on document) runs after this one
    // and would never hear a stopped Esc
    const menus = document.querySelectorAll(".menu[role=menu]");
    const menu = menus[menus.length - 1];
    if (e.key === "Escape" && menu && box.current && box.current.compareDocumentPosition(menu) & Node.DOCUMENT_POSITION_FOLLOWING) return;
    if (e.key === "Escape") {
      e.preventDefault();
      e.stopPropagation();
      requestClose();
      return;
    }
    if (e.key !== "Tab") return;
    const el = box.current;
    if (!el) return;
    // Tab pressed in a menu opened from the dialog (a portal: the event
    // still bubbles here) is the menu's: focus must not be pulled back in
    const at = document.activeElement;
    if (at && !el.contains(at) && at.closest(".menu[role=menu]")) return;
    const f = focusables(el);
    if (f.length === 0) {
      e.preventDefault();
      el.focus();
      return;
    }
    const i = f.indexOf(document.activeElement as HTMLElement);
    if (i === -1 || (e.shiftKey && i === 0) || (!e.shiftKey && i === f.length - 1)) {
      e.preventDefault();
      (e.shiftKey ? f[f.length - 1] : f[0]).focus();
    }
  };

  const scrimDown = (e: ReactMouseEvent) => {
    downOnScrim.current = e.target === e.currentTarget;
    // Esc / back from App.tsx presses an .ovscrim (a synthetic mousedown)
    if (downOnScrim.current && !e.nativeEvent.isTrusted && dismissable) requestClose();
  };
  const scrimClick = (e: ReactMouseEvent) => {
    const started = downOnScrim.current;
    downOnScrim.current = false;
    if (e.target !== e.currentTarget || !dismissable) return;
    // a real click must have started on the scrim (not a drag out of the
    // dialog); a synthetic one is Esc / back from App.tsx
    if (e.nativeEvent.isTrusted && !started) return;
    requestClose();
  };

  const out = (
    <>
      <div className={(scrim === "overlay" ? "ovscrim show" : "scrim") + (scrimClassName ? " " + scrimClassName : "")} onMouseDown={scrimDown} onClick={scrimClick} />
      <div
        ref={box}
        className={"modal" + (className ? " " + className : "")}
        role={role}
        aria-modal="true"
        aria-label={label}
        aria-labelledby={labelledBy ?? (named && !label ? titleId : undefined)}
        tabIndex={-1}
        data-focus-trap=""
        style={style}
        onKeyDown={keyDown}
      >
        <TitleCtx.Provider value={title}>{children}</TitleCtx.Provider>
      </div>
    </>
  );
  return portal ? createPortal(out, document.body) : out;
}

/** The dialog's title: names it for screen readers (aria-labelledby). */
export function DialogTitle({ as: Tag = "h3", className, children, style }: { as?: "h2" | "h3" | "b" | "span" | "div"; className?: string; children: ReactNode; style?: CSSProperties }) {
  const ctx = useContext(TitleCtx);
  const id = ctx?.id;
  useLayoutEffect(() => {
    if (!ctx) return;
    ctx.mounted(true);
    return () => ctx.mounted(false);
  }, [ctx]);
  return (
    <Tag id={id} className={className} style={style}>
      {children}
    </Tag>
  );
}

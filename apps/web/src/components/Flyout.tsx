import { useEffect, useLayoutEffect, useRef, useState, type ReactNode } from "react";
import { ChevronLeft } from "lucide-react";
import { t } from "../i18n";

/** A submenu placed beside its row: to the right when it fits, else left. */
export function Flyout({ anchor, width, onBack, children }: { anchor: HTMLElement | null; width: number; onBack: () => void; children: ReactNode }) {
  const ref = useRef<HTMLDivElement>(null);
  const [pos, setPos] = useState<{ left: number; top: number; maxH: number; w: number } | null>(null);
  const [narrow, setNarrow] = useState(false);
  useLayoutEffect(() => {
    const el = ref.current;
    const menu = anchor?.closest(".menu") as HTMLElement | null;
    if (!el || !anchor || !menu) return;
    const place = () => {
      const r = anchor.getBoundingClientRect();
      const m = menu.getBoundingClientRect();
      const vw = window.innerWidth;
      const vh = window.innerHeight;
      const maxH = Math.min(vh - 32, 520);
      const h = Math.min(el.scrollHeight, maxH);
      // beside the menu when the planned width fits on either side, else
      // (phones) over it, as wide as it, with a back row
      const over = m.right + 4 + width > vw - 8 && m.left - width - 4 < 8;
      setNarrow(over);
      const left = over ? m.left : m.right + 4 + width > vw - 8 ? m.left - width - 4 : m.right + 4;
      // line the flyout's first item up with the row, but keep it on screen
      let top = over ? m.bottom - h : r.top - 6;
      if (top + h > vh - 8) top = vh - 8 - h;
      setPos({ left, top: Math.max(8, top), maxH, w: over ? m.width : width });
    };
    place();
    const ro = new ResizeObserver(place);
    ro.observe(el);
    window.addEventListener("resize", place);
    return () => {
      ro.disconnect();
      window.removeEventListener("resize", place);
    };
  }, [anchor, width]);
  // autoFocus runs while the flyout is still hidden for measuring, and a
  // hidden field cannot take focus: focus the search once it is placed
  const placed = pos !== null;
  useEffect(() => {
    if (placed) ref.current?.querySelector<HTMLElement>("[data-autofocus]")?.focus({ preventScroll: true });
  }, [placed]);
  return (
    <div
      ref={ref}
      className="menu flyout"
      role="menu"
      style={{ width: pos?.w ?? width, left: pos?.left ?? -9999, top: pos?.top ?? -9999, maxHeight: pos?.maxH, visibility: pos ? "visible" : "hidden" }}
      onKeyDown={(e) => {
        if (e.key === "ArrowLeft") {
          if (e.target instanceof HTMLInputElement || e.target instanceof HTMLTextAreaElement) return;
          e.preventDefault();
          onBack();
          // back on the row it came from, not lost with the flyout
          anchor?.focus();
        }
      }}
    >
      {narrow && (
        <button className="mi flback" type="button" onClick={onBack}>
          <ChevronLeft size={14} />
          <span className="g">{t("common.back")}</span>
        </button>
      )}
      {children}
    </div>
  );
}

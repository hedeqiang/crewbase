import { useLayoutEffect, useRef, type ComponentPropsWithoutRef } from "react";
import "../styles/segments.css";

/** Move one surface under the active option. The labels and hit areas
 * stay put. Re-measure when an icon, font or count changes a tab's width. */
export function Segments({ className = "", children, ...props }: ComponentPropsWithoutRef<"span">) {
  const group = useRef<HTMLSpanElement>(null);
  useLayoutEffect(() => {
    const el = group.current;
    if (!el) return;
    const active = el.querySelector<HTMLElement>(':scope > button:is([aria-pressed=true],[aria-checked=true],[aria-selected=true])');
    const place = () => {
      if (!active || !active.offsetWidth) {
        delete el.dataset.marked;
        return;
      }
      el.style.setProperty("--marker-x", active.offsetLeft + "px");
      el.style.setProperty("--marker-width", active.offsetWidth + "px");
      el.dataset.marked = "";
    };
    place();
    if (typeof ResizeObserver === "undefined") return;
    const observer = new ResizeObserver(place);
    for (const button of el.children) observer.observe(button);
    observer.observe(el);
    return () => observer.disconnect();
  }, [children]);

  return <span {...props} ref={group} className={("seg segments " + className).trim()}>{children}</span>;
}

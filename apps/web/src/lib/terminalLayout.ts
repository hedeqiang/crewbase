import type { TerminalBox, TerminalCommand } from "../api/types";

type Rect = Pick<DOMRect, "left" | "top" | "width" | "height">;

// The web viewport can be a fraction of the native window (split browser)
// and CSS pixels can differ from desktop points when zoomed.
export function terminalBox(rect: Rect, width: number, height: number, dark: boolean, hidden: boolean): TerminalBox {
  const empty = { x: 0, y: 0, w: 0, h: 0, dark };
  if (hidden || width <= 0 || height <= 0 || rect.width < 30 || rect.height < 24) return empty;
  const left = Math.max(0, rect.left);
  const top = Math.max(0, rect.top);
  const w = Math.min(width, rect.left + rect.width) - left;
  const h = Math.min(height, rect.top + rect.height) - top;
  if (w < 30 || h < 24) return empty;
  return { x: left * 100 / width, y: top * 100 / height, w: w * 100 / width, h: h * 100 / height, dark };
}

const overlays = '[aria-modal="true"], [role="menu"], [role="listbox"], .scrim, .ovscrim.show, .toast';

export function watchTerminalLayout(el: HTMLElement, send: (cmd: TerminalCommand) => void, focus: boolean) {
  const media = window.matchMedia("(prefers-color-scheme: dark)");
  let frame = 0;
  let timer = 0;
  let last = "";
  const measure = () => {
    frame = timer = 0;
    const rect = el.getBoundingClientRect();
    const theme = document.documentElement.dataset.theme;
    const dark = theme === "dark" || (theme !== "light" && media.matches);
    // Web menus and dialogs cannot paint above a native view. Give them
    // the whole input region while they overlap the terminal.
    const covered = !rect.width || Array.from(document.querySelectorAll(overlays)).some((overlay) => {
      const r = overlay.getBoundingClientRect();
      return r.width && r.height && r.left < rect.right && r.right > rect.left && r.top < rect.bottom && r.bottom > rect.top;
    });
    const box = terminalBox(rect, window.innerWidth, window.innerHeight, dark, covered);
    const key = JSON.stringify(box);
    if (last === key) return;
    last = key;
    send({ op: "layout", box, focus: focus && box.w > 0 });
    if (box.w > 0) focus = false;
  };
  // A background WebView may have a valid box but suspended animation
  // frames. The window itself controls whether its native views are shown.
  const schedule = () => {
    if (frame || timer) return;
    if (document.hidden) timer = window.setTimeout(measure, 50);
    else frame = requestAnimationFrame(measure);
  };
  const refresh = () => {
    cancelAnimationFrame(frame);
    clearTimeout(timer);
    measure();
  };
  const resize = new ResizeObserver(schedule);
  resize.observe(el);
  const visibility = new MutationObserver(schedule);
  visibility.observe(document.documentElement, { attributes: true, attributeFilter: ["data-theme"] });
  // Avoid forcing layout for every streaming chat token.
  const portals = new MutationObserver((entries) => {
    for (const entry of entries) {
      for (const n of [...entry.addedNodes, ...entry.removedNodes]) {
        if (n instanceof Element && (n.matches(overlays) || (n.childElementCount && n.querySelector(overlays)))) { schedule(); return; }
      }
    }
  });
  portals.observe(document.body, { childList: true, subtree: true });
  const onScroll = (event: Event) => {
    if (event.target instanceof Node && event.target.contains(el)) schedule();
  };
  window.addEventListener("resize", schedule);
  window.addEventListener("scroll", onScroll, true);
  document.addEventListener("visibilitychange", refresh);
  document.addEventListener("transitionend", schedule);
  media.addEventListener("change", schedule);
  measure();
  return () => {
    cancelAnimationFrame(frame);
    clearTimeout(timer);
    resize.disconnect();
    visibility.disconnect();
    portals.disconnect();
    window.removeEventListener("resize", schedule);
    window.removeEventListener("scroll", onScroll, true);
    document.removeEventListener("visibilitychange", refresh);
    document.removeEventListener("transitionend", schedule);
    media.removeEventListener("change", schedule);
  };
}

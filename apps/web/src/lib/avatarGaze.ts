import { reducedMotion, subscribeMotionChange } from "./motion.ts";

// One observer and one pointer handler, regardless of the length of the list.
const mounted = new Set<SVGSVGElement>();
const visible = new Set<SVGSVGElement>();
let observer: IntersectionObserver | undefined;
let unsubscribe: (() => void) | undefined;
let frame = 0;
let x = 0;
let y = 0;

function center(svg: SVGSVGElement) {
  svg.style.removeProperty("--px");
  svg.style.removeProperty("--py");
}

function reset() {
  if (frame) cancelAnimationFrame(frame);
  frame = 0;
  visible.forEach(center);
}

function draw() {
  frame = 0;
  // Read every rect before writing any CSS, avoiding a layout per avatar.
  const positions = [];
  for (const svg of visible) {
    const r = svg.getBoundingClientRect();
    if (r.width < 24 || r.bottom < 0 || r.top > innerHeight) continue;
    const dx = x - r.left - r.width / 2;
    const dy = y - r.top - r.height / 2;
    const scale = 1.5 / Math.max(260, Math.hypot(dx, dy));
    positions.push({ svg, dx: dx * scale, dy: dy * scale });
  }
  for (const p of positions) {
    p.svg.style.setProperty("--px", p.dx.toFixed(2) + "px");
    p.svg.style.setProperty("--py", p.dy.toFixed(2) + "px");
  }
}

function move(e: PointerEvent) {
  if (e.pointerType === "touch" || !visible.size) return;
  x = e.clientX;
  y = e.clientY;
  if (!frame) frame = requestAnimationFrame(draw);
}

function leave(e: PointerEvent) {
  if (!e.relatedTarget) reset();
}

function syncMotion() {
  if (!mounted.size || reducedMotion()) {
    window.removeEventListener("pointermove", move);
    window.removeEventListener("pointerout", leave);
    window.removeEventListener("blur", reset);
    reset();
  } else {
    window.addEventListener("pointermove", move, { passive: true });
    window.addEventListener("pointerout", leave);
    window.addEventListener("blur", reset);
  }
}

/** React callback ref. Small and historical avatars never register. */
export function watchEyes(svg: SVGSVGElement | null) {
  if (!svg) return;
  mounted.add(svg);
  if (mounted.size === 1) {
    unsubscribe = subscribeMotionChange(syncMotion);
    syncMotion();
    if (typeof IntersectionObserver !== "undefined") {
      observer = new IntersectionObserver((entries) => {
        for (const entry of entries) {
          const node = entry.target as SVGSVGElement;
          if (!mounted.has(node)) continue;
          if (entry.isIntersecting) visible.add(node);
          else if (visible.delete(node)) center(node);
        }
      });
    }
  }
  if (observer) observer.observe(svg);
  else visible.add(svg);
  return () => {
    observer?.unobserve(svg);
    mounted.delete(svg);
    visible.delete(svg);
    center(svg);
    if (mounted.size) return;
    observer?.disconnect();
    observer = undefined;
    unsubscribe?.();
    unsubscribe = undefined;
    syncMotion();
  };
}

import { useEffect, useState, type RefObject } from "react";

/** Measure both sides of a scrollport when it or its content resizes.
 * Includes fonts finishing loading and rows arriving during a stream. */
export function useScrollEdges(viewport: RefObject<HTMLDivElement | null>) {
  const [edges, setEdges] = useState(0);
  useEffect(() => {
    const box = viewport.current;
    if (!box) return;
    const measure = () => {
      const left = box.scrollLeft > 1;
      const right = box.scrollWidth - box.clientWidth - box.scrollLeft > 1;
      setEdges((left ? 1 : 0) | (right ? 2 : 0));
    };
    const observer = new ResizeObserver(measure);
    observer.observe(box);
    if (box.firstElementChild) observer.observe(box.firstElementChild);
    box.addEventListener("scroll", measure, { passive: true });
    measure();
    return () => {
      observer.disconnect();
      box.removeEventListener("scroll", measure);
    };
  }, [viewport]);
  return edges;
}

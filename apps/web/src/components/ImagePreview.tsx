import { useLayoutEffect, useRef, useState } from "react";
import { Maximize2, Minus, Plus } from "lucide-react";
import { t } from "../i18n";
import "../styles/attachment-preview.css";

export function ImagePreview({ src, name, onError }: { src: string; name: string; onError: () => void }) {
  const [zoom, setZoom] = useState(0);
  const [size, setSize] = useState({ w: 0, h: 0 });
  const [fit, setFit] = useState(1);
  const box = useRef<HTMLDivElement>(null);
  const center = useRef({ x: 0.5, y: 0.5 });
  const scale = zoom || fit;
  useLayoutEffect(() => {
    const el = box.current!;
    // Keep shortcuts active after the dialog switches files or retries.
    const dialog = el.closest<HTMLElement>('[role="dialog"]');
    if (dialog === document.activeElement) el.focus({ preventScroll: true });
    return () => {
      if (el === document.activeElement) dialog?.focus({ preventScroll: true });
    };
  }, []);
  useLayoutEffect(() => {
    const el = box.current!;
    const ro = new ResizeObserver(([entry]) => {
      const { width, height } = entry.contentRect;
      if (size.w && width && height) setFit(Math.min(1, width / size.w, height / size.h));
    });
    ro.observe(el);
    return () => ro.disconnect();
  }, [size]);
  function resize(next: number, point?: { x: number; y: number }) {
    const el = box.current!;
    center.current = point ?? {
      x: (el.scrollLeft + el.clientWidth / 2) / el.scrollWidth,
      y: (el.scrollTop + el.clientHeight / 2) / el.scrollHeight,
    };
    setZoom(next);
  }
  useLayoutEffect(() => {
    const el = box.current!;
    el.scrollLeft = el.scrollWidth * center.current.x - el.clientWidth / 2;
    el.scrollTop = el.scrollHeight * center.current.y - el.clientHeight / 2;
  }, [zoom]);
  const decrease = () => resize(Math.max(fit / 2, scale / 1.5));
  const increase = () => resize(Math.min(4, scale * 1.5));
  const toggle = () => resize(zoom ? 0 : 1);
  return (
    <div className="att-picture" onKeyDown={(e) => {
      if (!size.w || e.altKey || e.ctrlKey || e.metaKey || e.nativeEvent.isComposing) return;
      if (e.key === "+" || e.key === "=") increase();
      else if (e.key === "-") decrease();
      else if (e.key === "0") resize(0);
      else if (e.target === box.current && e.key === "Enter") toggle();
      else return;
      e.preventDefault();
    }}>
      <div ref={box} data-autofocus className={zoom ? "att-zoomed" : "att-fit"} tabIndex={0}>
        {!size.w && <span className="spin" role="status" aria-label={t("common.loading")} />}
        <img src={src} alt={name} draggable={false} referrerPolicy="no-referrer"
          style={{ width: size.w ? size.w * scale : undefined }}
          onLoad={(e) => setSize({ w: e.currentTarget.naturalWidth, h: e.currentTarget.naturalHeight })}
          onClick={(e) => {
            const rect = e.currentTarget.getBoundingClientRect();
            resize(zoom ? 0 : fit < 1 ? 1 : 2, { x: (e.clientX - rect.left) / rect.width, y: (e.clientY - rect.top) / rect.height });
          }} onError={onError} />
      </div>
      {size.w > 0 && (
        <div className="att-scale">
          <span>{size.w} × {size.h}</span>
          <button type="button" className="ix" title={t("pdf.zoomOut")} aria-label={t("pdf.zoomOut")} disabled={scale <= fit / 2} onClick={decrease}><Minus size={15} /></button>
          <button type="button" className="att-ratio" onClick={toggle} title={t(zoom ? "att.fit" : "msg.imageOriginal")} aria-live="polite">{Math.round(scale * 100)}%</button>
          <button type="button" className="ix" title={t("pdf.zoomIn")} aria-label={t("pdf.zoomIn")} disabled={scale >= 4} onClick={increase}><Plus size={15} /></button>
          <button type="button" className="ix" title={t("att.fit")} aria-label={t("att.fit")} onClick={() => resize(0)}><Maximize2 size={14} /></button>
        </div>
      )}
    </div>
  );
}

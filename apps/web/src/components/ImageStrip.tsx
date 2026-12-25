import { useEffect, useRef, useState, type ReactNode } from "react";
import { ChevronRight, ImageOff, Images } from "lucide-react";
import { useRawFile } from "../api";
import { t } from "../i18n";
import type { PDFDocumentProxy, PDFPageProxy } from "../lib/pdf";
import { usePdfDocument } from "../lib/usePdfDocument";
import { Lightbox, Viewer } from "./Media";
import "../styles/image-strip.css";

type Props = {
  agent: string;
  images?: { path: string }[];
  pdf?: string;
  viewed?: boolean;
  collapsed?: boolean;
  onOpen?: (i: number, doc?: PDFDocumentProxy) => void;
};

export default function ImageStrip({ agent, images = [], pdf, viewed, collapsed, onOpen }: Props) {
  const [open, setOpen] = useState(!collapsed);
  const [at, setAt] = useState<number | null>(null);
  const box = useRef<HTMLDivElement>(null);
  const [near, setNear] = useState(false);
  // Don't fetch media from old messages until they approach the viewport.
  useEffect(() => {
    const io = new IntersectionObserver(([entry]) => {
      if (entry.isIntersecting) {
        setNear(true);
        io.disconnect();
      }
    }, { rootMargin: "300px" });
    io.observe(box.current!);
    return () => io.disconnect();
  }, []);

  const [loadPdf, setLoadPdf] = useState(!collapsed);
  const { url: src, failed: unavailable } = useRawFile(near && loadPdf && pdf ? agent : undefined, pdf ?? "");
  const { doc, err } = usePdfDocument(src);
  const pages = doc?.numPages ?? 0;
  const total = images.length + pages;
  const labels = [];
  if (images.length) {
    const n = images.length;
    labels.push(viewed ? n === 1 ? t("media.viewedOne") : t("media.viewed", { n }) : t("media.attached", { n }));
  }
  if (pdf) {
    if (!viewed) labels.push(!doc ? t("pdf.preview") : pages === 1 ? t("pdf.single") : t("pdf.pages", { n: pages }));
    else {
      labels.push(images.length ? "PDF" : t("pdf.viewed"));
      if (pages) labels.push(pages === 1 ? t("pdf.onePage") : t("pdf.pageCount", { n: pages }));
    }
  }

  function thumbnail(i: number) {
    if (!near) return null;
    if (i < images.length) return <Photo key={images[i].path} agent={agent} path={images[i].path} />;
    return doc && <PageImage doc={doc} page={i - images.length + 1} />;
  }

  return (
    <div className="image-strip" data-viewed={viewed || undefined} ref={box}>
      <button type="button" className="strip-heading" aria-expanded={open} onClick={() => { setOpen(!open); setLoadPdf(true); }} title={pdf}>
        <Images size={15} />
        {labels.join(" · ")}
        <ChevronRight size={14} />
      </button>
      {open && (
        <div className="strip-body">
          {total > 0 && (
            <Rail count={total} photos={images.length} onOpen={(i) => onOpen ? onOpen(i, doc ?? undefined) : setAt(i)} render={thumbnail} />
          )}
          {(err || unavailable) && <span className="muted small" title={err}>{err === t("pdf.locked") ? err : t("pdf.failed")}</span>}
          {!total && !err && !unavailable && <span className="spin sm" />}
        </div>
      )}
      {at !== null && at < images.length && <Viewer agent={agent} files={images} at={at} setAt={setAt} />}
      {at !== null && at >= images.length && doc && pdf && (
        <Lightbox pdf agent={agent} path={pdf} src={src} n={pages} at={at - images.length} setAt={(i) => setAt(i === null ? null : images.length + i)}>
          <PageImage key={at} doc={doc} page={at - images.length + 1} full />
        </Lightbox>
      )}
    </div>
  );
}

/** Keep only visible pages and one neighbour on either side decoded. */
function Rail({ count, onOpen, photos, render }: { count: number; onOpen: (i: number) => void; photos: number; render: (i: number) => ReactNode }) {
  const rail = useRef<HTMLDivElement>(null);
  const [range, setRange] = useState([0, 0]);
  useEffect(() => {
    const el = rail.current!;
    // Portrait screenshots and landscape images share a height, not a width.
    function indexAt(x: number) {
      let lo = 0, hi = count - 1;
      while (lo < hi) {
        const mid = Math.ceil((lo + hi) / 2);
        if ((el.children[mid] as HTMLElement).offsetLeft <= x) lo = mid;
        else hi = mid - 1;
      }
      return lo;
    }
    function measure() {
      const start = Math.max(0, indexAt(el.scrollLeft) - 1);
      const end = indexAt(el.scrollLeft + el.clientWidth) + 2;
      setRange(([a, b]) => a === start && b === end ? [a, b] : [start, end]);
      el.toggleAttribute("data-left", el.scrollLeft > 1);
      el.toggleAttribute("data-right", el.scrollWidth - el.scrollLeft > el.clientWidth + 1);
    }
    const ro = new ResizeObserver(measure);
    ro.observe(el);
    for (const child of el.children) ro.observe(child);
    el.addEventListener("scroll", measure);
    measure();
    return () => {
      ro.disconnect();
      el.removeEventListener("scroll", measure);
    };
  }, [count]);
  return (
    <div className="strip-rail" ref={rail} onKeyDown={(e) => {
      if (e.key !== "ArrowRight" && e.key !== "ArrowLeft") return;
      e.preventDefault();
      const button = e.target as HTMLElement;
      const next = e.key === "ArrowRight" ? button.nextElementSibling : button.previousElementSibling;
      if (next instanceof HTMLButtonElement) next.focus();
    }}>
      {Array.from({ length: count }, (_, i) => (
        <button type="button" key={i} aria-label={i < photos ? t("media.imageN", { i: i + 1, n: photos }) : t("pdf.page", { i: i - photos + 1, n: count - photos })} onClick={() => onOpen(i)}>
          {i >= range[0] && i < range[1] && render(i)}
          {i >= photos && <span>{i - photos + 1}</span>}
        </button>
      ))}
    </div>
  );
}

// Keep the measured aspect ratio on the button even while its offscreen
// image or PDF canvas is unmounted, so scrolling back doesn't move the rail.
function rememberAspect(node: HTMLElement, w: number, h: number) {
  if (w && h) node.closest("button")?.style.setProperty("--shot-aspect", String(w / h));
}

function Photo({ agent, path }: { agent: string; path: string }) {
  const { url: src, failed: unavailable } = useRawFile(agent, path);
  const [failed, setFailed] = useState(false);
  if (failed || unavailable) return <ImageOff size={18} aria-label={t("media.gone")} />;
  return src && <img src={src} alt="" title={path.split("/").pop()} decoding="async" onLoad={({ currentTarget: img }) => rememberAspect(img, img.naturalWidth, img.naturalHeight)} onError={() => setFailed(true)} />;
}

function PageImage({ doc, page, full }: { doc: PDFDocumentProxy; page: number; full?: boolean }) {
  const canvas = useRef<HTMLCanvasElement>(null);
  const [failed, setFailed] = useState(false);
  useEffect(() => {
    let gone = false;
    let task: { cancel: () => void } | undefined;
    let loaded: PDFPageProxy | undefined;
    const node = canvas.current!;
    void doc.getPage(page).then((p) => {
      if (gone) return;
      loaded = p;
      const base = p.getViewport({ scale: 1 });
      if (!full) rememberAspect(node, base.width, base.height);
      const scale = Math.min((full ? 2400 : 260) / base.width, (full ? 2400 : 164) / base.height);
      const viewport = p.getViewport({ scale });
      node.width = Math.ceil(viewport.width);
      node.height = Math.ceil(viewport.height);
      const render = p.render({ canvas: node, canvasContext: node.getContext("2d")!, viewport });
      task = render;
      return render.promise;
    }).catch(() => { if (!gone) setFailed(true); });
    return () => {
      gone = true;
      task?.cancel();
      loaded?.cleanup();
      node.width = node.height = 0;
    };
  }, [doc, page, full]);
  if (failed) return <ImageOff size={18} aria-label={t("pdf.failed")} />;
  return <canvas className={full ? "mvimg" : undefined} ref={canvas} aria-label={t("pdf.pageN", { n: page })} />;
}

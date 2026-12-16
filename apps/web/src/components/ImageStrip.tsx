import { useEffect, useRef, useState, type ReactNode } from "react";
import { ChevronRight, ImageOff, Images } from "lucide-react";
import { useRawFile } from "../api";
import { t } from "../i18n";
import type { PDFDocumentProxy, PDFPageProxy } from "../lib/pdf";
import { usePdfDocument } from "../lib/usePdfDocument";
import { Lightbox, Viewer } from "./Media";
import "../styles/image-strip.css";

type Props = { agent: string; onOpen?: (i: number, doc?: PDFDocumentProxy) => void } &
  ({ pdf: string } | { images: { path: string }[]; viewed?: boolean });

export default function ImageStrip(props: Props) {
  const [open, setOpen] = useState(true);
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

  const pdf = "pdf" in props ? props.pdf : undefined;
  const images = "images" in props ? props.images : [];
  const { url: src, failed: unavailable } = useRawFile(near && pdf ? props.agent : undefined, pdf ?? "");
  const { doc, err } = usePdfDocument(src);
  const n = doc?.numPages ?? images.length;
  let label: string;
  if (pdf) label = !doc ? t("pdf.preview") : n === 1 ? t("pdf.single") : t("pdf.pages", { n });
  else if ("viewed" in props && props.viewed) label = n === 1 ? t("media.viewedOne") : t("media.viewed", { n });
  else label = t("media.attached", { n });

  function thumbnail(i: number) {
    if (!near) return null;
    if (doc) return <PageImage doc={doc} page={i + 1} />;
    return <Photo key={images[i].path} agent={props.agent} path={images[i].path} />;
  }

  return (
    <div className="image-strip" ref={box}>
      <button type="button" className="strip-heading" aria-expanded={open} onClick={() => setOpen(!open)} title={pdf}>
        <Images size={15} />
        {label}
        <ChevronRight size={14} />
      </button>
      {open && (
        <div className="strip-body">
          {err || unavailable ? (
            <span className="muted small" title={err}>{err === t("pdf.locked") ? err : t("pdf.failed")}</span>
          ) : n ? (
            <Rail count={n} onOpen={(i) => props.onOpen ? props.onOpen(i, doc ?? undefined) : setAt(i)} pdf={!!pdf} render={thumbnail} />
          ) : (
            <span className="spin sm" />
          )}
        </div>
      )}
      {at !== null && at < n && (doc && pdf ? (
        <Lightbox pdf path={pdf} src={src} n={n} at={at} setAt={setAt}>
          <PageImage key={at} doc={doc} page={at + 1} full />
        </Lightbox>
      ) : (
        <Viewer agent={props.agent} files={images} at={at} setAt={setAt} />
      ))}
    </div>
  );
}

/** Keep only visible pages and one neighbour on either side decoded. */
function Rail({ count, onOpen, pdf, render }: { count: number; onOpen: (i: number) => void; pdf: boolean; render: (i: number) => ReactNode }) {
  const rail = useRef<HTMLDivElement>(null);
  const [range, setRange] = useState([0, 0]);
  useEffect(() => {
    const el = rail.current!;
    function measure() {
      const stride = count > 1 ? (el.children[1] as HTMLElement).offsetLeft : el.scrollWidth;
      if (!stride) return;
      const start = Math.max(0, Math.floor(el.scrollLeft / stride) - 1);
      const end = Math.ceil((el.scrollLeft + el.clientWidth) / stride) + 1;
      setRange(([a, b]) => a === start && b === end ? [a, b] : [start, end]);
      el.toggleAttribute("data-left", el.scrollLeft > 1);
      el.toggleAttribute("data-right", el.scrollWidth - el.scrollLeft > el.clientWidth + 1);
    }
    const ro = new ResizeObserver(measure);
    ro.observe(el);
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
        <button type="button" key={i} aria-label={pdf ? t("pdf.page", { i: i + 1, n: count }) : t("media.imageN", { i: i + 1, n: count })} onClick={() => onOpen(i)}>
          {i >= range[0] && i < range[1] && render(i)}
          {pdf && <span>{i + 1}</span>}
        </button>
      ))}
    </div>
  );
}

function Photo({ agent, path }: { agent: string; path: string }) {
  const { url: src, failed: unavailable } = useRawFile(agent, path);
  const [failed, setFailed] = useState(false);
  if (failed || unavailable) return <ImageOff size={18} aria-label={t("media.gone")} />;
  return src && <img src={src} alt="" title={path.split("/").pop()} decoding="async" onError={() => setFailed(true)} />;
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

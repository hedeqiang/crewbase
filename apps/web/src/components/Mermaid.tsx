import "../styles/11b-mermaid.css";
// ```mermaid blocks drawn as diagrams. Mermaid is large, so it is loaded
// the first time a diagram is on screen; its output is SVG made with
// securityLevel "strict" (no scripts, no click handlers, HTML labels
// sanitized), then passed through DOMPurify's SVG profile before it is
// put in the page (a second line, should Mermaid let something through).
// Source and diagram can be switched, the diagram opens
// full size, and while an answer is still streaming the source shows
// until the block is complete.

import { useEffect, useId, useLayoutEffect, useRef, useState, type CSSProperties } from "react";
import { Dialog } from "./Dialog";
import FencedCode, { CodeCopy } from "./FencedCode";
import { Code2, Download, Maximize2, Minus, Network, Plus, X } from "lucide-react";
import { t } from "../i18n";
import { toast } from "../store";
import { Popover, useMenu } from "./Popover";
import { errMsg, rawErr } from "../lib/errors";

function isDark(): boolean {
  const th = document.documentElement.dataset.theme;
  return th ? th === "dark" : window.matchMedia("(prefers-color-scheme: dark)").matches;
}

type Purify = typeof import("dompurify").default;
let purifying: Promise<Purify> | null = null;

function sanitizeCss(css: string): string {
  return css
    .replace(/\/\*[\s\S]*?\*\//g, "")
    .replace(/@import\b[^;\n]*(?:;|$)/gi, "")
    .replace(/url\(\s*['"]?\s*(?:https?:|\/\/)[^)]*\)/gi, "none")
    .replace(/expression\s*\(/gi, "blocked(");
}

/** The SVG Mermaid made, with anything that is not drawing removed:
 *  scripts, event handlers, foreignObject (labels are SVG text here),
 *  links out and external references. Its <style> (the theme) stays,
 *  stripped of @import / external url() / expression(). */
async function clean(svg: string): Promise<string> {
  if (!purifying) {
    purifying = import("dompurify").then((m) => {
      const p = m.default(window);
      p.addHook("uponSanitizeElement", (node) => {
        if (node.nodeName?.toLowerCase() === "style" && node.textContent) {
          node.textContent = sanitizeCss(node.textContent);
        }
      });
      return p;
    });
  }
  const p = await purifying;
  return p.sanitize(svg, {
    USE_PROFILES: { svg: true, svgFilters: true },
    ADD_TAGS: ["style"],
    FORBID_TAGS: ["foreignObject", "script", "a", "image", "use"],
    FORBID_ATTR: ["href", "xlink:href"],
  });
}

/** Isolate the renderer's CSS. Only the size changes when zooming, so even
 *  complex diagrams need to be parsed just once per view. */
function ShadowSvg({ svg, large = false }: { svg: string; large?: boolean }) {
  const hostRef = useRef<HTMLSpanElement>(null);
  useLayoutEffect(() => {
    const host = hostRef.current;
    if (!host) return;
    const root = host.shadowRoot ?? host.attachShadow({ mode: "open" });
    root.innerHTML = svg;
    const drawing = root.querySelector("svg");
    if (!drawing) return;
    drawing.style.display = "block";
    drawing.style.margin = "auto";
    drawing.style.height = "auto";
    if (large) {
      const { width, height } = drawing.viewBox.baseVal;
      const ratio = width > 0 && height > 0 ? width / height : 1;
      drawing.style.maxWidth = "none";
      drawing.style.width = `calc(min(100cqw, 100cqh * ${ratio}) * var(--mmd-zoom, 1))`;
    } else {
      drawing.style.width = "100%";
      drawing.style.maxHeight = "min(60dvh, 540px)";
    }
  }, [svg, large]);
  return <span className="mmdsvg" ref={hostRef} />;
}

export function MermaidBlock({ code }: { code: string }) {
  const id = "mmd" + useId().replace(/[^a-zA-Z0-9]/g, "");
  const [svg, setSvg] = useState<string | null>(null);
  const [err, setErr] = useState<string | null>(null);
  const [source, setSource] = useState(false);
  const toggleRef = useRef<HTMLButtonElement>(null);
  const restoreFocus = useRef(false);
  useLayoutEffect(() => {
    if (restoreFocus.current) toggleRef.current?.focus({ preventScroll: true });
    restoreFocus.current = false;
  }, [source]);
  const [full, setFull] = useState(false);
  const [dark, setDark] = useState(isDark());

  // follow the app's theme
  useEffect(() => {
    const mq = window.matchMedia("(prefers-color-scheme: dark)");
    const on = () => setDark(isDark());
    mq.addEventListener("change", on);
    const mo = new MutationObserver(on);
    mo.observe(document.documentElement, { attributes: true, attributeFilter: ["data-theme"] });
    return () => {
      mq.removeEventListener("change", on);
      mo.disconnect();
    };
  }, []);

  useEffect(() => {
    let live = true;
    const text = code.trim();
    if (!text) return;
    // Markdown mounts this component only after the closing fence.
    async function render() {
      try {
        const { renderDiagram } = await import("../lib/mermaid");
        if (!live) return;
        const out = await renderDiagram(id, text, dark, getComputedStyle(document.body).fontFamily);
        if (!live) return;
        const safe = await clean(out.svg);
        if (live) {
          setSvg(safe);
          setErr(null);
        }
      } catch (e) {
        if (live) {
          setErr(rawErr(e).split("\n").slice(0, 3).join("\n"));
          setSvg(null);
          setFull(false);
        }
      }
    }
    void render();
    return () => { live = false; };
  }, [code, dark, id]);

  const mode = source ? t("mmd.diagram") : t("mmd.source");
  const toggle = svg && (
    <button ref={toggleRef} type="button" className="codecopy" title={mode} aria-label={mode} onClick={() => {
      // Source and diagram use different toolbars. Preserve the same
      // keyboard position when React replaces one with the other.
      restoreFocus.current = true;
      setSource(!source);
    }}>
      {source ? <Network size={14} /> : <Code2 size={14} />}
      <span>{mode}</span>
    </button>
  );
  if (!svg || source) {
    return (
      <>
        <FencedCode lang="mermaid" code={code}>{toggle}</FencedCode>
        {err && <div className="mmderr small" role="status">{t("mmd.error", { error: err })}</div>}
      </>
    );
  }
  return (
    <div className="codewrap mmdwrap">
      <div className="codebar">
        <span className="codelang">mermaid</span>
        {toggle}
        <DownloadMenu svg={svg} code={code} />
        <button type="button" className="codecopy" title={t("mmd.full")} aria-label={t("mmd.full")} onClick={() => setFull(true)}>
          <Maximize2 size={14} />
        </button>
        <CodeCopy code={code} />
      </div>
      <button type="button" className="mmdopen" aria-label={t("mmd.full")} onClick={() => setFull(true)}>
        <ShadowSvg svg={svg} />
      </button>
      {full && <MermaidFull svg={svg} code={code} onClose={() => setFull(false)} />}
    </div>
  );
}

function MermaidFull({ svg, code, onClose }: { svg: string; code: string; onClose: () => void }) {
  const [zoom, setZoom] = useState(1);
  return (
    <Dialog portal className="mmdfull" label={t("mmd.full")} onClose={onClose}>
      <div className="codebar">
        <span className="codelang">mermaid</span>
        <button className="codecopy" type="button" title={t("pdf.zoomOut")} aria-label={t("pdf.zoomOut")} disabled={zoom <= 0.5} onClick={() => setZoom(Math.max(0.5, zoom / 1.25))}>
          <Minus size={16} />
        </button>
        <button type="button" className="codecopy mmdzoom" title={t("mmd.fit")} aria-label={t("mmd.fit")} onClick={() => setZoom(1)}>
          {Math.round(zoom * 100)}%
        </button>
        <button className="codecopy" type="button" title={t("pdf.zoomIn")} aria-label={t("pdf.zoomIn")} disabled={zoom >= 16} onClick={() => setZoom(Math.min(16, zoom * 1.25))}>
          <Plus size={16} />
        </button>
        <DownloadMenu svg={svg} code={code} />
        <button className="codecopy" type="button" title={t("common.close")} aria-label={t("common.close")} onClick={onClose}>
          <X size={16} />
        </button>
      </div>
      <div className="mmdstage" tabIndex={0} style={{ "--mmd-zoom": zoom } as CSSProperties}>
        <ShadowSvg svg={svg} large />
      </div>
    </Dialog>
  );
}

// ---------------------------------------------------------------- download

/** 下载: the diagram as PNG (2× for sharp text, on the theme's background)
 *  or SVG. Made in the page; the desktop shell saves it to Downloads. */
function DownloadMenu({ svg, code }: { svg: string; code: string }) {
  const m = useMenu();
  const save = async (kind: "png" | "svg") => {
    m.close();
    try {
      const doc = standalone(svg);
      const name = fileName(code) + "." + kind;
      if (kind === "svg") {
        saveBlob(new Blob([doc.text], { type: "image/svg+xml" }), name);
      } else {
        saveBlob(await toPNG(doc), name);
      }
      toast(t("mmd.saved", { name }));
    } catch (e) {
      toast(t("mmd.saveFailed", { error: errMsg(e) }), "error");
    }
  };
  return (
    <>
      <button type="button" className="codecopy" ref={m.ref} onClick={m.toggle} aria-haspopup="menu" aria-expanded={m.open} title={t("mmd.download")} aria-label={t("mmd.download")}>
        <Download size={13} />
      </button>
      <Popover anchor={m.anchor} open={m.open} onClose={m.close} align="end" width={200}>
        <button className="mi" type="button" onClick={() => void save("png")}>
          <span className="g">
            {t("mmd.png")}
            <span>{t("mmd.pngDesc")}</span>
          </span>
        </button>
        <button className="mi" type="button" onClick={() => void save("svg")}>
          <span className="g">
            {t("mmd.svg")}
            <span>{t("mmd.svgDesc")}</span>
          </span>
        </button>
      </Popover>
    </>
  );
}

/** The diagram as a file on its own: explicit size, the theme's background
 *  and the page's font (an SVG opened elsewhere knows neither). */
function standalone(svg: string): { text: string; width: number; height: number } {
  const doc = new DOMParser().parseFromString(svg, "image/svg+xml");
  const el = doc.documentElement;
  if (!(el instanceof SVGSVGElement)) throw new Error("not an SVG");
  const vb = (el.getAttribute("viewBox") ?? "").split(/[\s,]+/).map(Number);
  const box = vb.length === 4 && vb.every((n) => Number.isFinite(n)) ? vb : [0, 0, 0, 0];
  const [x, y] = box;
  let [, , width, height] = box;
  if (!width || !height) {
    width = parseFloat(el.getAttribute("width") ?? "") || 800;
    height = parseFloat(el.getAttribute("height") ?? "") || 600;
  }
  el.setAttribute("xmlns", "http://www.w3.org/2000/svg");
  el.setAttribute("width", String(Math.ceil(width)));
  el.setAttribute("height", String(Math.ceil(height)));
  // Mermaid 13 also defines the diagram palette with inline CSS variables.
  el.style.removeProperty("max-width");
  const bg = doc.createElementNS("http://www.w3.org/2000/svg", "rect");
  bg.setAttribute("x", String(x));
  bg.setAttribute("y", String(y));
  bg.setAttribute("width", String(width));
  bg.setAttribute("height", String(height));
  bg.setAttribute("fill", isDark() ? "#1c1c1c" : "#ffffff");
  el.insertBefore(bg, el.firstChild);
  const font = getComputedStyle(document.body).fontFamily;
  const st = doc.createElementNS("http://www.w3.org/2000/svg", "style");
  st.textContent = `svg { font-family: ${font}; }`;
  el.insertBefore(st, el.firstChild);
  return { text: new XMLSerializer().serializeToString(el), width, height };
}

async function toPNG(d: { text: string; width: number; height: number }): Promise<Blob> {
  const scale = 2;
  const img = new Image();
  img.decoding = "sync";
  const url = "data:image/svg+xml;charset=utf-8," + encodeURIComponent(d.text);
  await new Promise<void>((ok, fail) => {
    img.onload = () => ok();
    img.onerror = () => fail(new Error("the diagram could not be drawn"));
    img.src = url;
  });
  const c = document.createElement("canvas");
  c.width = Math.ceil(d.width * scale);
  c.height = Math.ceil(d.height * scale);
  const g = c.getContext("2d");
  if (!g) throw new Error("no canvas");
  g.drawImage(img, 0, 0, c.width, c.height);
  return await new Promise<Blob>((ok, fail) => c.toBlob((b) => (b ? ok(b) : fail(new Error("PNG export failed"))), "image/png"));
}

function saveBlob(b: Blob, name: string) {
  const url = URL.createObjectURL(b);
  const a = document.createElement("a");
  a.href = url;
  a.download = name;
  a.rel = "noopener";
  document.body.appendChild(a);
  a.click();
  a.remove();
  setTimeout(() => URL.revokeObjectURL(url), 30_000);
}

/** mermaid-<kind>-<yyyymmdd-hhmm>: the diagram's type from its first line. */
function fileName(code: string): string {
  const kind = (code.trim().split(/\s+/)[0] || "diagram").replace(/[^a-zA-Z0-9-]/g, "").toLowerCase() || "diagram";
  const d = new Date();
  const p = (n: number) => String(n).padStart(2, "0");
  return `mermaid-${kind}-${d.getFullYear()}${p(d.getMonth() + 1)}${p(d.getDate())}-${p(d.getHours())}${p(d.getMinutes())}`;
}

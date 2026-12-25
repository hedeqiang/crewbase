import { memo, useMemo, useRef, type ReactNode } from "react";
import { Check, ChevronLeft, ChevronRight, Copy } from "lucide-react";
import katex from "katex";
import "katex/dist/katex.min.css";
import "../styles/markdown-math.css";
import { useCopy } from "../clipboard";
import { t } from "../i18n";
import { useScrollEdges } from "./useScrollEdges";
import { reducedMotion } from "../lib/motion";
import { toast } from "../store";

function typeset(tex: string, display: boolean) {
  if (tex.length > 8192) return null;
  try {
    // Keep macros local to this expression. No HTML, URL or image commands.
    return katex.renderToString(tex, { displayMode: display, trust: false, strict: "ignore", throwOnError: true, maxExpand: 500, maxSize: 20 });
  } catch {
    return null;
  }
}

export default memo(function MarkdownMath({ tex, display = false }: { tex: string; display?: boolean }) {
  const html = useMemo(() => typeset(tex, display), [tex, display]);
  const content = html ? <span dangerouslySetInnerHTML={{ __html: html }} /> : <code>{tex}</code>;
  if (!display) return <span className="mdinlineeq" title={tex}>{content}</span>;
  return <Equation tex={tex}>{content}</Equation>;
});

function Equation({ tex, children }: { tex: string; children: ReactNode }) {
  const viewport = useRef<HTMLDivElement>(null);
  const edges = useScrollEdges(viewport);
  const page = (direction: number) => {
    const box = viewport.current;
    if (box) box.scrollBy({ left: direction * box.clientWidth * .8, behavior: reducedMotion() ? "instant" : "smooth" });
  };
  const { copy, copied } = useCopy();
  const label = t(copied ? "msg.copied" : "msg.copyMath");
  return (
    <div className="mdequation">
      <div ref={viewport} tabIndex={edges ? 0 : undefined}><span>{children}</span></div>
      <div className="mdeq-actions">
        {!!edges && (
          <>
            <button type="button" className="ix" aria-label={t("msg.mathPrev")} title={t("msg.mathPrev")} disabled={!(edges & 1)} onClick={() => page(-1)}><ChevronLeft size={16} /></button>
            <button type="button" className="ix" aria-label={t("msg.mathNext")} title={t("msg.mathNext")} disabled={!(edges & 2)} onClick={() => page(1)}><ChevronRight size={16} /></button>
          </>
        )}
        <button type="button" className="ix" title={label} aria-label={label} onClick={() => void copy(tex).then((ok) => ok || toast(t("msg.copyFailed")))}>
          {copied ? <Check size={14} /> : <Copy size={14} />}
        </button>
      </div>
    </div>
  );
}

import "../styles/markdown-code.css";
import { useEffect, useMemo, useState, type ReactNode } from "react";
import { AppWindow, Check, Copy, Maximize2, WrapText, X } from "lucide-react";
import { useCopy } from "../clipboard";
import { t } from "../i18n";
import { ensureHighlight, fenceLang, highlightLines, isLangLoaded } from "../lib/highlight";
import { getState, sessionAgent, toast } from "../store";
import { Dialog } from "./Dialog";
import { previewSnippet } from "./Preview";

export function CodeCopy({ code }: { code: string }) {
  const { copied, copy } = useCopy();
  const label = copied ? t("msg.copied") : t("msg.copyCode");
  return (
    <button type="button" className={"codecopy" + (copied ? " on" : "")} aria-label={label} title={label} onClick={() => void copy(code).then((ok) => ok || toast(t("msg.copyFailed")))}>
      {copied ? <Check size={14} /> : <Copy size={14} />}
      <span aria-live="polite">{copied ? t("msg.copied") : t("msg.copy")}</span>
    </button>
  );
}

type Props = { code: string; lang?: string; done?: boolean; children?: ReactNode };

export default function FencedCode({ code, lang, done = true, children }: Props) {
  const [wrap, setWrap] = useState(false);
  const [full, setFull] = useState(false);
  const [opening, setOpening] = useState(false);
  const html = useHighlighted(code, lang, done);
  const preview = done && /^html?$/i.test(lang ?? "") && code.trim() && sessionAgent(getState().current);
  const view = (big: boolean) => (
    <div className="codewrap">
      <div className="codebar">
        <span className="codelang" title={lang}>{lang || "text"}</span>
        {!big && children}
        {!big && preview && (
          <button type="button" className="codecopy codeprev" disabled={opening} aria-label={t("preview.btn")} title={t("preview.inPanel")} onClick={() => {
            setOpening(true);
            void previewSnippet(code).finally(() => setOpening(false));
          }}>
            <AppWindow size={14} />
            <span>{opening ? t("common.loading") : t("preview.btn")}</span>
          </button>
        )}
        <button type="button" className="codecopy" aria-label={t("fx.wrap")} title={t("fx.wrap")} aria-pressed={wrap} onClick={() => setWrap(!wrap)}>
          <WrapText size={15} />
        </button>
        {!big && (
          <button type="button" className="codecopy" aria-label={t("mmd.full")} title={t("mmd.full")} onClick={() => setFull(true)}>
            <Maximize2 size={14} />
          </button>
        )}
        <CodeCopy code={code} />
        {big && (
          <button type="button" className="codecopy" aria-label={t("common.close")} title={t("common.close")} onClick={() => setFull(false)}>
            <X size={16} />
          </button>
        )}
      </div>
      <pre className={"codeblk" + (wrap ? " wrapped" : "")} tabIndex={0}>{html !== null ? <code dangerouslySetInnerHTML={{ __html: html }} /> : <code>{code}</code>}</pre>
    </div>
  );
  return (
    <>
      {view(false)}
      {full && (
        <Dialog portal className="codefull" label={lang || t("msg.codeBlock")} onClose={() => setFull(false)}>
          {view(true)}
        </Dialog>
      )}
    </>
  );
}

/** Load the grammar once the fence closes. A grammar finishing after the
 *  language changed must not turn a different block into escaped text. */
function useHighlighted(code: string, lang: string | undefined, done: boolean): string | null {
  const hl = done && code.length <= 100_000 ? fenceLang(lang) : "";
  const [loaded, setLoaded] = useState(() => isLangLoaded(hl) ? hl : "");
  useEffect(() => {
    if (!hl || loaded === hl) return;
    let live = true;
    void ensureHighlight(hl).then((ok) => {
      if (ok && live) setLoaded(hl);
    });
    return () => { live = false; };
  }, [hl, loaded]);
  return useMemo(() => (hl && loaded === hl ? highlightLines(code, hl).join("\n") : null), [hl, loaded, code]);
}

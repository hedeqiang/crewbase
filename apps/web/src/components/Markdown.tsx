import { Fragment, memo, Suspense, useEffect, useMemo, useState, type ReactNode } from "react";
import { lazyRetry } from "../lib/chunks";
import { AppWindow, Check, Copy } from "lucide-react";
import { previewSnippet } from "./Preview";
import { useCopy } from "../clipboard";
import { t } from "../i18n";
import { toast } from "../store";
import { ErrorBoundary } from "./ErrorBoundary";
import { ensureHighlight, fenceLang, highlightLines, isLangLoaded } from "../lib/highlight";
import { healStreamingMarkdown, tokenizeStreamText } from "../streamText";

const MermaidBlock = lazyRetry(() => import("./Mermaid").then((m) => ({ default: m.MermaidBlock })));

// Markdown-lite: fenced code (with a copy button and the language),
// headings, bullet / numbered / task lists, block quotes, rules, GFM
// tables, paragraphs, and inline `code`, **bold**, *italic*, ~~strike~~,
// [links](url).
// Never uses innerHTML, except for highlight.js output (escaped code).

/** A fenced code block: the language (when given) and a copy button that
 *  copies the code exactly as written. */
export function CodeBlock({ code, lang, done = true }: { code: string; lang?: string; done?: boolean }) {
  const { copied, copy } = useCopy();
  const label = copied ? t("msg.copied") : t("msg.copyCode");
  const html = useHighlighted(code, lang, done);
  return (
    <div className={"codewrap" + (lang ? " haslang" : "")}>
      {lang && <span className="codelang">{lang}</span>}
      {HTML_LANG_RE.test(lang ?? "") && code.trim() && (
        <button type="button" className="codecopy codeprev" aria-label={t("preview.btn")} title={t("preview.inPanel")} onClick={() => void previewSnippet(code)}>
          <AppWindow size={13} />
          <span>{t("preview.btn")}</span>
        </button>
      )}
      <button type="button" className={"codecopy" + (copied ? " on" : "")} aria-label={label} title={label} onClick={() => void copy(code).then((ok) => ok || toast(t("msg.copyFailed")))}>
        {copied ? <Check size={13} /> : <Copy size={13} />}
        <span>{copied ? t("msg.copied") : t("msg.copy")}</span>
      </button>
      <pre className="codeblk">{html !== null ? <code dangerouslySetInnerHTML={{ __html: html }} /> : <code>{code}</code>}</pre>
    </div>
  );
}

/** Highlighted HTML for a finished code block (null: show it as plain text).
 *  The grammar loads on demand; until then, and while the block is still
 *  streaming, the text is plain (same glyphs, so nothing moves when the
 *  colours arrive). highlight.js escapes the code, so the HTML is safe. */
function useHighlighted(code: string, lang: string | undefined, done: boolean): string | null {
  const hl = done ? fenceLang(lang) : "";
  const [ready, setReady] = useState(() => !!hl && isLangLoaded(hl));
  useEffect(() => {
    if (!hl || isLangLoaded(hl)) {
      setReady(!!hl);
      return;
    }
    let live = true;
    void ensureHighlight(hl).then((ok) => live && setReady(ok));
    return () => {
      live = false;
    };
  }, [hl]);
  return useMemo(() => (hl && ready && code.length <= 100_000 ? highlightLines(code, hl).join("\n") : null), [hl, ready, code]);
}

const INLINE_RE = /(`[^`\n]+`)|(\*\*[^*\n]+\*\*)|(\*[^*\n]+\*)|(\[[^\]\n]+\]\((https?:\/\/[^)\s]+)\))|(https?:\/\/[^\s<>()\u3000-\u303f\uff00-\uffef]+[^\s<>().,;:!?'"\u3000-\u303f\uff00-\uffef])|(~~[^~\n]+~~)/g;
const HTML_LANG_RE = /^html?$/i;
const MERMAID_LANG_RE = /^mermaid$/i;
const FENCE_RE = /^(\s*)(`{3,}|~{3,})\s*([\w+#.-]*)/;
const HR_RE = /^\s{0,3}([-*_])(\s*\1){2,}\s*$/;
const HEADING_RE = /^(#{1,6})\s+(.*?)(\s+#+)?\s*$/;
const UL_RE = /^\s*[-*+]\s+/;
const TASK_RE = /^\[([ xX])\]\s+/;
const OL_RE = /^\s*\d+[.)]\s+/;
const BQ_RE = /^\s*>/;
const BQ_STRIP_RE = /^\s*>\s?/;
const PARA_FENCE_RE = /^\s*(```|~~~)/;
const PARA_HEAD_RE = /^(#{1,6})\s+/;
const PARA_LIST_RE = /^\s*([-*+]|\d+[.)])\s+/;

function streamSpan(s: string, key: string): ReactNode {
  const toks = tokenizeStreamText(s);
  return (
    <Fragment key={key}>
      {toks.map((tok, idx) => (
        <span key={idx} className="smtok">
          {tok}
        </span>
      ))}
    </Fragment>
  );
}

function inline(s: string, key = "", streaming = false): ReactNode[] {
  const out: ReactNode[] = [];
  INLINE_RE.lastIndex = 0;
  let last = 0;
  let m: RegExpExecArray | null;
  let i = 0;
  while ((m = INLINE_RE.exec(s))) {
    if (m.index > last) {
      const slice = s.slice(last, m.index);
      out.push(streaming ? streamSpan(slice, `${key}-p${i}`) : slice);
    }
    const k = `${key}-m${i++}`;
    if (m[1]) {
      out.push(
        <code key={k} className={streaming ? "smtok" : undefined}>
          {m[1].slice(1, -1)}
        </code>,
      );
    } else if (m[2]) {
      const inner = m[2].slice(2, -2);
      out.push(<b key={k}>{streaming ? streamSpan(inner, `${k}-t`) : inner}</b>);
    } else if (m[3]) {
      const inner = m[3].slice(1, -1);
      out.push(<i key={k}>{streaming ? streamSpan(inner, `${k}-t`) : inner}</i>);
    } else if (m[7]) {
      const inner = m[7].slice(2, -2);
      out.push(<s key={k}>{streaming ? streamSpan(inner, `${k}-t`) : inner}</s>);
    } else if (m[4]) {
      const text = m[4].slice(1, m[4].indexOf("]"));
      out.push(
        <a key={k} href={m[5]} target="_blank" rel="noreferrer noopener">
          {streaming ? streamSpan(text, `${k}-t`) : text}
        </a>,
      );
    } else if (m[6]) {
      out.push(
        <a key={k} className={streaming ? "smtok" : undefined} href={m[6]} target="_blank" rel="noreferrer noopener">
          {m[6]}
        </a>,
      );
    }
    last = m.index + m[0].length;
  }
  if (last < s.length) {
    const tail = s.slice(last);
    out.push(streaming ? streamSpan(tail, `${key}-p${i}`) : tail);
  }
  return out;
}

const isRow = (l: string) => /^\s*\|.*\|\s*$/.test(l);
const isSep = (l: string) => /^\s*\|?\s*:?-{2,}:?\s*(\|\s*:?-{2,}:?\s*)*\|?\s*$/.test(l);

function cells(l: string): string[] {
  return l
    .trim()
    .replace(/^\|/, "")
    .replace(/\|$/, "")
    .split("|")
    .map((c) => c.trim());
}

function align(sep: string): ("left" | "center" | "right" | undefined)[] {
  return cells(sep).map((c) => {
    const l = c.startsWith(":"), r = c.endsWith(":");
    return l && r ? "center" : r ? "right" : l ? "left" : undefined;
  });
}

function withBreaks(lines: string[], key: string, streaming = false): ReactNode[] {
  return lines.flatMap((l, i) => (i ? [<br key={`${key}-br${i}`} />, ...inline(l, `${key}-${i}`, streaming)] : inline(l, `${key}-${i}`, streaming)));
}

/** Markdown text as React elements; a render error shows one line in its
 *  place instead of taking the message (or the feed) down with it. */
export const Markdown = memo(function Markdown({ text, streaming = false }: { text: string; streaming?: boolean }) {
  return (
    <ErrorBoundary variant="inline">
      <MarkdownBody text={text} streaming={streaming} />
    </ErrorBoundary>
  );
});

function MarkdownBody({ text, streaming }: { text: string; streaming: boolean }) {
  const src = streaming ? healStreamingMarkdown(text) : text;
  const lines = (src.includes("\r") ? src.replace(/\r\n/g, "\n") : src).split("\n");
  const blocks: ReactNode[] = [];
  let i = 0;
  let b = 0;
  while (i < lines.length) {
    const line = lines[i];
    const key = "b" + b++;
    const fence = line.match(FENCE_RE);
    if (fence) {
      const body: string[] = [];
      const close = new RegExp("^\\s*" + fence[2][0] + "{" + fence[2].length + ",}\\s*$");
      const indent = fence[1].length;
      i++;
      while (i < lines.length && !close.test(lines[i])) {
        const l = lines[i++];
        // a fence inside a list item is indented, and so is its body
        body.push(indent && l.slice(0, indent).trim() === "" ? l.slice(indent) : l);
      }
      // the closing fence arrived (while streaming, an open block is still growing)
      const closed = i < lines.length;
      i++;
      const codeStr = body.join("\n");
      blocks.push(
        MERMAID_LANG_RE.test(fence[3]) ? (
          <ErrorBoundary key={key} variant="inline">
            <Suspense fallback={<CodeBlock code={codeStr} lang="mermaid" />}>
              <MermaidBlock code={codeStr} />
            </Suspense>
          </ErrorBoundary>
        ) : (
          <CodeBlock key={key} code={codeStr} lang={fence[3] || undefined} done={closed || !streaming} />
        ),
      );
      continue;
    }
    if (HR_RE.test(line)) {
      blocks.push(<hr key={key} className="mdhr" />);
      i++;
      continue;
    }
    if (!line.trim()) {
      i++;
      continue;
    }
    if (isRow(line) && i + 1 < lines.length && isSep(lines[i + 1])) {
      const head = cells(line);
      const al = align(lines[i + 1]);
      i += 2;
      const rows: string[][] = [];
      while (i < lines.length && isRow(lines[i])) rows.push(cells(lines[i++]));
      blocks.push(
        <div key={key} className="mdtable">
          <table>
            <thead>
              <tr>
                {head.map((c, j) => (
                  <th key={j} style={{ textAlign: al[j] }}>
                    {inline(c, `${key}-h${j}`, streaming)}
                  </th>
                ))}
              </tr>
            </thead>
            <tbody>
              {rows.map((r, ri) => (
                <tr key={ri}>
                  {head.map((_, j) => (
                    <td key={j} style={{ textAlign: al[j] }}>
                      {inline(r[j] ?? "", `${key}-${ri}-${j}`, streaming)}
                    </td>
                  ))}
                </tr>
              ))}
            </tbody>
          </table>
        </div>,
      );
      continue;
    }
    const h = line.match(HEADING_RE);
    if (h) {
      const level = Math.min(h[1].length, 4) as 1 | 2 | 3 | 4;
      const Tag = `h${level}` as "h1" | "h2" | "h3" | "h4";
      blocks.push(
        <Tag key={key} className={`mdh mdh${level}`}>
          {inline(h[2], key, streaming)}
        </Tag>,
      );
      i++;
      continue;
    }
    if (UL_RE.test(line)) {
      const items: string[] = [];
      while (i < lines.length && UL_RE.test(lines[i])) items.push(lines[i++].replace(UL_RE, ""));
      blocks.push(
        <ul key={key}>
          {items.map((x, j) => {
            const task = TASK_RE.exec(x);
            if (!task) return <li key={j}>{inline(x, `${key}-${j}`, streaming)}</li>;
            return (
              <li key={j} className="task">
                <input type="checkbox" checked={task[1] !== " "} readOnly disabled aria-label={task[1] !== " " ? t("msg.taskDone") : t("msg.taskOpen")} />
                {inline(x.slice(task[0].length), `${key}-${j}`, streaming)}
              </li>
            );
          })}
        </ul>,
      );
      continue;
    }
    if (OL_RE.test(line)) {
      const items: string[] = [];
      while (i < lines.length && OL_RE.test(lines[i])) items.push(lines[i++].replace(OL_RE, ""));
      blocks.push(
        <ol key={key}>
          {items.map((x, j) => (
            <li key={j}>{inline(x, `${key}-${j}`, streaming)}</li>
          ))}
        </ol>,
      );
      continue;
    }
    if (BQ_RE.test(line)) {
      const q: string[] = [];
      while (i < lines.length && BQ_RE.test(lines[i])) q.push(lines[i++].replace(BQ_STRIP_RE, ""));
      blocks.push(<blockquote key={key}>{withBreaks(q, key, streaming)}</blockquote>);
      continue;
    }
    const para: string[] = [];
    while (
      i < lines.length &&
      lines[i].trim() &&
      !PARA_FENCE_RE.test(lines[i]) &&
      !HR_RE.test(lines[i]) &&
      !(isRow(lines[i]) && lines[i + 1] !== undefined && isSep(lines[i + 1])) &&
      !PARA_HEAD_RE.test(lines[i]) &&
      !PARA_LIST_RE.test(lines[i]) &&
      !BQ_RE.test(lines[i])
    )
      para.push(lines[i++]);
    blocks.push(<p key={key}>{withBreaks(para, key, streaming)}</p>);
  }
  return <Fragment>{blocks}</Fragment>;
}

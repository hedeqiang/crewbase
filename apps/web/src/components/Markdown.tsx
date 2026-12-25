import { Fragment, memo, Suspense, useContext, useEffect, useMemo, useState, type ReactNode } from "react";
import { lazyRetry } from "../lib/chunks";
import { AppWindow, Check, Copy, Image as ImageIcon } from "lucide-react";
import { previewPath, previewSnippet } from "./Preview";
import { ReplyAgentCtx, SessionCtx } from "./conversation/context";
import { replyFilePath } from "../lib/replyFile";
import { getSSH, useSSH } from "../lib/ssh";
import { confirmDialog } from "./Confirm";
import { useCopy } from "../clipboard";
import { t } from "../i18n";
import { agentOfSession, getState, setState, toast, useStore } from "../store";
import { ErrorBoundary } from "./ErrorBoundary";
import { ensureHighlight, fenceLang, highlightLines, isLangLoaded } from "../lib/highlight";
import { healStreamingMarkdown, tokenizeStreamText } from "../streamText";
import { parseInline, parseMarkdown, settleStreaming, type Block, type Inline } from "../lib/markdown";

const MermaidBlock = lazyRetry(() => import("./Mermaid").then((m) => ({ default: m.MermaidBlock })));

// Renders the tree lib/markdown.ts parses (see there for what it reads):
// fenced code with a copy button and the language, Mermaid diagrams,
// headings, nested and numbered lists, task lists, quotes, rules, tables.
// Images show as links (no remote fetch from a reply). Never uses
// innerHTML, except for highlight.js output (escaped code).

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

const HTML_LANG_RE = /^html?$/i;
const MERMAID_LANG_RE = /^mermaid$/i;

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

function ReplyFile({ node }: { node: Extract<Inline, { t: "file" }> }) {
  const agent = useContext(ReplyAgentCtx);
  const session = useContext(SessionCtx);
  const local = useStore((s) => s.tier === "desktop" && s.current === session && agentOfSession(session, s)?.id === agent?.id);
  const remote = useSSH(session);
  if (!agent) return node.raw;
  const path = replyFilePath(node.href, agent.workspace);
  const html = path && /\.html?$/i.test(path);
  const label = node.label || path || node.href;
  if (!local || remote || !path || (!html && agent.kind === "chat" && !agent.localAgent)) {
    return <span>{label}</span>;
  }
  const open = async () => {
    const { fileDirty, fileOpen } = getState();
    if (fileDirty && (html || fileOpen !== path) && !(await confirmDialog(t("files.discard")))) return;
    const s = getState();
    if (s.current !== session || s.tier !== "desktop" || getSSH(session) || agentOfSession(session, s)?.id !== agent.id) return;
    if (html) await previewPath(agent.id, path);
    else setState({ fileOpen: path, fileOpenN: s.fileOpenN + 1, panelOpen: true, panelTab: "files" });
  };
  return (
    <button type="button" className="linkbtn mdfile" title={path} onClick={open}>{label}</button>
  );
}

function renderInline(nodes: Inline[], key: string, streaming: boolean): ReactNode[] {
  return nodes.map((n, i) => {
    const k = `${key}-${i}`;
    switch (n.t) {
      case "text":
        return streaming ? streamSpan(n.s, k) : <Fragment key={k}>{n.s}</Fragment>;
      case "code":
        return (
          <code key={k} className={streaming ? "smtok" : undefined}>
            {n.s}
          </code>
        );
      case "b":
        return <b key={k}>{renderInline(n.c, k, streaming)}</b>;
      case "i":
        return <i key={k}>{renderInline(n.c, k, streaming)}</i>;
      case "s":
        return <s key={k}>{renderInline(n.c, k, streaming)}</s>;
      case "file":
        return <ReplyFile key={k} node={n} />;
      case "a":
        return (
          <a key={k} href={n.href} target="_blank" rel="noreferrer noopener">
            {renderInline(n.c, k, streaming)}
          </a>
        );
      case "img":
        return (
          <a key={k} className="mdimg" href={n.href} target="_blank" rel="noreferrer noopener" title={n.href}>
            <ImageIcon size={13} aria-hidden />
            {n.alt || t("msg.image")}
          </a>
        );
      case "br":
        return <br key={k} />;
    }
  });
}

const inline = (s: string, key: string, streaming: boolean) => renderInline(parseInline(s), key, streaming);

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
  const blocks = useMemo(() => parseMarkdown(streaming ? healStreamingMarkdown(settleStreaming(text)) : text), [text, streaming]);
  return <Fragment>{renderBlocks(blocks, "b", streaming)}</Fragment>;
}

function renderBlocks(blocks: Block[], key: string, streaming: boolean): ReactNode[] {
  return blocks.map((b, i) => renderBlock(b, `${key}${i}`, streaming));
}

function renderBlock(b: Block, key: string, streaming: boolean): ReactNode {
  switch (b.t) {
    case "code":
      return MERMAID_LANG_RE.test(b.lang) ? (
        <ErrorBoundary key={key} variant="inline">
          <Suspense fallback={<CodeBlock code={b.code} lang="mermaid" />}>
            <MermaidBlock code={b.code} />
          </Suspense>
        </ErrorBoundary>
      ) : (
        // while streaming, a block without its closing fence is still growing
        <CodeBlock key={key} code={b.code} lang={b.lang || undefined} done={b.closed || !streaming} />
      );
    case "hr":
      return <hr key={key} className="mdhr" />;
    case "heading": {
      const Tag = `h${b.level}` as "h1" | "h2" | "h3" | "h4";
      return (
        <Tag key={key} className={`mdh mdh${b.level}`}>
          {inline(b.text, key, streaming)}
        </Tag>
      );
    }
    case "table":
      return (
        <div key={key} className="mdtable">
          <table>
            <thead>
              <tr>
                {b.head.map((c, j) => (
                  <th key={j} style={{ textAlign: b.align[j] }}>
                    {inline(c, `${key}-h${j}`, streaming)}
                  </th>
                ))}
              </tr>
            </thead>
            <tbody>
              {b.rows.map((r, ri) => (
                <tr key={ri}>
                  {r.map((c, j) => (
                    <td key={j} style={{ textAlign: b.align[j] }}>
                      {inline(c, `${key}-${ri}-${j}`, streaming)}
                    </td>
                  ))}
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      );
    case "list": {
      const items = b.items.map((it, j) => {
        const k = `${key}-${j}`;
        // a tight item's first paragraph sits on the marker's line, without a <p>
        const [first, ...rest] = it.blocks;
        const lead = first && first.t === "para" && !b.loose ? paraLines(first.lines, k, streaming) : null;
        const content = lead ? [lead, ...renderBlocks(rest, `${k}-`, streaming)] : renderBlocks(it.blocks, `${k}-`, streaming);
        if (it.task === null) return <li key={j}>{content}</li>;
        return (
          <li key={j} className="task">
            <input type="checkbox" checked={it.task} readOnly disabled aria-label={it.task ? t("msg.taskDone") : t("msg.taskOpen")} />
            {content}
          </li>
        );
      });
      const cls = b.loose ? "loose" : undefined;
      return b.ordered ? (
        <ol key={key} className={cls} start={b.start !== 1 ? b.start : undefined}>
          {items}
        </ol>
      ) : (
        <ul key={key} className={cls}>
          {items}
        </ul>
      );
    }
    case "quote":
      return <blockquote key={key}>{renderBlocks(b.blocks, `${key}-`, streaming)}</blockquote>;
    case "para":
      return <p key={key}>{paraLines(b.lines, key, streaming)}</p>;
  }
}

/** A paragraph's lines, each newline a line break (chat style). */
function paraLines(lines: string[], key: string, streaming: boolean): ReactNode {
  return <Fragment key={key + "-l"}>{lines.flatMap((l, i) => (i ? [<br key={`${key}-br${i}`} />, ...inline(l, `${key}-${i}`, streaming)] : inline(l, `${key}-${i}`, streaming)))}</Fragment>;
}

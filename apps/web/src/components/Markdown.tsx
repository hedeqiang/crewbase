import { Fragment, memo, Suspense, useMemo, type ReactNode } from "react";
import { lazyRetry } from "../lib/chunks";
import { reducedMotion } from "../lib/motion";
import { t } from "../i18n";
import { ErrorBoundary } from "./ErrorBoundary";
import MarkdownTable from "./MarkdownTable";
import { healStreamingMarkdown, tokenizeStreamText } from "../streamText";
import { parseInline, parseMarkdown, settleStreaming, type Block, type Inline } from "../lib/markdown";

const MarkdownMath = lazyRetry(() => import("./MarkdownMath"));
const MarkdownAsset = lazyRetry(() => import("./MarkdownAsset"));
const MermaidBlock = lazyRetry(() => import("./Mermaid").then((m) => ({ default: m.MermaidBlock })));

// Renders the tree lib/markdown.ts parses (see there for what it reads):
// fenced code with a copy button and the language, Mermaid diagrams,
// headings, nested and numbered lists, task lists, quotes, rules, tables.
// Images never contact external hosts until the user requests a preview.

const FencedCode = lazyRetry(() => import("./FencedCode"));

/** Keep text selectable while the controls and grammar load. */
export function CodeBlock({ code, lang, done = true }: { code: string; lang?: string; done?: boolean }) {
  return (
    <Suspense fallback={
      <div className="codewrap">
        <div className="codebar"><span className="codelang">{lang || "text"}</span></div>
        <pre className="codeblk"><code>{code}</code></pre>
      </div>
    }>
      <FencedCode code={code} lang={lang} done={done} />
    </Suspense>
  );
}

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

function renderInline(nodes: Inline[], key: string, streaming: boolean, inLink = false): ReactNode[] {
  return nodes.map((n, i) => {
    const k = `${key}-${i}`;
    switch (n.t) {
      case "text":
        return streaming && !reducedMotion() ? streamSpan(n.s, k) : <Fragment key={k}>{n.s}</Fragment>;
      case "code":
        return (
          <code key={k} className={streaming ? "smtok" : undefined}>
            {n.s}
          </code>
        );
      case "b":
        return <b key={k}>{renderInline(n.c, k, streaming, inLink)}</b>;
      case "i":
        return <i key={k}>{renderInline(n.c, k, streaming, inLink)}</i>;
      case "s":
        return <s key={k}>{renderInline(n.c, k, streaming, inLink)}</s>;
      case "math":
        return <Suspense key={k} fallback={n.s}><MarkdownMath tex={n.s} /></Suspense>;
      case "a":
        if (inLink) return <Fragment key={k}>{renderInline(n.c, k, streaming, true)}</Fragment>;
        return (
          <a key={k} href={n.href} target="_blank" rel="noreferrer noopener">
            {renderInline(n.c, k, streaming, true)}
          </a>
        );
      case "file":
      case "img": {
        const label = n.t === "file" ? n.label || n.href : n.alt || t("msg.image");
        if (inLink) return <Fragment key={k}>{label}</Fragment>;
        return <Suspense key={k} fallback={label}><MarkdownAsset key={n.href} node={n} /></Suspense>;
      }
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
    case "math":
      if (streaming && !b.closed) return <div key={key} className="mdeqpending" aria-busy="true">…</div>;
      if (!b.closed || !b.tex) return <pre className="codeblk" key={key}>{b.raw}</pre>;
      return <Suspense key={key} fallback={<pre className="codeblk">{b.tex}</pre>}><MarkdownMath tex={b.tex} display /></Suspense>;
    case "code":
      if (/^math$/i.test(b.lang) && b.closed) {
        return <Suspense key={key} fallback={<pre className="codeblk">{b.code}</pre>}><MarkdownMath tex={b.code} display /></Suspense>;
      }
      return MERMAID_LANG_RE.test(b.lang) && b.closed ? (
        <ErrorBoundary key={key} variant="inline">
          <Suspense fallback={<CodeBlock code={b.code} lang="mermaid" />}>
            <MermaidBlock key={b.code} code={b.code} />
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
      return <MarkdownTable key={key} table={b} render={inline} streaming={streaming} />;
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

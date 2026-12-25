import "../styles/10-preview-files.css";
import { FileList, FileRow, FolderGlyph } from "./FileMenu";
import { Skeleton } from "./Skeleton";
import { Fragment, useEffect, useMemo, useRef, useState } from "react";
import { BookCheck, ChevronDown, ChevronRight, ChevronUp, Columns2, Download, Eye, FileDiff as FileDiffIcon, FileSearch, Folder, GitBranch, Pencil, Play, RefreshCw, Rows3, Save, Undo2, WrapText, X } from "lucide-react";
import { API, desktop, rawURL, type AgentView, type ChangesView, type FileChange, type FileContent, type FileDiff, type FileEntry, type Hunk } from "../api";
import { t, type Key } from "../i18n";
import { isComposing } from "../ime";
import { ago } from "../format";
import { getState, setState, toast, toastError, useStore } from "../store";
import { Markdown } from "./Markdown";
import { PdfView } from "./PdfView";
import { FileTable, fileTable, PreviewCopy } from "./FileTable";
import { FileMedia } from "./FileMedia";
import { ErrorBoundary } from "./ErrorBoundary";
import { shortPath } from "./Conversation";
import { confirmDialog } from "./Confirm";
import { previewPath } from "./Preview";
import { ensureHighlight, highlightLines, isLangLoaded, langOf } from "../lib/highlight";
import { FileGlyph, FileName, kindName, treeIndent } from "../lib/fileicons";
import { parentDir, toggleDir, treeAt, type TreeLocation } from "../lib/fileTree";
import { changedRanges, markRanges } from "../lib/worddiff";
import { PublishBtn, refreshPublished, usePublished } from "./Publish";
import type { LibFileLink, TurnChanges } from "../api";
import { TurnFiles } from "./TurnFiles";
import { errMsg } from "../lib/errors";

function sizeFmt(n: number): string {
  if (n < 1024) return n + " B";
  if (n < 1024 * 1024) return (n / 1024).toFixed(1).replace(/\.0$/, "") + " KB";
  return (n / 1024 / 1024).toFixed(1) + " MB";
}

const HTML_RE = /\.html?$/i;
const IMAGE_RE = /\.(png|jpe?g|gif|webp|svg|ico|bmp)$/i;
const VIDEO_RE = /\.(mp4|webm|mov)$/i;
const DOC_RE = /\.(docx?|xlsx?|pptx?|zip|gz|tar|heic|bmp|tiff?)$/i;
const PDF_RE = /\.pdf$/i;

type View = "files" | "changes";
const VIEW_KEY = "crewbase.files.view";
const WRAP_KEY = "crewbase.files.wrap";
const LAYOUT_KEY = "crewbase.diff.layout";
function setDirty(fileDirty: boolean) {
  if (getState().fileDirty !== fileDirty) setState({ fileDirty });
}
const read = (k: string, d: string) => {
  try {
    return localStorage.getItem(k) ?? d;
  } catch {
    return d;
  }
};
const write = (k: string, v: string) => {
  try {
    localStorage.setItem(k, v);
  } catch {
    /* private window */
  }
};

/** 文件 tab: 文件 (the workspace tree and a file) and 改动 (what changed,
 *  as a diff). When `standaloneFile` is provided (e.g. a file opened directly
 *  into its own workbench tab), skip the explorer tree and top mode switcher
 *  and show the file content directly. */
export function FilesTab({ agent, standaloneFile, onRevealTree }: { agent: AgentView; standaloneFile?: string; onRevealTree?: () => void }) {
  const historySession = useStore((s) => s.tier === "desktop" ? s.current : null);
  // the open file is the store's (and so the address's: router.ts)
  const storeSel = useStore((s) => s.fileOpen);
  const openN = useStore((s) => s.fileOpenN);
  const sel = standaloneFile ?? storeSel;
  const setSel = (p: string | null) => setState({ fileOpen: p });
  const [view, setView] = useState<View>(() => (sel ? "files" : read(VIEW_KEY, "files") === "changes" ? "changes" : "files"));
  const [tick, setTick] = useState(0);
  const [changes, setChanges] = useState<ChangesView | null>(null);
  const [tree, setTree] = useState(() => treeAt(parentDir(sel ?? "")));
  const toggle = (path: string) => setTree((prev) => toggleDir(prev, path));
  const status = useMemo(() => {
    const m = new Map<string, string>();
    for (const f of changes?.files ?? []) {
      m.set(f.path, f.status);
      // a folder holding changes shows a dot
      const parts = f.path.split("/");
      for (let i = 1; i < parts.length; i++) m.set(parts.slice(0, i).join("/") + "/", m.get(parts.slice(0, i).join("/") + "/") ?? "dir");
    }
    return m;
  }, [changes]);
  const confirmDiscard = async () => !getState().fileDirty || (await confirmDialog(t("files.discard")));
  const pickFile = async (p: string | null) => {
    if (p === sel) return;
    if (!(await confirmDiscard())) return;
    setSel(p);
  };
  const switchView = async (v: View) => {
    if (v === view) return;
    if (v === "changes" && !(await confirmDiscard())) return;
    setView(v);
  };
  const refresh = async () => {
    if (!(await confirmDiscard())) return;
    setTick((x) => x + 1);
  };
  // the conversation's events: changes are looked at again as the agent works
  // the changes are asked again every 3 events, not on each one
  const evBucket = useStore((s) => Math.floor((s.events[agent.session] ?? []).length / 3));

  // a file opened from elsewhere (an attachment, 打开文件) shows it
  useEffect(() => {
    if (sel) {
      setView("files");
      setTree((prev) => treeAt(parentDir(sel), prev.open));
    }
  }, [sel, openN]);
  useEffect(() => {
    if (!standaloneFile) write(VIEW_KEY, view);
  }, [view, standaloneFile]);
  useEffect(() => {
    let live = true;
    API.changes(agent.id).then(
      (c) => live && setChanges(c),
      () => live && setChanges(null),
    );
    return () => {
      live = false;
    };
  }, [agent.id, tick, evBucket]);

  if (standaloneFile && view === "files") {
    return (
      <div className="fx">
        <Preview
          key={agent.id + standaloneFile + tick}
          agentId={agent.id}
          path={standaloneFile}
          change={changes?.files.find((f) => f.path === standaloneFile)}
          onDiff={() => void switchView("changes")}
          onRefresh={() => void refresh()}
          onRevealTree={onRevealTree}
          onDirty={setDirty}
        />
      </div>
    );
  }

  const n = changes?.files.length ?? 0;
  const renderChanges = (snapshot?: TurnChanges, seq?: number) => (
    <Changes key={snapshot?.turn ?? agent.id} agent={agent} data={snapshot ?? changes} seq={seq} initialPath={sel}
      onChanged={setChanges} onOpen={(p) => { setSel(p); setView("files"); }} />
  );
  return (
    <div className="fx">
      <div className="fxbar">
        <div className="seg fxseg" role="tablist">
          <button type="button" role="tab" aria-selected={view === "files"} onClick={() => void switchView("files")}>
            <Folder size={15} />{t("fx.files")}
          </button>
          <button type="button" role="tab" aria-selected={view === "changes"} onClick={() => void switchView("changes")}>
            <FileDiffIcon size={15} />{t("fx.changes")}
            {n > 0 && <span className="fxn">{n}</span>}
          </button>
        </div>
        <span className="fxpath mono" title={agent.workspace}>
          {changes?.branch && (
            <span className="fxbranch">
              <GitBranch size={15} />
              {changes.branch}
            </span>
          )}
          {shortPath(agent.workspace)}
        </span>
        <button className="ix" type="button" aria-label={t("files.refresh")} title={t("files.refresh")} onClick={() => void refresh()}>
          <RefreshCw size={16} />
        </button>
      </div>
      {view === "files" ? (
        <div className="fxfiles">
          <FileList agent={agent} className="fxtree">
            <Dir key={agent.id + tick} agentId={agent.id} path="" depth={0} sel={sel} onPick={(p) => void pickFile(p)} status={status} tree={tree} toggle={toggle} />
          </FileList>
          {sel ? (
            <Preview key={agent.id + sel + tick} agentId={agent.id} path={sel} onClose={() => void pickFile(null)} change={changes?.files.find((f) => f.path === sel)} onDiff={() => void switchView("changes")} onDirty={setDirty} />
          ) : (
            <div className="fxempty small muted">{t("fx.pick")}</div>
          )}
        </div>
      ) : historySession ? (
        <TurnFiles key={agent.id + "/" + historySession} agent={agent.id} session={historySession} tick={tick} onRestore={() => { setSel(null); setTick((x) => x + 1); }}>
          {renderChanges}
        </TurnFiles>
      ) : renderChanges()}
    </div>
  );
}

// ---------------------------------------------------------------- tree

type DirProps = {
  agentId: string;
  path: string;
  depth: number;
  sel: string | null;
  onPick: (path: string) => void;
  status: Map<string, string>;
  tree: TreeLocation;
  toggle: (path: string) => void;
};

function Dir({ path, depth, ...props }: DirProps) {
  const { agentId, sel, onPick, status, tree, toggle } = props;
  const [entries, setEntries] = useState<FileEntry[] | null>(null);
  const [err, setErr] = useState<string | null>(null);
  useEffect(() => {
    let live = true;
    API.files(agentId, path)
      .then((r) => live && setEntries((r.entries ?? []).slice().sort((a, b) => (a.dir === b.dir ? a.name.localeCompare(b.name) : a.dir ? -1 : 1))))
      .catch((e) => live && setErr(errMsg(e)));
    return () => {
      live = false;
    };
  }, [agentId, path]);
  const pad = treeIndent(depth);
  if (err) return <div className="small errt tree-note" style={pad}>{err}</div>;
  if (!entries) return <div className="small muted tree-note" style={pad}>{t("common.loading")}</div>;
  if (!entries.length) return <div className="small muted tree-note" style={pad}>{t("files.empty")}</div>;
  return (
    <>
      {entries.map((e) => {
        const p = path ? path + "/" + e.name : e.name;
        if (e.dir) {
          const st = status.get(p + "/");
          return (
            <Fragment key={p}>
              <div className="fxrow">
                <FileRow path={p} className="file-row fxn2" type="button" title={p} style={pad} aria-expanded={tree.open.has(p)} aria-current={!sel && tree.dir === p} onClick={() => toggle(p)}>
                  <FolderGlyph open={tree.open.has(p)} />
                  <span className="g">{e.name}</span>
                  {st && <i className="fxdot" title={t("fx.hasChanges")} />}
                </FileRow>
                {e.project ? <RunPreviewBtn agentId={agentId} path={p} /> : e.index && <PreviewBtn agentId={agentId} path={p + "/"} />}
              </div>
              {tree.open.has(p) && <Dir {...props} path={p} depth={depth + 1} />}
            </Fragment>
          );
        }
        const st = status.get(p);
        return (
          <div key={p} className="fxrow">
            <FileRow path={p} className="file-row fxn2 file" type="button" aria-current={sel === p} style={pad} onClick={() => onPick(p)} title={`${p}\n${sizeFmt(e.size)} · ${ago(e.modified)}`}>
              <FileGlyph path={p} />
              <FileName className={"g" + (st ? " st-" + st : "")} name={e.name} />
              {st ? <span className={"fxst st-" + st} title={t(`fx.st.${st}` as Key)}>{STATUS_MARK[st] ?? ""}</span> : null}
            </FileRow>
            {HTML_RE.test(e.name) && <PreviewBtn agentId={agentId} path={p} />}
          </div>
        );
      })}
    </>
  );
}

const STATUS_MARK: Record<string, string> = { added: "A", modified: "M", deleted: "D", renamed: "R" };

/** 预览: opens an HTML file or a folder with index.html in the 预览 tab. */
function PreviewBtn({ agentId, path }: { agentId: string; path: string }) {
  return (
    <button className="ix" type="button" aria-label={t("preview.btn")} title={t("preview.inPanel")} onClick={() => void previewPath(agentId, path)}>
      <Eye size={16} aria-hidden />
    </button>
  );
}

/** 运行并预览: asks the agent to start the project's dev server in the
 *  background and open it in the 预览 tab (its turn shows every step). */
function RunPreviewBtn({ agentId, path }: { agentId: string; path: string }) {
  const agent = useStore((s) => s.agents[agentId]);
  const run = async () => {
    if (!agent) return;
    try {
      await API.send(agentId, { text: t("preview.runAsk", { dir: path }), session: agent.session });
      toast(t("preview.runSent", { name: agent.name }));
    } catch (e) {
      toastError(e);
    }
  };
  return (
    <button className="btn ghost sm" type="button" title={t("preview.runTitle")} disabled={!agent || agent.kind === "chat"} onClick={() => void run()}>
      <Play size={15} aria-hidden />
      {t("preview.run")}
    </button>
  );
}

// ---------------------------------------------------------------- one file

function Preview({ agentId, path, onClose, change, onDiff, onRefresh, onRevealTree, onDirty }: { agentId: string; path: string; onClose?: () => void; change?: FileChange; onDiff: () => void; onRefresh?: () => void; onRevealTree?: () => void; onDirty?: (dirty: boolean) => void }) {
  const [f, setF] = useState<FileContent | null>(null);
  const [err, setErr] = useState<string | null>(null);
  const [edit, setEdit] = useState<string | null>(null);
  const [saving, setSaving] = useState(false);
  const [rendered, setRendered] = useState(true); // Markdown and delimited tables
  const [wrap, setWrap] = useState(() => read(WRAP_KEY, "0") === "1");
  useEffect(() => write(WRAP_KEY, wrap ? "1" : "0"), [wrap]);
  // a changed file: which lines, for the gutter
  const [marks, setMarks] = useState<Map<number, string> | null>(null);
  // the diff is asked again when the change's size moves, not on every new change object
  const diffable = !!change && !change.binary && !change.large && change.status !== "deleted";
  useEffect(() => {
    setMarks(null);
    if (!diffable) return;
    let live = true;
    API.fileDiff(agentId, path).then((d) => live && setMarks(lineMarks(d.hunks)), () => {});
    return () => {
      live = false;
    };
  }, [agentId, path, diffable, change?.added, change?.removed]);
  useEffect(() => {
    let live = true;
    API.file(agentId, path)
      .then((res) => live && setF(res))
      .catch((e) => live && setErr(e?.status === 404 ? t("files.missing") : errMsg(e)));
    return () => {
      live = false;
    };
  }, [agentId, path]);

  const image = IMAGE_RE.test(path) && !/\.svg$/i.test(path);
  const video = VIDEO_RE.test(path);
  const pdf = PDF_RE.test(path);
  const doc = DOC_RE.test(path) || pdf;
  const text = !!f && !f.binary && !f.tooLarge && !doc && !image && !video;
  const table = useMemo(() => text ? fileTable(path, f?.content) : null, [text, path, f]);
  const md = /\.(?:md|markdown|mdown|mkd)$/i.test(path);
  const dirty = edit !== null && edit !== (f?.content ?? "");
  useEffect(() => {
    onDirty?.(dirty);
    return () => onDirty?.(false);
  }, [dirty, onDirty]);
  const save = async (text = edit) => {
    if (saving || text === null || (f && text === (f.content ?? ""))) return;
    setSaving(true);
    try {
      await API.saveFile(agentId, path, text);
      setF({ path, size: new Blob([text]).size, content: text });
      setEdit(null);
      toast(t("files.saved", { name: path }));
    } catch (e) {
      // Keep the native edit recoverable if the gateway rejects the save.
      setEdit(text);
      toast(t("files.saveFailed", { error: errMsg(e) }), "error");
    } finally {
      setSaving(false);
    }
  };
  const beginEdit = async () => {
    const source = f?.content ?? "";
    const open = desktop()?.editDocument;
    if (open) {
      try {
        const result = await open({ path, text: source, mode: "save" });
        if (result === null || (f && result === source)) return;
        await save(result);
        return;
      } catch (e) {
        toastError(e);
      }
    }
    setEdit(source);
  };
  const creatable = !!err && !f && /^(INSTRUCTIONS|MEMORY)\.md$/.test(path);
  const name = path.split("/").pop() ?? path;
  const dirs = path.includes("/") ? path.slice(0, path.lastIndexOf("/")).split("/") : [];
  const lines = text ? (f?.content ?? "").replace(/\n$/, "").split("\n").length : 0;
  const kind = kindName(name);

  return (
    <div className="fxview">
      <div className="fxhead">
        <FileGlyph path={path} size={20} />
        <span className="fxtitle" title={path}>
          <span className="fxcrumb">
            <Crumbs dirs={dirs} />
            <b><FileName name={name} /></b>
          </span>
          {f && <span className="fxmeta">{[kind, text ? t("fx.lines", { n: lines }) : "", sizeFmt(f.size)].filter(Boolean).join(" · ")}</span>}
        </span>
        {change && (
          <button className={"fxchip st-" + change.status} type="button" onClick={onDiff} title={t("fx.seeDiff")}>
            {t(`fx.st.${change.status}` as Key)}
            {!change.binary && !change.large && (
              <>
                <span className="add">+{change.added}</span>
                <span className="del">−{change.removed}</span>
              </>
            )}
          </button>
        )}
        {dirty && <span className="pill amber">{t("files.unsaved")}</span>}
        <span className="sp" />
        {edit === null && text && !((md || table) && rendered) && (
          <button className={"ix" + (wrap ? " on" : "")} type="button" aria-pressed={wrap} aria-label={t("fx.wrap")} title={t("fx.wrap")} onClick={() => setWrap(!wrap)}>
            <WrapText size={16} />
          </button>
        )}
        {edit === null && text && (md || table) && (f?.content ?? "").trim() && (
          <span className="seg fxmini">
            <button type="button" aria-pressed={rendered} onClick={() => setRendered(true)}>
              {t(table ? "att.table" : "fx.rendered")}
            </button>
            <button type="button" aria-pressed={!rendered} onClick={() => setRendered(false)}>
              {t("fx.source")}
            </button>
          </span>
        )}
        {edit === null ? (
          (text || creatable) && (
            <button className="ix" type="button" aria-label={t("files.edit")} title={t("files.edit")} disabled={saving} onClick={() => void beginEdit()}>
              <Pencil size={16} />
            </button>
          )
        ) : (
          <>
            <button className="btn pri sm" type="button" disabled={saving || !dirty} onClick={() => void save()}>
              <Save size={15} />
              {t("common.save")}
            </button>
            <button className="btn ghost sm" type="button" disabled={saving} onClick={async () => (!dirty || (await confirmDialog(t("files.discard")))) && setEdit(null)}>
              {t("common.cancel")}
            </button>
          </>
        )}
        {edit === null && HTML_RE.test(path) && <PreviewBtn agentId={agentId} path={path} />}
        {edit === null && onRevealTree && (
          <button className="ix" type="button" aria-label={t("fx.openInTree")} title={t("fx.openInTree")} onClick={onRevealTree}>
            <Folder size={16} />
          </button>
        )}
        {edit === null && onRefresh && (
          <button className="ix" type="button" aria-label={t("files.refresh")} title={t("files.refresh")} onClick={onRefresh}>
            <RefreshCw size={16} />
          </button>
        )}
        {edit === null && f && (
          <a className="ix" href={rawURL(agentId, path)} download={name} aria-label={t("files.download")} title={t("files.download")}>
            <Download size={16} />
          </a>
        )}
        {edit === null && onClose && (
          <button className="ix" type="button" aria-label={t("common.close")} onClick={onClose}>
            <X size={16} />
          </button>
        )}
      </div>
      {edit !== null ? (
        <textarea
          className="fxedit mono"
          readOnly={saving}
          value={edit}
          autoFocus
          spellCheck={false}
          onChange={(e) => setEdit(e.target.value)}
          onKeyDown={(e) => {
            if ((e.metaKey || e.ctrlKey) && e.key.toLowerCase() === "s") {
              e.preventDefault();
              void save();
            }
          }}
        />
      ) : err ? (
        <div className="fxmsg small">{creatable ? t(path.startsWith("MEMORY") ? "files.noMemory" : "files.noInstructions") : err}</div>
      ) : !f ? (
        <div className="fxmsg"><Skeleton kind="code" /></div>
      ) : image || video ? (
        <div className="att-stage">
          <FileMedia agent={agentId} path={path} kind={image ? "image" : "video"} />
        </div>
      ) : pdf ? (
        <ErrorBoundary resetKey={path}>
          <PdfView agent={agentId} path={path} />
        </ErrorBoundary>
      ) : f.tooLarge ? (
        <div className="fxmsg small">{t("files.tooLarge")}</div>
      ) : f.binary || doc ? (
        <div className="fxmsg fxbin">
          <span className="small">{t("files.binary")}</span>
          <a className="btn sm" href={rawURL(agentId, path)} download={name}>
            <Download size={15} />
            {t("files.download")}
          </a>
        </div>
      ) : table && rendered ? (
        <div className="att-source">
          <div className="att-source-bar">
            <span className="muted small">{t("msg.tableSize", { rows: table.rows.length - 1, cols: table.rows[0].length })}</span>
            <PreviewCopy text={f.content ?? ""} table={table} />
          </div>
          <FileTable table={table} />
          {table.truncated && <div className="small muted">{t("att.truncated")}</div>}
        </div>
      ) : md && rendered && (f.content ?? "").trim() ? (
        <div className="fxbody fxmd mt">
          <Markdown text={f.content ?? ""} />
        </div>
      ) : (f.content ?? "") === "" ? (
        <div className="fxmsg small muted">{t("files.emptyFile")}</div>
      ) : (
        <Code text={f.content ?? ""} path={path} wrap={wrap} marks={marks} />
      )}
    </div>
  );
}

/** lang once its highlighter is loaded, "" (plain text) until then. */
function useHighlightLang(lang: string): string {
  const [ready, setReady] = useState(() => isLangLoaded(lang));
  useEffect(() => {
    if (isLangLoaded(lang)) {
      setReady(true);
      return;
    }
    let live = true;
    setReady(false);
    void ensureHighlight(lang).then((ok) => {
      if (live && ok) setReady(true);
    });
    return () => {
      live = false;
    };
  }, [lang]);
  return ready ? lang : "";
}

/** A file's text, highlighted, with line numbers. */
export function Code({ text, path, wrap = true, marks }: { text: string; path: string; wrap?: boolean; marks?: Map<number, string> | null }) {
  const lang = langOf(path);
  const hl = useHighlightLang(lang);
  const lines = useMemo(() => highlightLines(text.replace(/\n$/, ""), hl), [text, hl]);
  return (
    <div className={"fxbody fxcode hljs" + (wrap ? " wrap" : "")}>
      <table>
        <tbody>
          {lines.map((html, i) => {
            const m = marks?.get(i + 1);
            return (
              <tr key={i} className={m ? "cm-" + m : undefined}>
                <td className="ln" title={m ? t(`fx.mark.${m}` as Key) : undefined}>{i + 1}</td>
                <td className="lc" dangerouslySetInnerHTML={{ __html: html || " " }} />
              </tr>
            );
          })}
        </tbody>
      </table>
    </div>
  );
}

/** Which lines of the new file a diff added or changed, and where lines
 *  were removed (marked on the line after them): the code view's gutter. */
function lineMarks(hunks: Hunk[]): Map<number, string> {
  const m = new Map<number, string>();
  for (const h of hunks) {
    const ls = h.lines;
    let i = 0;
    while (i < ls.length) {
      if (ls[i].t === " ") {
        i++;
        continue;
      }
      let dels = 0;
      while (i < ls.length && ls[i].t === "-") { dels++; i++; }
      let k = 0;
      while (i < ls.length && ls[i].t === "+") {
        if (ls[i].n) m.set(ls[i].n!, k < dels ? "mod" : "add");
        k++;
        i++;
      }
      if (dels > k) {
        const next = ls[i]?.n ?? (h.newStart + h.newLines);
        if (next && !m.has(next)) m.set(next, "del");
      }
    }
  }
  return m;
}

// ---------------------------------------------------------------- changes

function Changes({ agent, data, seq, initialPath, onChanged, onOpen }: {
  agent: AgentView; data: ChangesView | TurnChanges | null; seq?: number; initialPath: string | null;
  onChanged: (c: ChangesView) => void; onOpen: (p: string) => void;
}) {
  const [layout, setLayout] = useState<"unified" | "split">(() => (read(LAYOUT_KEY, "unified") === "split" ? "split" : "unified"));
  const [busy, setBusy] = useState(false);
  const [sel, setSel] = useState(initialPath);
  const pub = usePublished(agent.id);
  useEffect(() => write(LAYOUT_KEY, layout), [layout]);
  // grouped by folder, folders in order, files by name within them
  // a tree of the changed files (a folder with one folder in it shows as "a/b")
  const tree = useMemo(() => changeTree(data?.files ?? []), [data]);
  const [shut, setShut] = useState<Set<string>>(new Set());
  // the files in the order shown, skipping folded folders
  const order = useMemo(() => {
    const out: FileChange[] = [];
    const walk = (ns: CNode[]) => ns.forEach((n) => (n.f ? out.push(n.f) : !shut.has(n.path) && walk(n.kids)));
    walk(tree);
    return out;
  }, [tree, shut]);
  // the file shown: the one picked while it is still changed, else the first
  const cur = order.find((f) => f.path === sel) ?? order[0];
  const at = cur ? order.indexOf(cur) : -1;
  const step = (d: number) => order.length && setSel(order[(at + d + order.length) % order.length].path);
  // J / K between the files (↓ / ↑ in the list), unless typing somewhere
  const stepRef = useRef(step);
  stepRef.current = step;
  useEffect(() => {
    const on = (e: KeyboardEvent) => {
      if (e.defaultPrevented || isComposing(e)) return;
      const el = e.target as HTMLElement | null;
      if (e.metaKey || e.ctrlKey || e.altKey || !el || el.closest('input, textarea, select, [contenteditable=true], .menu, .modal, [role="dialog"], [role="alertdialog"]')) return;
      // arrows only in the list (elsewhere they scroll)
      const inList = !!el.closest(".fxclist");
      if (e.key === "j" || (inList && e.key === "ArrowDown")) { e.preventDefault(); stepRef.current(1); }
      else if (e.key === "k" || (inList && e.key === "ArrowUp")) { e.preventDefault(); stepRef.current(-1); }
    };
    window.addEventListener("keydown", on);
    return () => window.removeEventListener("keydown", on);
  }, []);
  if (!data) return <div className="fxmsg"><Skeleton kind="code" /></div>;
  const snapshot = "turn" in data ? data : undefined;
  const git = "source" in data && data.source === "git";
  if (data.files.length === 0)
    return (
      <div className="fxnone">
        <span className="fxnoneic">
          <GitBranch size={20} />
        </span>
        <b>{t("fx.noChanges")}</b>
        <span className="small muted">{git ? t("fx.noChangesGit") : t("fx.noChangesTracked")}</span>
      </div>
    );
  const revert = async (f: FileChange) => {
    const what = f.status === "added" ? t("fx.revertAdded", { name: f.path }) : t("fx.revertOne", { name: f.path });
    if (!(await confirmDialog({ text: what, ok: t("fx.revert"), danger: true }))) return;
    setBusy(true);
    try {
      onChanged(await API.revertChange(agent.id, f.path));
      toast(t("fx.reverted", { name: f.path }));
    } catch (e) {
      toastError(e);
    } finally {
      setBusy(false);
    }
  };
  const acceptAll = async () => {
    setBusy(true);
    try {
      onChanged(await API.acceptChanges(agent.id));
      toast(t("fx.accepted"));
    } catch (e) {
      toastError(e);
    } finally {
      setBusy(false);
    }
  };
  return (
    <div className="fxchg">
      <div className="fxclist">
        <div className="fxchead">
          <div className="fxcsum">
            <b>{t("fx.nFiles", { n: data.files.length })}</b>
            <span className="add">+{data.added}</span>
            <span className="del">−{data.removed}</span>
            <Bar added={data.added} removed={data.removed} />
          </div>
          {snapshot ? <span className="fxcsrc">{t("tf.turn")}{snapshot.undone && " · " + t("tf.undoneTag")}</span> : (
            <span className="fxcsrc" title={git ? t("fx.srcGit", { branch: data.branch ?? "HEAD" }) : t("fx.srcTracked")}>
              {git ? t("fx.vsBranch", { branch: data.branch ?? "HEAD" }) : t("fx.vsStart")}
            </span>
          )}
        </div>
        <FileList agent={agent} className="fxcfiles" role="listbox" aria-label={t("fx.changes")}>
          {tree.map((n) => (
            <CRow key={n.path} n={n} depth={0} cur={cur?.path} shut={shut} toggle={(p) => setShut((x) => { const y = new Set(x); y.has(p) ? y.delete(p) : y.add(p); return y; })} pick={setSel} pub={pub} />
          ))}
          {"more" in data && data.more && <p className="small muted fxload">{t("fx.more")}</p>}
        </FileList>
        {"source" in data && data.source === "tracked" && (
          <div className="fxcfoot">
            <button className="btn sm" type="button" disabled={busy} onClick={() => void acceptAll()} title={t("fx.acceptHint")}>
              {t("fx.acceptAll")}
            </button>
          </div>
        )}
      </div>
      {cur && (
        <DiffPane
          key={cur.path + cur.added + cur.removed + (cur.updated ?? "")}
          agentId={agent.id}
          snapshot={snapshot}
          seq={seq}
          f={cur}
          n={order.length}
          at={at}
          step={step}
          layout={layout}
          setLayout={setLayout}
          busy={busy}
          onRevert={() => void revert(cur)}
          onOpen={() => onOpen(cur.path)}
        />
      )}
    </div>
  );
}

/** GitHub's five-block bar of added and removed lines. */
function Bar({ added, removed }: { added: number; removed: number }) {
  const total = added + removed;
  // as GitHub does: small changes fill fewer blocks, the rest stay grey
  const filled = total === 0 ? 0 : Math.min(5, total < 5 ? total : 5);
  const g = total ? Math.round((added / total) * filled) : 0;
  return (
    <span className="fxbar5" aria-hidden>
      {[0, 1, 2, 3, 4].map((i) => (
        <i key={i} className={i >= filled ? "" : i < g ? "a" : "d"} />
      ))}
    </span>
  );
}

/** The folders above a file: the nearest two in full, the rest as "…". */
function Crumbs({ dirs }: { dirs: string[] }) {
  const shown = dirs.length > 2 ? ["…", ...dirs.slice(-2)] : dirs;
  return (
    <>
      {shown.map((d, i) => (
        <Fragment key={i}>
          <span className={d === "…" ? "fxell" : undefined}>{d}</span>
          <ChevronRight size={11} />
        </Fragment>
      ))}
    </>
  );
}

/** A node of the changed-files tree: a folder (kids) or a file (f). */
type CNode = { name: string; path: string; kids: CNode[]; f?: FileChange };

function changeTree(files: FileChange[]): CNode[] {
  const root: CNode = { name: "", path: "", kids: [] };
  for (const f of files) {
    const parts = f.path.split("/");
    let at = root;
    parts.forEach((part, i) => {
      const path = parts.slice(0, i + 1).join("/");
      if (i === parts.length - 1) return void at.kids.push({ name: part, path, kids: [], f });
      let d = at.kids.find((k) => !k.f && k.name === part);
      if (!d) at.kids.push((d = { name: part, path, kids: [] }));
      at = d;
    });
  }
  // a folder holding just one folder reads as one row: apps/web
  const byKindAndName = (a: CNode, b: CNode) => Number(!!a.f) - Number(!!b.f) || a.name.localeCompare(b.name);
  const squash = (n: CNode): CNode => {
    let x = n;
    while (!x.f && x.kids.length === 1 && !x.kids[0].f) x = { ...x.kids[0], name: x.name + "/" + x.kids[0].name };
    return { ...x, kids: x.kids.map(squash).sort(byKindAndName) };
  };
  return root.kids.map(squash).sort(byKindAndName);
}

function CRow({ n, depth, cur, shut, toggle, pick, pub }: { n: CNode; depth: number; cur?: string; shut: Set<string>; toggle: (p: string) => void; pick: (p: string) => void; pub: Map<string, LibFileLink> }) {
  const pad = treeIndent(depth);
  if (n.f) {
    const f = n.f;
    return (
      <FileRow path={f.path} change={f.status} type="button" role="option" aria-selected={cur === f.path} className="file-row fxcrow" style={pad} onClick={() => pick(f.path)} title={f.from ? `${f.from} → ${f.path}` : f.path}>
        <FileGlyph path={f.path} />
        <FileName className={"g st-" + f.status} name={n.name} />
        {pub.has(f.path) && <PubMark l={pub.get(f.path)!} />}
        {!f.binary && !f.large && (
          <span className="fxcn">
            {f.added > 0 && <span className="add">+{f.added}</span>}
            {f.removed > 0 && <span className="del">−{f.removed}</span>}
          </span>
        )}
        <span className={"fxst st-" + f.status} title={t(`fx.st.${f.status}` as Key)}>
          {STATUS_MARK[f.status]}
        </span>
      </FileRow>
    );
  }
  const open = !shut.has(n.path);
  return (
    <>
      <FileRow path={n.path} type="button" className="file-row fxcrow dir" style={pad} aria-expanded={open} onClick={() => toggle(n.path)} title={n.path}>
        <FolderGlyph open={open} />
        <span className="g">{n.name}</span>
        <i className="fxdot" />
      </FileRow>
      {open && n.kids.map((k) => <CRow key={k.path} n={k} depth={depth + 1} cur={cur} shut={shut} toggle={toggle} pick={pick} pub={pub} />)}
    </>
  );
}

/** A published file in the 改动 list: in the library, and whether a side moved on. */
function PubMark({ l }: { l: LibFileLink }) {
  const label = l.state === "file" ? t("pub.stFile") : l.state === "doc" ? t("pub.stDoc") : l.state === "both" ? t("pub.stBoth") : t("pub.stSame");
  return (
    <span className={"fxpub pub-" + (l.state || "same")} title={label} aria-label={label}>
      <BookCheck size={11} />
    </span>
  );
}

/** The diff of the file picked in 改动. */
function DiffPane({ agentId, snapshot, seq, f, n, at, step, layout, setLayout, busy, onRevert, onOpen }: {
  snapshot?: TurnChanges; seq?: number;
  agentId: string; f: FileChange; n: number; at: number; step: (d: number) => void;
  layout: "unified" | "split"; setLayout: (l: "unified" | "split") => void; busy: boolean; onRevert: () => void; onOpen: () => void;
}) {
  const [d, setD] = useState<FileDiff | null>(null);
  const [err, setErr] = useState("");
  const [rev, setRev] = useState(0);
  const turn = snapshot?.turn;
  useEffect(() => {
    if (f.binary || f.large) return;
    let live = true;
    const load = turn ? API.turnDiff(agentId, turn, f.path) : API.fileDiff(agentId, f.path);
    load.then(
      (res) => { if (live) { setD(res); setErr(""); } },
      (e) => live && setErr(errMsg(e)),
    );
    return () => {
      live = false;
    };
  }, [agentId, turn, f.path, f.binary, f.large, rev]);
  // the file changed: how it stands against its document may have too
  useEffect(() => refreshPublished(agentId), [agentId]);
  const session = useStore((s) => s.current) ?? undefined;
  const name = f.path.split("/").pop() ?? f.path;
  const dirs = f.path.includes("/") ? f.path.slice(0, f.path.lastIndexOf("/")).split("/") : [];
  // a narrow panel has no room for two columns: one, whatever was picked
  const box = useRef<HTMLElement>(null);
  const [narrow, setNarrow] = useState(false);
  useEffect(() => {
    const el = box.current;
    if (!el) return;
    const ro = new ResizeObserver(() => setNarrow(el.clientWidth < 520));
    ro.observe(el);
    return () => ro.disconnect();
  }, []);
  return (
    <section className="fxview fxcview" ref={box}>
      <header className="fxhead">
        <FileGlyph path={f.path} size={20} />
        <span className="fxtitle" title={f.from ? `${f.from} → ${f.path}` : f.path}>
          <span className="fxcrumb">
            <Crumbs dirs={dirs} />
            <b><FileName name={name} /></b>
          </span>
          <span className="fxmeta">
            <span className={"st-" + f.status}>{t(`fx.st.${f.status}` as Key)}</span>
            {f.from && <> · {t("fx.from", { path: f.from })}</>}
            {!f.binary && !f.large && (
              <>
                {" · "}
                <span className="add">+{f.added}</span> <span className="del">−{f.removed}</span>
              </>
            )}
          </span>
        </span>
        <span className="sp" />
        {n > 1 && (
          <span className="fxnav">
            <button className="ix" type="button" aria-label={t("fx.prevFile")} title={t("fx.prevFile") + " (K)"} onClick={() => step(-1)}>
              <ChevronUp size={16} />
            </button>
            <span className="fxnavn">
              {at + 1}/{n}
            </span>
            <button className="ix" type="button" aria-label={t("fx.nextFile")} title={t("fx.nextFile") + " (J)"} onClick={() => step(1)}>
              <ChevronDown size={16} />
            </button>
          </span>
        )}
        <span className="seg fxmini" role="radiogroup" aria-label={t("fx.layout")}>
          <button type="button" aria-pressed={layout === "unified"} title={t("fx.unified")} aria-label={t("fx.unified")} onClick={() => setLayout("unified")}>
            <Rows3 size={16} />
          </button>
          <button type="button" aria-pressed={layout === "split"} title={t("fx.split")} aria-label={t("fx.split")} onClick={() => setLayout("split")}>
            <Columns2 size={16} />
          </button>
        </span>
        {!snapshot && f.status !== "deleted" && (
          <button className="ix" type="button" aria-label={t("fx.openFile")} title={t("fx.openFile")} onClick={onOpen}>
            <FileSearch size={16} />
          </button>
        )}
        {!snapshot?.undone && f.status !== "deleted" && <PublishBtn agent={agentId} path={f.path} from={{ session, seq }} compact={narrow} onPulled={() => setRev((r) => r + 1)} />}
        {!snapshot && <button className="btn sm ghost fxrevert" type="button" disabled={busy} onClick={onRevert} title={t("fx.revertTitle")}>
          <Undo2 size={15} />
          {t("fx.revert")}
        </button>}
      </header>
      <div className="fxbody">
        {f.binary ? (
          <div className="fxmsg small muted">{t("fx.binary")}</div>
        ) : f.large ? (
          <div className="fxmsg small muted">{t("fx.large")}</div>
        ) : err ? (
          <div className="fxmsg small errt">{err} <button type="button" className="linkbtn" onClick={() => { setErr(""); setRev((r) => r + 1); }}>{t("common.retry")}</button></div>
        ) : !d ? (
          <div className="fxmsg"><Skeleton kind="code" /></div>
        ) : d.hunks.length === 0 ? (
          <div className="fxmsg small muted">{f.status === "deleted" ? t("fx.emptyDeleted") : t("fx.emptyFile")}</div>
        ) : layout === "split" && !narrow ? (
          <SplitDiff hunks={d.hunks} path={f.path} />
        ) : (
          <UnifiedDiff hunks={d.hunks} path={f.path} />
        )}
      </div>
    </section>
  );
}

/** Highlight each side of the hunks as one text so tokens spanning lines
 *  (comments, strings) read right. */
export function useHighlighted(hunks: Hunk[], path: string) {
  const lang = langOf(path);
  const hl = useHighlightLang(lang);
  return useMemo(() => {
    const oldText: string[] = [];
    const newText: string[] = [];
    for (const h of hunks)
      for (const l of h.lines) {
        if (l.t !== "+") oldText.push(l.s);
        if (l.t !== "-") newText.push(l.s);
      }
    const o = highlightLines(oldText.join("\n"), hl);
    const n = highlightLines(newText.join("\n"), hl);
    // an edited line: mark the words that changed (a removed line paired
    // with the added line in the same place of its run)
    let oi = 0;
    let ni = 0;
    for (const h of hunks) {
      const ls = h.lines;
      let i = 0;
      while (i < ls.length) {
        if (ls[i].t === " ") {
          i++;
          oi++;
          ni++;
          continue;
        }
        const dels: { s: string; at: number }[] = [];
        const adds: { s: string; at: number }[] = [];
        while (i < ls.length && ls[i].t === "-") dels.push({ s: ls[i++].s, at: oi++ });
        while (i < ls.length && ls[i].t === "+") adds.push({ s: ls[i++].s, at: ni++ });
        if (dels.length && adds.length && dels.length <= 30 && adds.length <= 30)
          for (let k = 0; k < Math.min(dels.length, adds.length); k++) {
            const c = changedRanges(dels[k].s, adds[k].s);
            if (!c) continue;
            o[dels[k].at] = markRanges(o[dels[k].at] ?? "", c.a);
            n[adds[k].at] = markRanges(n[adds[k].at] ?? "", c.b);
          }
      }
    }
    return { o, n };
  }, [hunks, hl]);
}

function HunkHead({ h, cols }: { h: Hunk; cols: number }) {
  return (
    <tr className="hh">
      <td colSpan={cols}>
        @@ −{h.oldStart},{h.oldLines} +{h.newStart},{h.newLines} @@
      </td>
    </tr>
  );
}

export function UnifiedDiff({ hunks, path }: { hunks: Hunk[]; path: string }) {
  const hl = useHighlighted(hunks, path);
  let oi = 0;
  let ni = 0;
  return (
    <div className="fxdiff hljs">
      <table>
        <tbody>
          {hunks.map((h, hi) => (
            <Fragment key={hi}>
              <HunkHead h={h} cols={4} />
              {h.lines.map((l, li) => {
                const html = l.t === "+" ? hl.n[ni++] : l.t === "-" ? hl.o[oi++] : (ni++, hl.o[oi++]);
                return (
                  <tr key={li} className={l.t === "+" ? "ad" : l.t === "-" ? "rm" : ""}>
                    <td className="ln">{l.o ?? ""}</td>
                    <td className="ln">{l.n ?? ""}</td>
                    <td className="mk">{l.t === " " ? "" : l.t === "-" ? "−" : "+"}</td>
                    <td className="lc" dangerouslySetInnerHTML={{ __html: html || " " }} />
                  </tr>
                );
              })}
            </Fragment>
          ))}
        </tbody>
      </table>
    </div>
  );
}

function SplitDiff({ hunks, path }: { hunks: Hunk[]; path: string }) {
  const hl = useHighlighted(hunks, path);
  // pair removed and added runs side by side, context on both sides
  type Cell = { n?: number; html?: string; t: string } | null;
  const rows: { h?: Hunk; l?: Cell; r?: Cell }[] = [];
  let oi = 0;
  let ni = 0;
  for (const h of hunks) {
    rows.push({ h });
    let i = 0;
    while (i < h.lines.length) {
      const l = h.lines[i];
      if (l.t === " ") {
        rows.push({ l: { n: l.o, html: hl.o[oi++], t: " " }, r: { n: l.n, html: hl.n[ni++], t: " " } });
        i++;
        continue;
      }
      const dels: Cell[] = [];
      const adds: Cell[] = [];
      while (i < h.lines.length && h.lines[i].t === "-") dels.push({ n: h.lines[i++].o, html: hl.o[oi++], t: "-" });
      while (i < h.lines.length && h.lines[i].t === "+") adds.push({ n: h.lines[i++].n, html: hl.n[ni++], t: "+" });
      for (let k = 0; k < Math.max(dels.length, adds.length); k++) rows.push({ l: dels[k] ?? null, r: adds[k] ?? null });
    }
  }
  const cell = (c: Cell | undefined, side: "l" | "r") =>
    c ? (
      <>
        <td className={"ln" + (c.t === "-" ? " rm" : c.t === "+" ? " ad" : "")}>{c.n ?? ""}</td>
        <td className={"lc" + (c.t === "-" ? " rm" : c.t === "+" ? " ad" : "") + (side === "l" ? " sl" : "")} dangerouslySetInnerHTML={{ __html: c.html || " " }} />
      </>
    ) : (
      <>
        <td className="ln nil" />
        <td className={"lc nil" + (side === "l" ? " sl" : "")} />
      </>
    );
  return (
    <div className="fxdiff split hljs">
      <table>
        <colgroup>
          <col className="cn" />
          <col />
          <col className="cn" />
          <col />
        </colgroup>
        <tbody>
          {rows.map((r, i) =>
            r.h ? (
              <HunkHead key={i} h={r.h} cols={4} />
            ) : (
              <tr key={i}>
                {cell(r.l, "l")}
                {cell(r.r, "r")}
              </tr>
            ),
          )}
        </tbody>
      </table>
    </div>
  );
}

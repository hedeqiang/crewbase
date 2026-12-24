import { Avatar } from "./Avatar";
import { DocumentIcon, EmptyFolder } from "./LibraryArtwork";
import { previewTable } from "../lib/libraryPreview";
import { PdfReader } from "./PdfView";
import { Segments } from "./Segments";
import { FilterSearch } from "./FilterSearch";
import "../styles/11-library.css";
// 文档库: the team's documents — what people uploaded, what agents saved and
// the images and videos they generated (features/library). A full page for
// browsing and managing, and a compact right-panel tab to drag documents
// into the conversation.

import { Skeleton } from "./Skeleton";
import { Popover, useMenu } from "./Popover";
import { isComposing } from "../ime";
import { useCallback, useEffect, useMemo, useRef, useState, type DragEvent } from "react";
import {
  ArrowDown,
  ArrowUp,
  Check,
  ChevronLeft,
  ChevronRight,
  ListFilter,
  Maximize2,
  Minimize2,
  Plus,
  Search,
  Bot,
  Download,
  ExternalLink,
  LayoutGrid,
  List,
  Lock,
  Paperclip,
  RotateCcw,
  Sparkles,
  Trash2,
  Upload,
  User,
  X,
  ArrowDownToLine,
  ArrowUpFromLine,
  Tag,
} from "lucide-react";
import { API, desktop, teamOf, libRawText, libRawURL, uploadLibrary, useLibRawURL, type LibFolder, type LibItem, type LibLink, type LibSource, type LibStats, type LibVersion } from "../api";
import { t, type Key, uiLocale } from "../i18n";
import { listTime, modelLabel } from "../format";
import { parseRef } from "../api";
import { agentOfSession, getState, openLibrary, openSession, setState, toast, toastError, useStore } from "../store";
import { addLibraryFile, fmtSize, LIB_DRAG, type LibDrag } from "./Attachments";
import { confirmDialog } from "./Confirm";
import { pull as pullLink, sync as syncLink } from "./Publish";
import { ListToggle } from "./Header";
import { Head } from "./Settings";
import { Markdown } from "./Markdown";
import { Code } from "./Files";
import { usePolling } from "../lib/usePolling";
import { errMsg } from "../lib/errors";

const FOLDERS: LibFolder[] = ["docs", "media", "pages", "inbox"];
const SOURCES: LibSource[] = ["upload", "person", "agent", "generated"];
const VIEW_KEY = "crewbase.library.view";

const SOURCE_ICON = { upload: Paperclip, person: User, agent: Bot, generated: Sparkles };
const isPDF = (it: LibItem) => it.mime === "application/pdf" || /\.pdf$/i.test(it.name);
const isSheet = (it: LibItem) => /\.[ct]sv$/i.test(it.name);
const isImage = (it: LibItem) => /^image\/(png|jpeg|gif|webp)$/.test(it.mime);
const isVideo = (it: LibItem) => /^video\/(mp4|webm)$/.test(it.mime);
const isMarkdown = (it: LibItem) => /\.(md|markdown)$/i.test(it.name);
const isHTML = (it: LibItem) => /\.html?$/i.test(it.name);
const isPlain = (it: LibItem) =>
  it.size < 1 << 20 && (it.mime.startsWith("text/") || /\.(json|ya?ml|toml|csv|tsv|txt|log|xml|sql|sh|py|js|ts|tsx|go|rs|java|rb|css)$/i.test(it.name));

/** «match» → <mark>. */
function Snippet({ text }: { text: string }) {
  const parts = text.replace(/\s+/g, " ").split(/(«[^»]*»)/);
  return (
    <span className="libsnip">
      {parts.map((p, i) => (p.startsWith("«") && p.endsWith("»") ? <mark key={i}>{p.slice(1, -1)}</mark> : <span key={i}>{p}</span>))}
    </span>
  );
}

function useAgentName() {
  const agents = useStore((s) => s.agents);
  return (id?: string) => (id ? agents[id]?.name || id : "");
}

function sourceLine(it: LibItem, agentName: (id?: string) => string): string {
  switch (it.source) {
    case "upload":
      return it.agent ? t("lib.src.uploadTo", { agent: agentName(it.agent) }) : t("lib.src.upload");
    case "person":
      return t("lib.src.person");
    case "generated":
      return t("lib.src.generatedBy", { agent: agentName(it.agent) });
    default:
      return t("lib.src.savedBy", { agent: agentName(it.agent) });
  }
}

interface Filter {
  q: string;
  folder: string;
  source: string;
  tag: string;
}

/** The team's documents for a filter, refreshed every 15 s while shown. */
function useLibrary(team: string, f: Filter, order: Order = "-updated", page = 0, grid = false) {
  // Keep the current rows during polling and view switches, never across
  // searches, filters, teams or pages.
  const key = JSON.stringify([team, f.q.trim(), f.folder, f.source, f.tag, page]);
  const [result, setResult] = useState<{ key: string; items: LibItem[]; more: boolean; err?: string }>();
  const [stats, setStats] = useState<LibStats | null>(null);
  const [tick, setTick] = useState(0);
  const reload = useCallback(() => setTick((n) => n + 1), []);
  useEffect(() => {
    let live = true;
    const h = setTimeout(
      () => {
        API.library(team, { q: f.q.trim(), folder: f.folder, source: f.source, tag: f.tag, order, limit: 101, offset: page * 100, preview: grid ? 1 : undefined })
          .then((r) => {
            if (!live) return;
            setResult({ key, items: r.items.slice(0, 100), more: r.items.length > 100 });
            if (r.stats) setStats(r.stats);
          })
          .catch((e) => live && setResult({ key, items: [], more: false, err: errMsg(e) }));
      },
      f.q ? 180 : 0,
    );
    return () => {
      live = false;
      clearTimeout(h);
    };
  }, [team, f.q, f.folder, f.source, f.tag, tick, order, page, grid, key]);
  usePolling(reload, 15_000, { immediate: false });
  const current = result?.key === key ? result : null;
  return { items: current?.items ?? null, stats, err: current?.err, reload, more: current?.more };
}

function dragData(it: LibItem): LibDrag {
  return { team: it.team, id: it.id, name: it.name, mime: it.mime, size: it.size };
}

function onDragStart(e: DragEvent, it: LibItem) {
  e.dataTransfer.setData(LIB_DRAG, JSON.stringify(dragData(it)));
  e.dataTransfer.setData("text/plain", it.title || it.name);
  e.dataTransfer.effectAllowed = "copy";
}

/** The conversation a document can be attached to (the one open, with an agent that has a workspace). */
function useTarget() {
  const current = useStore((s) => s.current);
  const agents = useStore((s) => s.agents);
  const sessions = useStore((s) => s.sessions);
  const channels = useStore((s) => s.channels);
  return useMemo(() => {
    if (!current || channels[current]) return null;
    const a = agentOfSession(current, { agents, sessions, channels });
    if (!a || a.kind === "chat") return null;
    return { session: current, agent: a };
  }, [current, agents, sessions, channels]);
}

function attachTo(target: { session: string; agent: { id: string } }, it: LibItem) {
  addLibraryFile(target.session, target.agent.id, dragData(it));
}

/** Files dropped on the page are added to the library. */
async function addFilesTo(team: string, files: File[], folder?: string): Promise<LibItem[]> {
  const out: LibItem[] = [];
  for (const f of files) {
    try {
      out.push(await uploadLibrary(team, f, f.name, folder));
    } catch (e) {
      toast(t("lib.addFailed", { name: f.name, error: errMsg(e) }), "error");
    }
  }
  if (out.length) toast(t("lib.added", { n: out.length }));
  return out;
}

// ---------------------------------------------------------------- page

const EMPTY: Filter = { q: "", folder: "", source: "", tag: "" };
const SORTS = ["name", "size", "updated"] as const;
type Sort = (typeof SORTS)[number];
type Order = Sort | `-${Sort}`;
const sortLabel = (field: Sort) => field === "name" ? t("lib.name") : field === "size" ? t("lib.size") : t("lib.meta.updated");

function FolderTabs({ filter, choose, total }: { filter: Filter; choose: (folder: string) => void; total?: number }) {
  return <nav className="libtabs" aria-label={t("lib.byType")}>
    <button type="button" aria-current={!filter.folder} onClick={() => choose("")}>
      {t("lib.all")}{total !== undefined && <span>{total}</span>}
    </button>
    {FOLDERS.map((folder) => <button key={folder} type="button" aria-current={filter.folder === folder} onClick={() => choose(folder)}>
      {t(`lib.folder.${folder}` as Key)}
    </button>)}
  </nav>;
}

function Filters({ stats, filter, change, order, sort }: {
  stats: LibStats | null; filter: Filter; change: (patch: Partial<Filter>) => void;
  order: Order; sort: (s: Sort) => void;
}) {
  const menu = useMenu();
  const active = !!(filter.source || filter.tag || (!filter.q.trim() && order !== "-updated"));
  return <>
    <button ref={menu.ref} type="button" className="ix libfilter" data-active={active} onClick={menu.toggle}
      aria-expanded={menu.open} aria-haspopup="menu" title={t("lib.filters")} aria-label={t("lib.filters")}>
      <ListFilter size={17} />
    </button>
    <Popover anchor={menu.anchor} open={menu.open} onClose={menu.close} width={250} align="end" className="menu libfiltermenu">
      {!filter.q.trim() && <>
        <div className="lnsec">{t("lib.sort")}</div>
        {SORTS.map(field => <button type="button" className="mi" key={field} onClick={() => sort(field)}>
          <span className="g">{sortLabel(field)}</span>
          {order.endsWith(field) && (order.startsWith("-") ? <ArrowDown size={14}/> : <ArrowUp size={14}/>)}
        </button>)}
        <div className="msep" />
      </>}
      <div className="lnsec">{t("lib.bySource")}</div>
      {SOURCES.map((x) => {
        const Icon = SOURCE_ICON[x];
        const on = filter.source === x;
        return <button key={x} type="button" className="mi" aria-pressed={on} disabled={!stats?.sources[x] && !on}
          onClick={() => change({ source: on ? "" : x })}>
          <Icon size={15}/><span className="g">{t(`lib.source.${x}` as Key)}</span>
          {on ? <Check size={14}/> : <span className="muted small">{stats?.sources[x] ?? 0}</span>}
        </button>;
      })}
      {!!stats?.tags.length && <>
        <div className="msep" />
        <div className="lnsec">{t("lib.tags")}</div>
        <div className="libtags">
          {stats.tags.map(({ tag, n }) => <button key={tag} className="libtag" type="button" title={tag}
            aria-pressed={filter.tag === tag} onClick={() => change({ tag: filter.tag === tag ? "" : tag })}>
            <span className="tagl">{tag}</span><span>{n}</span>
          </button>)}
        </div>
      </>}
    </Popover>
  </>;
}

export function LibraryPage({ embedded = false }: { embedded?: boolean }) {
  const team = useStore((s) => s.team);
  return <LibraryBrowser key={team} team={team} embedded={embedded} />;
}

function LibraryBrowser({ team, embedded }: { team: string; embedded: boolean }) {
  const teams = useStore((s) => s.teams);
  const listOpen = useStore((s) => s.listOpen);
  const sel = useStore((s) => s.libOpen);
  const [f, setF] = useState<Filter>(EMPTY);
  const [order, setOrder] = useState<Order>("-updated");
  const [page, setPage] = useState(0);
  const [expanded, expand] = useState(false);
  const [grid, setGrid] = useState(() => {
    try {
      return localStorage.getItem(VIEW_KEY) === "grid";
    } catch {
      return false;
    }
  });
  const [dropping, setDropping] = useState(false);
  const [adding, setAdding] = useState(false);
  const fileInput = useRef<HTMLInputElement>(null);
  const scroll = useRef<HTMLDivElement>(null);
  const { items, stats, err, reload, more } = useLibrary(team, f, order, page, grid);
  const agentName = useAgentName();
  const teamName = teams.length > 1 ? teams.find((x) => x.id === team)?.name : "";
  const empty = !err && items?.length === 0 && stats?.total === 0 && !f.q && !f.source && !f.folder && !f.tag && !sel;
  const search = !!f.q.trim();
  const full = expanded && sel !== null;
  const change = (patch: Partial<Filter>) => {
    setPage(0);
    setF({ ...f, ...patch });
    if (sel !== null) setState({ libOpen: null });
  };
  const sort = (field: Sort) => {
    setPage(0);
    setOrder(order.endsWith(field) ? (order === field ? `-${field}` : field) : field === "name" ? field : `-${field}`);
  };
  useEffect(() => { scroll.current?.scrollTo(0, 0); }, [page, order, f]);
  useEffect(() => { if (sel === null) expand(false); }, [sel]);
  useEffect(() => {
    if (sel !== null) scroll.current?.querySelector('[aria-current="true"]')?.scrollIntoView({ block: "nearest" });
  }, [sel, grid, items?.length]);
  useEffect(() => {
    if (items?.length === 0 && page > 0 && !err) setPage(page - 1);
  }, [items, page, err]);

  const setView = (g: boolean) => {
    setGrid(g);
    try { localStorage.setItem(VIEW_KEY, g ? "grid" : "list"); } catch { /* private mode */ }
  };
  const add = async (files: File[]) => {
    if (!files.length || adding) return;
    setAdding(true);
    const added = await addFilesTo(team, files, f.folder && f.folder !== "media" ? f.folder : undefined);
    setAdding(false);
    if (!added.length || getState().team !== team) return;
    setF({ ...EMPTY, folder: added.every(it => it.folder === f.folder) ? f.folder : "" });
    setPage(0);
    setOrder("-updated");
    reload();
    if (getState().view === "desk" && getState().desk === "library")
      setState({ libOpen: added.length === 1 ? added[0].id : null });
  };
  const addButton = <button className="btn pri libadd" type="button" disabled={adding} onClick={() => fileInput.current?.click()}>
    {adding ? <i className="spin sm"/> : <Plus size={16}/>} {t("lib.add")}
  </button>;
  const tools = <><SummariesSwitch/>{!empty && addButton}</>;
  const column = (field: Sort) => search ? sortLabel(field) : (
    <button type="button" onClick={() => sort(field)} title={t("lib.sort")}>
      {sortLabel(field)}
      {order.endsWith(field) && (order.startsWith("-") ? <ArrowDown size={13}/> : <ArrowUp size={13}/>)}
    </button>
  );
  return (
    <div className={(embedded ? "lib embedded" : "center lib") + (dropping ? " dropping" : "")}
      onDragOver={(e) => {
        if (!Array.from(e.dataTransfer.types).includes("Files")) return;
        e.preventDefault();
        setDropping(true);
      }}
      onDragLeave={(e) => {
        if (!e.currentTarget.contains(e.relatedTarget as Node)) setDropping(false);
      }}
      onDrop={(e) => {
        if (!Array.from(e.dataTransfer.types).includes("Files")) return;
        e.preventDefault();
        setDropping(false);
        void add(Array.from(e.dataTransfer.files));
      }}
    >
      <input ref={fileInput} type="file" multiple hidden onChange={(e) => {
        void add(Array.from(e.target.files ?? []));
        e.target.value = "";
      }}/>
      {embedded ? <Head title={t("lib.title")} sub={teamName ? t("lib.subTeam", { team: teamName }) : t("lib.sub")} right={tools}/> :
        <div className={"chead libhead" + (desktop() ? "" : " web")}>
          {(!listOpen || !desktop()) && <ListToggle/>}
          <span className="who">
            <span className="nm">{t("lib.title")}</span>
            {teamName && <span className="role">{teamName}</span>}
          </span>
          <span className="tr">{tools}</span>
        </div>}
      {empty ? <section className="libempty">
        <EmptyFolder/>
        <h2>{t("lib.emptyTitle")}</h2>
        <p>{t("lib.emptyBody")}</p>
        {addButton}
      </section> :
      <div className={"libbody" + (sel !== null ? " withdetail" : "") + (full ? " reading" : "")}>
        <div className="libbar">
          <FolderTabs filter={f} choose={folder => change({ folder })} total={stats?.total}/>
          <div className="libtools">
            <FilterSearch className="search" value={f.q} label={t("lib.search")} onChange={q => change({ q })}/>
            <Filters stats={stats} filter={f} change={change} order={order} sort={sort}/>
            <Segments>
              <button type="button" aria-pressed={!grid} aria-label={t("lib.viewList")} title={t("lib.viewList")} onClick={() => setView(false)}>
                <List size={16}/>
              </button>
              <button type="button" aria-pressed={grid} aria-label={t("lib.viewGrid")} title={t("lib.viewGrid")} onClick={() => setView(true)}>
                <LayoutGrid size={15}/>
              </button>
            </Segments>
          </div>
        </div>
        {(f.tag || f.source) && <div className="libactive">
          {f.source && <button type="button" className="libtag on" onClick={() => change({ source: "" })}>
            {t(`lib.source.${f.source}` as Key)} <X size={12}/>
          </button>}
          {f.tag && <button type="button" className="libtag on" onClick={() => change({ tag: "" })}>
            <Tag size={12}/><span className="tagl">{f.tag}</span><X size={12}/>
          </button>}
        </div>}
        <div className="libworkspace">
          <section className="libresults" aria-label={t("lib.title")}>
            <div className="libscroll" ref={scroll}>
              {err ? (
                <p className="small libmsg" role="alert">{err} <button type="button" className="btn sm" onClick={reload}>{t("common.retry")}</button></p>
              ) : items === null ? (
                <Skeleton kind="rows"/>
              ) : items.length === 0 ? (
                <div className="libmsg">
                  <Search size={23}/>
                  <b>{t("lib.noMatch")}</b>
                  <button className="btn sm" type="button" onClick={() => change(EMPTY)}>{t("memp.clearFilters")}</button>
                </div>
              ) : grid ? (
                <div className="libgrid">
                  {items.map(it => <GridCard key={it.id} it={it} sel={sel === it.id}/>)}
                </div>
              ) : (
                <div className="librows">
                  <div className="libcolumns">
                    <span>{column("name")}</span>
                    <span className="libtg">{t("lib.tags")}</span>
                    <span className="libsrc">{t("lib.bySource")}</span>
                    <span className="libsz">{column("size")}</span>
                    <span className="libwhen">{column("updated")}</span>
                  </div>
                  {items.map(it => {
                    const Source = SOURCE_ICON[it.source] ?? User;
                    const source = sourceLine(it, agentName);
                    return <button key={it.id} type="button" className="librow" aria-current={sel === it.id}
                      draggable onDragStart={(e) => onDragStart(e, it)}
                      onClick={() => setState({ libOpen: sel === it.id ? null : it.id })}>
                      <span className="libname">
                        <DocumentIcon it={it}/>
                        <span className="g">
                          <b>
                            <span className="libtl" title={it.title || it.name}>{it.title || it.name}</span>
                            {it.private && <Lock size={12} className="lock" aria-label={t("lib.private")}/>}
                          </b>
                          {it.snippet ? <span className="libhit">
                            {it.bySummary ? <span className="libwhere">{t("lsum.by")}</span> : it.passage?.heading && <span className="libwhere">{it.passage.heading}</span>}
                            <Snippet text={it.snippet}/>
                          </span> : <span className="libsub">{source} · {listTime(it.updated)}</span>}
                        </span>
                      </span>
                      <span className="libtg">
                        {(it.tags ?? []).slice(0, 2).map(tag => <span key={tag} title={tag}>{tag}</span>)}
                      </span>
                      <span className="libsrc" title={source}><Source size={14}/><span>{source}</span></span>
                      <span className="libsz">{fmtSize(it.size)}</span>
                      <span className="libwhen" title={new Date(it.updated).toLocaleString(uiLocale())}>{listTime(it.updated)}</span>
                    </button>;
                  })}
                </div>
              )}
            </div>
            {!err && (page > 0 || more) && <div className="libpager">
              <button type="button" className="ix" disabled={!page} aria-label={t("lib.previous")} onClick={() => setPage(page - 1)}><ChevronLeft size={15}/></button>
              {page + 1}
              <button type="button" className="ix" disabled={!more} aria-label={t("lib.next")} onClick={() => setPage(page + 1)}><ChevronRight size={15}/></button>
            </div>}
          </section>
          {sel !== null && <Detail key={sel} team={team} id={sel} onChanged={reload} expanded={full} expand={expand}/>}
        </div>
      </div>}
      {dropping && <div className="libdrop"><Upload size={26}/>{t("lib.dropHere")}</div>}
    </div>
  );
}

function GridCard({ it, sel }: { it: LibItem; sel: boolean }) {
  return (
    <button type="button" className="libcard" aria-current={sel} draggable onDragStart={e => onDragStart(e, it)}
      onClick={() => setState({ libOpen: sel ? null : it.id })} title={it.note || it.title || it.name}>
      <span className="thumb" aria-hidden="true">
        {isImage(it) || isVideo(it) ? <MediaThumb it={it}/> : <DocumentThumb it={it}/>}
        {it.source === "generated" && <Sparkles size={14}/>}
      </span>
      <span className="libcap">
        <DocumentIcon it={it} size={25}/>
        <span>
          <b>{it.private && <Lock size={12}/>}{it.title || it.name}</b>
          {it.snippet ? <Snippet text={it.snippet}/> : <span>{fmtSize(it.size)} · {listTime(it.updated)}</span>}
        </span>
      </span>
    </button>
  );
}

function DocumentThumb({ it }: { it: LibItem }) {
  const text = it.preview || it.snippet?.replace(/[«»]/g, "");
  if (!text) return <DocumentIcon it={it} size={48}/>;
  if (isSheet(it) && it.preview) {
    const { rows } = previewTable(text, /\.tsv$/i.test(it.name) ? "\t" : ",", 8, 4);
    return <span className="libpaper sheet">{rows.map((row, i) =>
      <span key={i}>{row.map((value, j) => <span key={j}>{value}</span>)}</span>)}</span>;
  }
  const [first, ...rest] = text.trim().replace(/^#{1,6}\s+/gm, "").split(/\n+/);
  return <span className="libpaper">
    <strong>{first}</strong>
    {rest.join("\n")}
  </span>;
}

// A relay fetches bytes to create an object URL. Only request one for media.
function MediaThumb({ it }: { it: LibItem }) {
  const src = useLibRawURL(it.team, it.id);
  if (!src) return <DocumentIcon it={it} size={45}/>;
  return isImage(it) ? <img src={src} alt="" loading="lazy"/> : <video src={src} preload="metadata" muted playsInline/>;
}

function AttachMenu({ it }: { it: LibItem }) {
  const menu = useMenu();
  const agents = useStore(s => s.agents);
  const target = useTarget();
  const choices = Object.values(agents).filter(a => !a.ephemeral && a.kind !== "chat" && (a.primary || teamOf(a) === it.team));
  const current = choices.find(a => a.id === target?.agent.id);
  if (!choices.length) return null;
  return <>
    <button className="btn sm libattach" type="button" aria-label={t("lib.attach")} title={t("lib.attach")}
      ref={menu.ref} aria-expanded={menu.open} aria-haspopup="menu" onClick={menu.toggle}>
      <Paperclip size={15}/><span>{t("lib.attach")}</span>
    </button>
    <Popover anchor={menu.anchor} open={menu.open} onClose={menu.close} align="end" className="menu libagents" width={235}>
      <div className="lnsec">{t("lib.choose")}</div>
      {(current ? [current, ...choices.filter(a => a !== current)] : choices).map(agent =>
        <button key={agent.id} type="button" className="mi" onClick={() => {
          const session = agent === current && target ? target.session : agent.session;
          menu.close();
          attachTo({ session, agent }, it);
          openSession(session);
        }}>
          <Avatar agent={agent} size={21}/>
          <span className="g">{agent.name}</span>
          {agent === current && <span className="small muted">{t("lib.current")}</span>}
        </button>)}
    </Popover>
  </>;
}

function Detail({ team, id, onChanged, expanded, expand }: {
  team: string; id: number; onChanged: () => void; expanded: boolean; expand: (value: boolean) => void;
}) {
  const [data, setData] = useState<{ item: LibItem; versions: LibVersion[] } | null>(null);
  const [err, setErr] = useState<string | null>(null);
  const [tick, setTick] = useState(0);
  const [tab, setTab] = useState<"preview" | "source" | "info" | "history">("preview");
  const agentName = useAgentName();
  const sessions = useStore(s => s.sessions);
  const close = () => setState({ libOpen: null });
  useEffect(() => {
    let live = true;
    API.libraryItem(team, id).then(
      result => { if (live) { setData(result); setErr(null); } },
      e => { if (live) setErr(e?.status === 404 ? t("lib.gone") : errMsg(e)); },
    );
    return () => { live = false; };
  }, [team, id, tick]);
  useEffect(() => {
    const escape = (e: KeyboardEvent) => {
      if (e.key !== "Escape" || e.defaultPrevented || isComposing(e) || document.querySelector('[role="alertdialog"], [role="dialog"], .pop')) return;
      if (e.target instanceof Element && e.target.closest("input,textarea,select,[contenteditable=true]")) return;
      e.preventDefault();
      e.stopPropagation();
      if (expanded) expand(false);
      else close();
    };
    window.addEventListener("keydown", escape, true);
    return () => window.removeEventListener("keydown", escape, true);
  }, [expanded, expand]);
  const changed = (it?: LibItem) => {
    if (it) setData(d => d && { ...d, item: it });
    setTick(n => n + 1);
    onChanged();
  };
  const closeButton = <button className="ix" type="button" aria-label={t("common.close")} title={t("common.close")} onClick={close}>
    <X size={17}/>
  </button>;
  if (err || !data) return <aside className="libdetail">
    <div className="libdh"><span className="sp"/>{closeButton}</div>
    {err ? <p className="libmsg" role="alert">{err}
      <button type="button" className="btn sm" onClick={() => { setErr(null); setTick(n => n + 1); }}>{t("common.retry")}</button>
    </p> : <Skeleton kind="rows"/>}
  </aside>;
  const it = data.item;
  const remove = async () => {
    if (!(await confirmDialog({ text: t("lib.deleteConfirm", { name: it.title || it.name }), danger: true, ok: t("common.delete") }))) return;
    try {
      await API.deleteLibrary(team, it.id);
      if (getState().libOpen === it.id) close();
      onChanged();
    } catch (e) {
      toastError(e);
    }
  };
  const pdf = isPDF(it);
  const zoomLabel = expanded ? t("lib.collapse") : t("lib.expand");
  return (
    <aside className="libdetail" aria-label={it.title || it.name}>
      <div className="libdh">
        <DocumentIcon it={it}/>
        <div className="g">
          <b title={it.title || it.name}>{it.title || it.name}</b>
          <span>{fmtSize(it.size)} · {sourceLine(it, agentName)} · {listTime(it.updated)}</span>
        </div>
        <AttachMenu it={it}/>
        <a className="ix" href={libRawURL(team, it.id)} download={it.name} aria-label={t("files.download")} title={t("files.download")}>
          <Download size={16}/>
        </a>
        <button type="button" className="ix libzoom" onClick={() => expand(!expanded)} title={zoomLabel} aria-label={zoomLabel}>
          {expanded ? <Minimize2 size={15}/> : <Maximize2 size={15}/>}
        </button>
        {closeButton}
      </div>
      <div className="libtabs libdtabs">
        <button type="button" aria-current={tab === "preview"} onClick={() => setTab("preview")}>{t("fx.rendered")}</button>
        {(isMarkdown(it) || isHTML(it) || (isSheet(it) && isPlain(it)) || (pdf && it.text)) && <button type="button" aria-current={tab === "source"} onClick={() => setTab("source")}>
          {pdf ? t("lib.plainText") : t("fx.source")}
        </button>}
        <button type="button" aria-current={tab === "info"} onClick={() => setTab("info")}>{t("lib.details")}</button>
        {data.versions.length > 0 && <button type="button" aria-current={tab === "history"} onClick={() => setTab("history")}>
          {t("lib.versions", { n: data.versions.length })}
        </button>}
      </div>
      {tab === "preview" || tab === "source" ? (
        <ItemPreview key={it.sha256} team={team} it={it} rendered={tab === "preview"}/>
      ) : tab === "history" ? (
        <div className="libdscroll">
          <Versions team={team} it={it} versions={data.versions} onRestored={item => { changed(item); setTab("preview"); }}/>
        </div>
      ) : (
        <div className="libdscroll">
          <Edits team={team} it={it} onSaved={changed}/>
          {it.summary && (
            <div className="libsum">
              <div className="lnsec">
                <Sparkles size={12} />
                {t("lsum.title")}
              </div>
              <p>{it.summary}</p>
              {!!it.keywords?.length && (
                <div className="libkw">
                  {it.keywords.map((k) => (
                    <span key={k} className="pill sm">
                      {k}
                    </span>
                  ))}
                </div>
              )}
            </div>
          )}
          <dl className="libmeta">
            <dt>{t("lib.meta.source")}</dt>
            <dd>{sourceLine(it, agentName)}</dd>
            {it.session && sessions[it.session] && (
              <>
                <dt>{t("lib.meta.conversation")}</dt>
                <dd>
                  <button className="linkbtn" type="button" onClick={() => it.session && openSession(it.session)}>
                    {t("lib.openConversation")}
                  </button>
                </dd>
              </>
            )}
            <WorkspaceLink team={team} it={it} tick={tick} agentName={agentName} onChanged={() => changed()} />
            {it.note && (
              <>
                <dt>{it.source === "generated" ? t("lib.meta.prompt") : t("lib.meta.note")}</dt>
                <dd className="note">{it.note}</dd>
              </>
            )}
            <dt>{t("lib.meta.file")}</dt>
            <dd className="mono small">{it.name}</dd>
            <dt>{t("lib.meta.added")}</dt>
            <dd>{new Date(it.created).toLocaleString(uiLocale())}</dd>
            {it.updated !== it.created && (
              <>
                <dt>{t("lib.meta.updated")}</dt>
                <dd>{new Date(it.updated).toLocaleString(uiLocale())}</dd>
              </>
            )}
            <dt>{t("lib.meta.search")}</dt>
            <dd>{it.text ? t("lib.textYes") : t("lib.textNo")}</dd>
          </dl>
          <div className="libdanger">
            <button className="btn dng sm" type="button" onClick={() => void remove()}>
              <Trash2 size={16} />
              {t("lib.delete")}
            </button>
          </div>
        </div>
      )}
    </aside>
  );
}

/** Where a published document came from: the agent's workspace file, the
 *  message it was published from, and how the two stand now (同步 / 取回). */
function WorkspaceLink({ team, it, tick, agentName, onChanged }: { team: string; it: LibItem; tick: number; agentName: (id?: string) => string; onChanged: () => void }) {
  const [l, setL] = useState<LibLink | null>(null);
  const sessions = useStore(s => s.sessions);
  const [busy, setBusy] = useState(false);
  useEffect(() => {
    let live = true;
    API.libraryLink(team, it.id).then(
      (r) => live && setL(r.link),
      () => live && setL(null),
    );
    return () => void (live = false);
  }, [team, it.id, it.sha256, tick]);
  if (!l) return null;
  const act = async (f: () => Promise<unknown>) => {
    setBusy(true);
    try {
      await f();
    } finally {
      setBusy(false);
      onChanged();
    }
  };
  const unlink = async () => {
    if (!(await confirmDialog({ text: t("lib.unlinkQ"), ok: t("lib.unlink") }))) return;
    await act(() => API.unlinkLibrary(team, it.id).catch((e) => toastError(e)));
  };
  const jump = () => {
    if (!l.session) return;
    if (l.seq) setState({ jump: { session: l.session, seq: l.seq } });
    openSession(l.session);
  };
  const st = l.state;
  return (
    <>
      <dt>{t("lib.meta.workspace")}</dt>
      <dd className="liblink">
        <span className="mono small">{t("lib.linkFrom", { agent: agentName(l.agent), path: l.path })}</span>
        {st && (
          <span className={"pubst small pub-" + st}>
            {t(`pub.hint.${st}` as Key)}
          </span>
        )}
        <span className="liblinkacts">
          {(st === "file" || st === "both") && (
            <button className="btn sm" type="button" disabled={busy} onClick={() => void act(() => syncLink(team, l))}>
              <ArrowUpFromLine size={16} />
              {t("pub.sync")}
            </button>
          )}
          {(st === "doc" || st === "both") && (
            <button className="btn sm" type="button" disabled={busy} onClick={() => void act(() => pullLink(team, l, it.title || it.name))}>
              <ArrowDownToLine size={16} />
              {t("pub.pull")}
            </button>
          )}
          {l.session && sessions[l.session] && (!!l.seq || l.session !== it.session) && (
            <button className="linkbtn" type="button" onClick={jump}>
              {l.seq ? t("lib.atMessage") : t("lib.openConversation")}
            </button>
          )}
          <button className="linkbtn muted" type="button" disabled={busy} onClick={() => void unlink()}>
            {t("lib.unlink")}
          </button>
        </span>
      </dd>
    </>
  );
}

function TablePreview({ text, name }: { text: string; name: string }) {
  const { rows, clipped } = useMemo(() => previewTable(text, /\.tsv$/i.test(name) ? "\t" : ","), [text, name]);
  return <div className="libpv">
    {clipped && <div className="libpvbar small muted">{t("lib.previewLimit")}</div>}
    <table className="libsheet" aria-label={name}>
      <thead><tr>{rows[0]?.map((field, i) => <th key={i}>{field}</th>)}</tr></thead>
      <tbody>{rows.slice(1).map((row, i) => <tr key={i}>{row.map((value, j) => <td key={j}>{value}</td>)}</tr>)}</tbody>
    </table>
  </div>;
}

function ItemPreview({ team, it, rendered }: { team: string; it: LibItem; rendered: boolean }) {
  const src = useLibRawURL(team, it.id);
  const [text, setText] = useState<string | null>(null);
  const [extracted, setExtracted] = useState<string | null>(null);
  const pdf = isPDF(it) && rendered;
  const plain = isPlain(it) || isMarkdown(it) || isHTML(it);
  const media = isImage(it) || isVideo(it);
  const hasText = !!it.text;
  useEffect(() => {
    if (media || pdf) return;
    if (plain) {
      libRawText(team, it.id)
        .then(setText)
        .catch(() => setText(""));
    } else if (hasText) {
      API.libraryText(team, it.id)
        .then((r) => setExtracted(r.text))
        .catch(() => setExtracted(""));
    }
  }, [team, it.id, it.sha256, media, pdf, plain, hasText]);

  if (pdf) return <PdfReader src={src}/>;

  if (isImage(it)) return <div className="libpv img">{src && <img src={src} alt={it.note || it.name} />}</div>;
  if (isVideo(it)) return <div className="libpv img">{src && <video src={src} controls preload="metadata" playsInline />}</div>;
  if (plain) {
    if (text === null) return <div className="libpv msg small muted">{t("common.loading")}</div>;
    if (!text.trim()) return <div className="libpv msg small muted">{t("files.emptyFile")}</div>;
    if (isSheet(it) && rendered) return <TablePreview text={text} name={it.name}/>;
    const md = isMarkdown(it);
    const html = isHTML(it);
    return (
      <div className="libpv">
        {md && rendered ? (
          <div className="fxmd mt libmd">
            <Markdown text={text} />
          </div>
        ) : html && rendered ? (
          // a static picture of the page: no scripts, its own origin
          <iframe className="libhtml" sandbox="" srcDoc={text} title={it.name} />
        ) : (
          <Code text={text} path={it.name} />
        )}
      </div>
    );
  }
  if (extracted === null && it.text) return <div className="libpv msg small muted">{t("common.loading")}</div>;
  if (extracted)
    return (
      <div className="libpv">
        <div className="libpvbar small muted">{t("lib.extracted")}</div>
        <div className="libtext">{extracted}</div>
      </div>
    );
  return (
    <div className="libpv msg">
      <span className="small muted">{t("lib.noPreview")}</span>
      <a className="btn sm" href={libRawURL(team, it.id)} download={it.name}>
        <Download size={16} />
        {t("files.download")}
      </a>
    </div>
  );
}

function Edits({ team, it, onSaved }: { team: string; it: LibItem; onSaved: (it: LibItem) => void }) {
  const [title, setTitle] = useState(it.title ?? "");
  const [tag, setTag] = useState("");
  useEffect(() => setTitle(it.title ?? ""), [it.title]);
  const patch = async (b: { title?: string; tags?: string[]; private?: boolean }) => {
    try {
      onSaved(await API.patchLibrary(team, it.id, b));
    } catch (e) {
      toastError(e);
    }
  };
  const tags = it.tags ?? [];
  const addTag = () => {
    const v = tag.trim().replace(/,/g, " ");
    setTag("");
    if (v && !tags.includes(v)) void patch({ tags: [...tags, v] });
  };
  return (
    <div className="libedit">
      <label className="lbl">
        {t("lib.meta.title")}
        <input
          className="fi sm"
          value={title}
          placeholder={it.name}
          onChange={(e) => setTitle(e.target.value)}
          onBlur={() => title !== (it.title ?? "") && void patch({ title })}
          onKeyDown={(e) => !isComposing(e) && e.key === "Enter" && (e.target as HTMLInputElement).blur()}
        />
      </label>
      <div className="lbl">
        {t("lib.tags")}
        <div className="libtagedit">
          {tags.map((x) => (
            <span key={x} className="libtag on" title={x}>
              <span className="tagl">{x}</span>
              <button type="button" aria-label={t("lib.removeTag", { tag: x })} onClick={() => void patch({ tags: tags.filter((y) => y !== x) })}>
                <X size={10} />
              </button>
            </span>
          ))}
          <input
            value={tag}
            placeholder={t("lib.addTag")}
            onChange={(e) => setTag(e.target.value)}
            onKeyDown={(e) => {
              if (isComposing(e)) return;
              if (e.key === "Enter" || e.key === ",") {
                e.preventDefault();
                addTag();
              }
            }}
            onBlur={addTag}
          />
        </div>
      </div>
      {it.agent && (
        <label className="libpriv">
          <input type="checkbox" checked={!!it.private} onChange={(e) => void patch({ private: e.target.checked })} />
          <span>
            <b>{t("lib.private")}</b>
            <span className="small muted">{t("lib.privateDesc")}</span>
          </span>
        </label>
      )}
    </div>
  );
}

function Versions({ team, it, versions, onRestored }: { team: string; it: LibItem; versions: LibVersion[]; onRestored: (it: LibItem) => void }) {
  const agentName = useAgentName();
  const restore = async (v: LibVersion) => {
    if (!(await confirmDialog({ text: t("lib.restoreConfirm", { when: new Date(v.at).toLocaleString(uiLocale()) }), ok: t("lib.restore") }))) return;
    try {
      onRestored(await API.restoreLibrary(team, it.id, v.id));
      toast(t("lib.restored"));
    } catch (e) {
      toastError(e);
    }
  };
  return (
    <div className="libvers">
      {versions.map((v) => (
        <div key={v.id} className="libver">
          <span className="g">
            <b>{new Date(v.at).toLocaleString(uiLocale())}</b>
            <span>
              {v.agent ? agentName(v.agent) : v.source === "person" || v.source === "upload" ? t("lib.src.person") : ""} · {fmtSize(v.size)}
            </span>
          </span>
          <a className="ix" href={libRawURL(team, it.id, v.id)} download={it.name} aria-label={t("files.download")} title={t("files.download")}>
            <Download size={16} />
          </a>
          <button className="ix" type="button" aria-label={t("lib.restore")} title={t("lib.restore")} onClick={() => void restore(v)}>
            <RotateCcw size={16} />
          </button>
        </div>
      ))}
    </div>
  );
}

// ---------------------------------------------------------------- panel tab

/** The right panel's 文档库 tab: find a document and drag it (or click +)
 *  into the conversation. */
export function LibraryTab() {
  const team = useStore((s) => s.team);
  const [f, setF] = useState<Filter>({ q: "", folder: "", source: "", tag: "" });
  const { items, err, reload } = useLibrary(team, f);
  const target = useTarget();
  const agentName = useAgentName();
  return (
    <div className="libtab">
      <div className="libtabbar">
        <FilterSearch className="search" value={f.q} onChange={(q) => setF({ ...f, q })} label={t("lib.search")} />
        <button className="ix" type="button" title={t("lib.openPage")} aria-label={t("lib.openPage")} onClick={() => openLibrary()}>
          <ExternalLink size={16} />
        </button>
      </div>
      <FolderTabs filter={f} choose={folder => setF({ ...f, folder })}/>
      <div className="libtabl">
        {err ? (
          <p className="small libmsg" role="alert">{err} <button type="button" className="btn sm" onClick={reload}>{t("common.retry")}</button></p>
        ) : items === null ? (
          <Skeleton kind="rows" />
        ) : items.length === 0 ? (
          <p className="small muted libmsg">
            {f.q || f.folder ? <>{t("lib.noMatch")} <button className="btn sm" type="button" onClick={() => setF({ ...f, q: "", folder: "" })}>{t("memp.clearFilters")}</button></> : t("lib.tabEmpty")}
          </p>
        ) : (
          items.slice(0, 100).map((it) => (
            <div key={it.id} className="libtrow" draggable onDragStart={(e) => onDragStart(e, it)} title={t("lib.dragHint")}>
              <DocumentIcon it={it} size={26}/>
              <button type="button" className="g" onClick={() => openLibrary(it.id)}>
                <b>{it.title || it.name}</b>
                {it.snippet ? <Snippet text={it.snippet} /> : <span>{sourceLine(it, agentName) + " · " + listTime(it.updated)}</span>}
              </button>
              <button
                className="ix"
                type="button"
                disabled={!target}
                aria-label={t("lib.attach")}
                title={target ? t("lib.useIn", { agent: target.agent.name }) : t("lib.useNoTarget")}
                onClick={() => target && attachTo(target, it)}
              >
                <Paperclip size={16} />
              </button>
            </div>
          ))
        )}
      </div>
    </div>
  );
}

/** 自动摘要: a cheap model writes a summary and keywords for each document,
 *  so the search box finds documents by what they are about. Off by
 *  default: it sends every document's text to the model's provider. */
function SummariesSwitch() {
  const m = useMenu();
  const [on, setOn] = useState<boolean | null>(null);
  const [busy, setBusy] = useState(false);
  const models = useStore((s) => s.models);
  // the model summaries go to (设置 › 模型 › 后台任务用的模型 › 摘要)
  const [using, setUsing] = useState<string | null>(null);
  useEffect(() => {
    if (m.open) API.routes().then((r) => setUsing(r.inUse?.summarize ?? ""), () => setUsing(null));
  }, [m.open]);
  useEffect(() => {
    API.librarySettings().then(
      (x) => setOn(x.summaries),
      () => setOn(null),
    );
  }, []);
  if (on === null) return null;
  const set = async (v: boolean) => {
    setBusy(true);
    try {
      const x = await API.setLibrarySettings({ summaries: v });
      setOn(x.summaries);
      toast(x.summaries ? t("lsum.onToast") : t("lsum.offToast"));
    } catch (e) {
      toastError(e);
    } finally {
      setBusy(false);
    }
  };
  return (
    <>
      <button title={t("lsum.title2")} aria-label={on ? t("lsum.btnOn") : t("lsum.btnOff")} className={"libsummaries" + (on ? " lsumon" : "")} type="button" ref={m.ref} onClick={m.toggle} aria-haspopup="dialog" aria-expanded={m.open}>
        <Sparkles size={15} />
        <span>{on ? t("lsum.btnOn") : t("lsum.btnOff")}</span>
      </button>
      <Popover anchor={m.anchor} open={m.open} onClose={m.close} align="end" width={320}>
        <div className="lsumpop">
          <label className="lsumrow">
            <span className="g">
              <b>{t("lsum.title2")}</b>
              <span>{t("lsum.desc")}</span>
            </span>
            <button className="tg" type="button" role="switch" aria-checked={on} disabled={busy} aria-label={t("lsum.title2")} onClick={() => void set(!on)} />
          </label>
          {using !== null && (
            <p className={"small lsumuse" + (using ? "" : " amber-t")}>
              {using ? t("lsum.using", { model: (() => { const r = parseRef(using); return r ? modelLabel(models, r) : using; })() }) : t("lsum.noModel")}{" "}
              <button type="button" className="linkbtn" onClick={() => { m.close(); setState({ view: "settings", settings: "models", modelsTab: "routing" }); }}>
                {t("lsum.change")}
              </button>
            </p>
          )}
          <p className="small lsumnote">{t("lsum.privacy")}</p>
        </div>
      </Popover>
    </>
  );
}

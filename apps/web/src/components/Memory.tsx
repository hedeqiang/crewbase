import "../styles/22c-memory-profile.css";
import "../styles/25-autonomy.css";
import { useEffect, useMemo, useRef, useState, type KeyboardEvent, type ReactNode } from "react";
import { Brain, CheckCircle2, ChevronDown, ChevronRight, ChevronsDownUp, ChevronsUpDown, ClipboardList, Cpu, FileText, Flag, Layers, MessageSquare, Pencil, RefreshCw, Search, SlidersHorizontal, Sparkles, StickyNote, Trash2, Users, X, Zap } from "lucide-react";
import { PanelLabel } from "./PanelLabel";
import { API, MemAPI, desktop, type AgentView, type HybridMemoryHit, type LibItem, type MemEntry, type MemList, type SemanticInfo, type SemanticTestResult } from "../api";
import { ago } from "../format";
import { t, type Key, uiLocale } from "../i18n";
import { isComposing } from "../ime";
import { openDesk, openLibrary, openSession, setState, toast, toastError, useStore } from "../store";
import { confirmDialog } from "./Confirm";
import { Avatar } from "./Avatar";
import { EmptyState } from "./EmptyState";
import { ListToggle } from "./Header";
import { Popover, useMenu } from "./Popover";
import { Skeleton } from "./Skeleton";
import { usePersonalSummary } from "./usePersonalSummary";
import { PersonalMemory } from "./PersonalMemory";
import { errMsg } from "../lib/errors";

// 记忆: what agents know across conversations, in one place — every
// agent's long-term memory (MEMORY.md), team memory (TEAM.md), working
// memory (task progress, reference notes) and the documents agents saved to
// the 文档库. Search, filter, edit in place, delete, and 「这条不对」.

/** A row: an entry of the memory API, or a document an agent saved. */
type Row = MemEntry | (Omit<MemEntry, "kind"> & { kind: "doc"; doc: LibItem });
type KindFilter = "all" | "memory" | "team" | "working" | "doc";
type Range = "all" | "1" | "7" | "30";
type MemScope = { kind: "all" } | { kind: "team" } | { kind: "agent"; id: string };

const KIND_ICON: Record<Row["kind"], ReactNode> = {
  memory: <Brain size={14} />,
  team: <Users size={14} />,
  task: <ClipboardList size={14} />,
  note: <StickyNote size={14} />,
  doc: <FileText size={14} />,
};
const TAB_ICON: Record<KindFilter, ReactNode> = {
  all: <Layers size={14} />,
  memory: <Brain size={14} />,
  team: <Users size={14} />,
  working: <ClipboardList size={14} />,
  doc: <FileText size={14} />,
};
const KIND_LABEL: Record<Row["kind"], Key> = { memory: "memp.k.memory", team: "memp.k.team", task: "memp.k.task", note: "memp.k.note", doc: "memp.k.doc" };

const group = (k: Row["kind"]): KindFilter => (k === "task" || k === "note" ? "working" : k);

/** the agent the page opens on (the agent panel's 查看全部) */
let preset = "";
export function openMemory(agent?: string) {
  preset = agent ?? "";
  openDesk("memory");
}

/** when an entry was saved: a day, or an exact time */
function savedAt(s?: string): Date | null {
  if (!s) return null;
  const d = /^\d{4}-\d{2}-\d{2}$/.test(s) ? new Date(s + "T00:00:00") : new Date(s);
  return isNaN(d.getTime()) ? null : d;
}
/** "25 分钟前" (ago() alone says "25 分钟") */
const agoLabel = (iso: string) => {
  const a = ago(iso);
  return a === t("time.justNow") ? a : t("memp.ago", { when: a });
};
function whenLabel(s?: string): string {
  const d = savedAt(s);
  if (!d) return "";
  if (s && s.length > 10) return agoLabel(s);
  const today = new Date();
  today.setHours(0, 0, 0, 0);
  const days = Math.round((today.getTime() - d.getTime()) / 86400000);
  if (days <= 0) return t("memp.today");
  if (days === 1) return t("memp.yesterday");
  return t("memp.daysAgo", { n: days });
}

/** text with the search term marked */
function Hl({ text, q }: { text: string; q: string }) {
  const term = q.trim();
  if (!term) return <>{text}</>;
  const parts: ReactNode[] = [];
  const low = text.toLowerCase();
  const tl = term.toLowerCase();
  let i = 0;
  for (let j = low.indexOf(tl); j >= 0 && parts.length < 40; j = low.indexOf(tl, i)) {
    if (j > i) parts.push(text.slice(i, j));
    parts.push(<mark key={j}>{text.slice(j, j + term.length)}</mark>);
    i = j + term.length;
  }
  parts.push(text.slice(i));
  return <>{parts}</>;
}

const matches = (r: Row, q: string) => {
  const s = q.trim().toLowerCase();
  if (!s) return true;
  return [r.text, r.section, r.name, r.by].some((x) => x && x.toLowerCase().includes(s));
};

/** a progress file's first lines without Markdown marks (and its title line) */
const plain = (s: string) =>
  s
    .replace(/^#\s*\S+\s*/, "")
    .replace(/(^|\s)#{1,6}\s/g, "$1")
    .replace(/(^|\s)[-*]\s/g, "$1")
    .replace(/\s+/g, " ")
    .trim();

/** The 记忆 page of the 工作台 — two-column index + memory stream layout. */
export function MemoryPage() {
  const target = useStore((s) => s.memoryTarget);
  const [personal, setPersonal] = useState(() => !!target || !preset);
  const listOpen = useStore((s) => s.listOpen);
  const tabs = (
    <div className="pm-tabs" role="group" aria-label={t("memp.title")}>
      <button type="button" aria-pressed={personal} onClick={() => setPersonal(true)}>{t("pm.personal")}</button>
      <button type="button" aria-pressed={!personal} onClick={() => setPersonal(false)}>{t("pm.workspace")}</button>
    </div>
  );
  if (!personal) return <WorkspaceMemory tabs={tabs} />;
  return (
    <div className="center memshell">
      <div className={"chead memhead" + (desktop() ? "" : " web")}>
        {(!listOpen || !desktop()) && <ListToggle />}
        <span className="who"><Brain size={16} /><span className="nm">{t("memp.title")}</span></span>
      </div>
      <div className="memmain">
        <div className="memp-inner">
          {tabs}
          <PersonalMemory />
        </div>
      </div>
    </div>
  );
}

function WorkspaceMemory({ tabs }: { tabs: ReactNode }) {
  const team = useStore((s) => s.team);
  const live = useStore((s) => s.agents);
  const listOpen = useStore((s) => s.listOpen);
  const memoryTick = useStore((s) => s.memoryTick);
  const desktopTier = useStore((s) => s.tier === "desktop");
  const [data, setData] = useState<MemList | null>(null);
  const [docs, setDocs] = useState<LibItem[]>([]);
  const [err, setErr] = useState("");
  const [q, setQ] = useState("");
  const [agentQ, setAgentQ] = useState("");
  const [searchMode, setSearchMode] = useState<"hybrid" | "semantic" | "lexical">("hybrid");
  const [kind, setKind] = useState<KindFilter>("all");
  const [scope, setScope] = useState<MemScope>(() => (preset ? { kind: "agent", id: preset } : { kind: "all" }));
  const [range, setRange] = useState<Range>("all");
  const [collapsed, setCollapsed] = useState<Record<string, boolean>>({});
  const [semInfo, setSemInfo] = useState<SemanticInfo | null>(null);
  const [semOpen, setSemOpen] = useState(false);
  const [semHits, setSemHits] = useState<{ hits: HybridMemoryHit[]; engineMode: string; model: string } | null>(null);
  const [semLoading, setSemLoading] = useState(false);
  const [semErr, setSemErr] = useState("");
  const picker = useMenu();
  const seq = useRef(0);
  useEffect(() => {
    preset = "";
  }, []);
  const load = () => {
    const n = ++seq.current;
    MemAPI.list().then(
      (r) => n === seq.current && (setData(r), setErr("")),
      (e) => n === seq.current && setErr(errMsg(e)),
    );
    API.library(team, { source: "agent", limit: 200 }).then(
      (r) => n === seq.current && setDocs(r.items ?? []),
      () => n === seq.current && setDocs([]),
    );
  };
  useEffect(load, [team, memoryTick]);

  useEffect(() => {
    let active = true;
    MemAPI.semantic()
      .then((r) => active && setSemInfo(r))
      .catch(() => {});
    return () => {
      active = false;
    };
  }, [memoryTick]);

  const activeAgent = scope.kind === "agent" ? scope.id : "";
  const serverSupportedKind = kind === "all" || kind === "memory";
  const useServerSearch = scope.kind !== "team" && q.trim().length >= 2 && (searchMode === "hybrid" || searchMode === "semantic") && serverSupportedKind;

  useEffect(() => {
    if (!useServerSearch) {
      setSemHits(null);
      setSemLoading(false);
      setSemErr("");
      return;
    }
    let cancelled = false;
    setSemLoading(true);
    setSemErr("");
    const timer = window.setTimeout(() => {
      const apiKind = kind === "memory" ? "memory" : undefined;
      MemAPI.search(q.trim(), { agent: activeAgent || undefined, kind: apiKind, mode: searchMode, limit: 40 })
        .then((r) => {
          if (cancelled) return;
          setSemHits({ hits: r.hits ?? [], engineMode: r.engineMode, model: r.model });
          setSemLoading(false);
        })
        .catch((e) => {
          if (cancelled) return;
          setSemErr(errMsg(e));
          setSemLoading(false);
        });
    }, 220);
    return () => {
      cancelled = true;
      window.clearTimeout(timer);
    };
  }, [q, searchMode, activeAgent, kind, useServerSearch, memoryTick]);

  const names = useMemo(() => {
    const m: Record<string, string> = {};
    for (const a of data?.agents ?? []) m[a.id] = a.name;
    return m;
  }, [data]);
  const teamName = useMemo(() => {
    const m: Record<string, string> = {};
    for (const x of data?.teams ?? []) m[x.id] = x.name;
    return m;
  }, [data]);

  const rows: Row[] = useMemo(() => {
    const out: Row[] = [...(data?.entries ?? [])];
    for (const d of docs) {
      if (!d.agent) continue;
      out.push({ kind: "doc", doc: d, agent: d.agent, team: d.team, text: d.title || d.name, name: d.name, saved: d.created, session: d.session });
    }
    return out;
  }, [data, docs]);

  const { agentCounts, teamCount } = useMemo(() => {
    const ac: Record<string, number> = {};
    let tc = 0;
    for (const r of rows) {
      if (r.kind === "team") tc++;
      else if (r.agent) ac[r.agent] = (ac[r.agent] ?? 0) + 1;
    }
    return { agentCounts: ac, teamCount: tc };
  }, [rows]);

  const sortedAgents = useMemo(() => {
    const list = [...(data?.agents ?? [])];
    // Include any agent ID referenced in rows/live preset even if not yet listed
    const seen = new Set(list.map((a) => a.id));
    if (scope.kind === "agent" && !seen.has(scope.id)) {
      list.push({ id: scope.id, name: live[scope.id]?.name || scope.id, team: live[scope.id]?.team || team });
    }
    return list.sort((a, b) => (agentCounts[b.id] ?? 0) - (agentCounts[a.id] ?? 0) || a.name.localeCompare(b.name));
  }, [data, agentCounts, scope, live, team]);

  const filteredAgents = useMemo(() => {
    const s = agentQ.trim().toLowerCase();
    if (!s) return sortedAgents;
    return sortedAgents.filter((a) => {
      const role = live[a.id]?.role ?? "";
      return a.name.toLowerCase().includes(s) || a.id.toLowerCase().includes(s) || role.toLowerCase().includes(s);
    });
  }, [sortedAgents, agentQ, live]);

  const selectScope = (next: MemScope) => {
    setScope(next);
    if (next.kind === "team") setKind("all");
    else if (next.kind === "agent" && kind === "team") setKind("all");
    picker.setOpen(false);
  };

  const scopeRows = useMemo(() => {
    if (scope.kind === "all") return rows;
    if (scope.kind === "team") return rows.filter((r) => r.kind === "team");
    return rows.filter((r) => r.kind !== "team" && r.agent === scope.id);
  }, [rows, scope]);

  const since = range === "all" ? 0 : Date.now() - Number(range) * 86400000;
  const filteredSemHits = semHits
    ? semHits.hits.filter((h) => {
        if (kind === "memory" && h.kind !== "memory") return false;
        if (since) {
          const d = savedAt(h.time);
          if (!d || d.getTime() < since - 86400000 * (h.time && h.time.length === 10 ? 1 : 0)) return false;
        }
        return true;
      })
    : [];
  const shown = useMemo(
    () =>
      scopeRows.filter((r) => {
        if (scope.kind !== "team" && kind !== "all" && group(r.kind) !== kind) return false;
        if (since) {
          const d = savedAt(r.saved);
          if (!d || d.getTime() < since - 86400000 * (r.saved && r.saved.length === 10 ? 1 : 0)) return false;
        }
        return matches(r, q);
      }),
    [scopeRows, scope.kind, kind, since, q],
  );

  const counts = useMemo(() => {
    const c: Record<KindFilter, number> = { all: 0, memory: 0, team: 0, working: 0, doc: 0 };
    for (const r of scopeRows) {
      c.all++;
      c[group(r.kind)]++;
    }
    return c;
  }, [scopeRows]);

  // grouped by who knows it: each agent, then each team
  const groups = useMemo(() => {
    const m = new Map<string, Row[]>();
    for (const r of shown) {
      const key = r.kind === "team" ? "t:" + (r.team ?? "") : "a:" + (r.agent ?? "");
      if (!m.has(key)) m.set(key, []);
      m.get(key)!.push(r);
    }
    const order = (k: string) => (k.startsWith("a:") ? 0 : 1);
    return [...m.entries()].sort((a, b) => order(a[0]) - order(b[0]) || b[1].length - a[1].length);
  }, [shown]);

  const allFolded = groups.length > 1 && groups.every(([k]) => !!collapsed[k]);
  const toggleAllGroups = () => {
    if (allFolded) {
      setCollapsed({});
    } else {
      const next: Record<string, boolean> = {};
      for (const [k] of groups) next[k] = true;
      setCollapsed(next);
    }
  };

  const patch = (r: Row, next: Partial<MemEntry> | null) => {
    if (r.kind === "doc") return;
    setData((d) => {
      if (!d) return d;
      const entries = next === null ? d.entries.filter((x) => x !== r) : d.entries.map((x) => (x === r ? { ...x, ...next } : x));
      return { ...d, entries };
    });
  };

  const hasSubFilters = !!(q.trim() || range !== "all" || kind !== "all");
  const hasFilters = hasSubFilters || scope.kind !== "all";
  const resetFilters = () => {
    setQ("");
    setRange("all");
    setKind("all");
    if (!hasSubFilters) setScope({ kind: "all" });
  };

  const isNeural = semInfo?.status.mode === "neural";
  const semEnabled = semInfo?.config.enabled ?? true;
  const semPillLabel = !semInfo
    ? ""
    : !semEnabled
      ? t("memp.enginePillOff")
      : isNeural
        ? t("memp.enginePillNeural", { n: activeVectorCount(semInfo) })
        : t("memp.enginePillLocal", { n: activeVectorCount(semInfo) });

  const headerRight = semInfo ? (
    <button
      type="button"
      className={"sem-pill" + (semOpen ? " on" : "") + (!semEnabled ? " off" : isNeural ? " neural" : " local")}
      aria-expanded={semOpen}
      disabled={!desktopTier}
      title={t("memp.engineConfig")}
      onClick={() => desktopTier && setSemOpen((v) => !v)}
    >
      <span className="sem-dot" aria-hidden />
      {semInfo.status.reindexing ? <span className="spin sm" /> : <Sparkles size={12} />}
      <span className="sem-pill-txt">{semInfo.status.reindexing ? t("sem.reindexing") : semPillLabel}</span>
      {desktopTier && <SlidersHorizontal size={12} className="sem-pill-ic" />}
    </button>
  ) : null;

  const visibleKinds: KindFilter[] = scope.kind === "team" ? [] : scope.kind === "agent" ? ["all", "memory", "working", "doc"] : ["all", "memory", "team", "working", "doc"];
  const RANGES: { id: Range; label: Key }[] = [
    { id: "all", label: "memp.anyTime" },
    { id: "1", label: "memp.d1" },
    { id: "7", label: "memp.d7" },
    { id: "30", label: "memp.d30" },
  ];

  const showTeamNav = teamCount > 0 || (data?.teams?.length ?? 0) > 0;
  const showAgentSearch = sortedAgents.length > 4;
  const focusedLive = scope.kind === "agent" ? live[scope.id] : undefined;
  const focusedName = scope.kind === "agent" ? names[scope.id] || focusedLive?.name || scope.id : scope.kind === "team" ? t("memp.teamScope") : t("memp.allMemories");

  const renderScopeNav = () => (
    <>
      <div className="memnav-top">
        <button type="button" className="memnav-item" aria-current={scope.kind === "all"} onClick={() => selectScope({ kind: "all" })}>
          <span className="memnav-ico all" aria-hidden>
            <Layers size={14} />
          </span>
          <span className="memnav-nm">{t("memp.allMemories")}</span>
          <span className={"memnav-cnt" + (rows.length === 0 ? " zero" : "")}>{rows.length}</span>
        </button>
        {showTeamNav && (
          <button type="button" className="memnav-item" aria-current={scope.kind === "team"} onClick={() => selectScope({ kind: "team" })}>
            <span className="memnav-ico team" aria-hidden>
              <Users size={14} />
            </span>
            <span className="memnav-nm">{t("memp.teamScope")}</span>
            <span className={"memnav-cnt" + (teamCount === 0 ? " zero" : "")}>{teamCount}</span>
          </button>
        )}
      </div>

      {sortedAgents.length > 0 && (
        <>
          <div className="memnav-sec">
            <span>{t("memp.agentsSection")}</span>
            <span className="memnav-seccnt">{sortedAgents.length}</span>
          </div>
          {showAgentSearch && (
            <label className="memnav-search">
              <Search size={13} aria-hidden />
              <input
                type="search"
                value={agentQ}
                placeholder={t("memp.filterAgentsPh")}
                aria-label={t("memp.filterAgentsPh")}
                onChange={(e) => setAgentQ(e.target.value)}
              />
              {agentQ && (
                <button type="button" className="ix" aria-label={t("memp.clear")} onClick={() => setAgentQ("")}>
                  <X size={12} />
                </button>
              )}
            </label>
          )}
          <div className="memnav-list inpop">
            {filteredAgents.length === 0 ? (
              <div className="memnav-empty small muted">{t("memp.noAgentsMatch")}</div>
            ) : (
              filteredAgents.map((a) => {
                const liveAgent = live[a.id];
                const cnt = agentCounts[a.id] ?? 0;
                const active = scope.kind === "agent" && scope.id === a.id;
                return (
                  <button
                    key={a.id}
                    type="button"
                    className={"memnav-item" + (cnt === 0 ? " zero" : "")}
                    aria-current={active}
                    title={liveAgent?.role ? `${a.name} · ${liveAgent.role}` : a.name}
                    onClick={() => selectScope({ kind: "agent", id: a.id })}
                  >
                    {liveAgent ? (
                      <Avatar agent={liveAgent} size={20} />
                    ) : (
                      <span className="memnav-ico" aria-hidden>
                        <Brain size={12} />
                      </span>
                    )}
                    <span className="memnav-nm">{a.name}</span>
                    <span className={"memnav-cnt" + (cnt === 0 ? " zero" : "")}>{cnt}</span>
                  </button>
                );
              })
            )}
          </div>
        </>
      )}
    </>
  );

  return (
    <div className="center memshell">
      <div className={"chead memhead" + (desktop() ? "" : " web")}>
        {(!listOpen || !desktop()) && <ListToggle />}
        <span className="who">
          <Brain size={16} />
          <span className="nm">{t("memp.title")}</span>
          <span className="role">{t("memp.sub")}</span>
        </span>
        <span className="tr">{headerRight}</span>
      </div>

      <div className="memmain">
        <div className="memp-inner">
          {tabs}
          {semOpen && semInfo && desktopTier && (
            <SemanticEngineDrawer info={semInfo} onChange={setSemInfo} onClose={() => setSemOpen(false)} />
          )}

          <div className="memp-top">
            <div className="memp-searchrow">
              <div className="memp-scopepick">
                <button
                  ref={picker.ref}
                  type="button"
                  className={"memp-mpick" + (scope.kind !== "all" ? " on" : "")}
                  aria-expanded={picker.open}
                  aria-haspopup="menu"
                  title={t("memp.fAgent")}
                  onClick={picker.toggle}
                >
                  {scope.kind === "agent" ? (
                    focusedLive ? <Avatar agent={focusedLive} size={18} /> : <Brain size={14} />
                  ) : scope.kind === "team" ? (
                    <Users size={14} />
                  ) : (
                    <Layers size={14} />
                  )}
                  <span className="memp-mpick-nm">{focusedName}</span>
                  <span className="memp-mpick-cnt">{scopeRows.length}</span>
                  <ChevronDown size={13} className="muted" />
                </button>
                {scope.kind !== "all" && (
                  <button
                    type="button"
                    className="memp-mpick-x"
                    aria-label={t("memp.backAll")}
                    title={t("memp.backAll")}
                    onClick={() => selectScope({ kind: "all" })}
                  >
                    <X size={12} />
                  </button>
                )}
                <Popover anchor={picker.anchor} open={picker.open} onClose={picker.close} className="mempop" width={276}>
                  <nav className="mempop-nav" aria-label={t("memp.navTitle")}>
                    {renderScopeNav()}
                  </nav>
                </Popover>
              </div>

              <div className="memp-searchbar">
                <label className="memp-search">
                  <Search size={15} aria-hidden />
                  <input type="search" value={q} placeholder={t("memp.searchPh")} aria-label={t("memp.searchPh")} onChange={(e) => setQ(e.target.value)} />
                  {q && (
                    <button type="button" className="ix" aria-label={t("memp.clear")} onClick={() => setQ("")}>
                      <X size={13} />
                    </button>
                  )}
                </label>
                {scope.kind !== "team" && (
                  <>
                    <span className="memp-sep" aria-hidden />
                    <div className="memp-modes" role="radiogroup" aria-label={t("sem.modeLabel")}>
                      {(["hybrid", "semantic", "lexical"] as const).map((m) => (
                        <button key={m} type="button" role="radio" className={"memp-mbtn" + (searchMode === m ? " on" : "")} aria-checked={searchMode === m} onClick={() => setSearchMode(m)}>
                          {t(`sem.match.${m}` as Key)}
                        </button>
                      ))}
                    </div>
                  </>
                )}
              </div>
            </div>

            <div className="memp-bar">
              {visibleKinds.length > 0 && (
                <div className="memp-kinds" role="tablist" aria-label={t("memp.fKind")}>
                  {visibleKinds.map((k) => (
                    <button key={k} type="button" role="tab" aria-selected={kind === k} className="memp-kind" data-kind={k} onClick={() => setKind(k)}>
                      <span className="memp-kico" aria-hidden>
                        {TAB_ICON[k]}
                      </span>
                      <span className="memp-klbl">{k === "all" ? t("memp.kAll") : t(`memp.g.${k}` as Key)}</span>
                      <span className="n">{counts[k]}</span>
                    </button>
                  ))}
                </div>
              )}
              <div className="memp-range" role="radiogroup" aria-label={t("memp.fDate")}>
                {RANGES.map((rg) => (
                  <button key={rg.id} type="button" role="radio" className={"memp-rbtn" + (range === rg.id ? " on" : "")} aria-checked={range === rg.id} onClick={() => setRange(rg.id)}>
                    {t(rg.label)}
                  </button>
                ))}
              </div>
            </div>
          </div>

          {scope.kind !== "all" && (
            <div className="memp-scope">
              {scope.kind === "agent" ? (
                focusedLive ? (
                  <Avatar agent={focusedLive} size={28} />
                ) : (
                  <span className="memp-sico">
                    <Brain size={15} />
                  </span>
                )
              ) : (
                <span className="memp-sico team">
                  <Users size={15} />
                </span>
              )}
              <div className="memp-smeta">
                <div className="memp-stitle">
                  <b>{focusedName}</b>
                  <span className="memp-gn">{t("memp.n", { n: scopeRows.length })}</span>
                </div>
                {scope.kind === "agent" && focusedLive?.role && <span className="small muted">{focusedLive.role}</span>}
              </div>
              <button type="button" className="memp-sback" onClick={() => selectScope({ kind: "all" })}>
                <span>{t("memp.backAll")}</span>
                <X size={13} />
              </button>
            </div>
          )}

            {useServerSearch ? (
              <div className="sem-hits">
                {semLoading && <Skeleton kind="rows" />}
                {!semLoading && semErr && <EmptyState compact icon={<Sparkles size={18} />} title={t("sem.searchFailed")} desc={semErr} />}
                {!semLoading && !semErr && semHits && filteredSemHits.length === 0 && (
                  <EmptyState
                    compact
                    icon={<Search size={18} />}
                    title={t("memp.noMatch")}
                    desc={t("memp.noMatchDesc")}
                    action={
                      hasFilters ? (
                        <button className="btn sm" type="button" onClick={resetFilters}>
                          {t("memp.clearFilters")}
                        </button>
                      ) : undefined
                    }
                  />
                )}
                {!semLoading && !semErr && semHits && filteredSemHits.length > 0 && (
                  <>
                    <div className="sem-hits-h">
                      <span>{t("sem.hitsCount", { n: filteredSemHits.length })}</span>
                      <span className="mono">{semHits.model}</span>
                    </div>
                    <div className="memp-list">
                      {filteredSemHits.map((h, i) => {
                        const scorePct = Math.round(Math.min(1, Math.max(0, h.score)) * 100);
                        const agName = h.agent ? names[h.agent] || live[h.agent]?.name || h.agent : "";
                        const modeKey = (h.matchMode === "hybrid" || h.matchMode === "semantic" || h.matchMode === "lexical" ? `sem.match.${h.matchMode}` : "sem.match.hybrid") as Key;
                        return (
                          <div key={`${h.kind}-${h.session ?? h.agent ?? ""}-${h.seq}-${i}`} className="sem-hit" data-kind={h.kind === "message" ? "doc" : "memory"}>
                            <span className="memrow-ico" title={h.kind === "message" ? t("sem.hitMessage") : t("memp.k.memory")}>
                              {h.kind === "message" ? <MessageSquare size={14} /> : <Brain size={14} />}
                            </span>
                            <div className="sem-hit-main">
                              <div className="sem-hit-top">
                                <span className="sem-score">
                                  {scorePct}%
                                  <i className="sem-score-bar" aria-hidden>
                                    <b style={{ width: `${scorePct}%` }} />
                                  </i>
                                </span>
                                <span className={"sem-mode " + h.matchMode}>{t(modeKey)}</span>
                                <span className="sem-kind-lbl">{h.kind === "message" ? t("sem.hitMessage") : t("memp.k.memory")}</span>
                                {agName && <span className="small muted">· {agName}</span>}
                                {h.time && <span className="small muted">· {whenLabel(h.time)}</span>}
                              </div>
                              <div className="sem-hit-txt">
                                <Hl text={h.snippet || h.text} q={q} />
                              </div>
                              {h.session && (
                                <div className="sem-hit-meta">
                                  <button
                                    className="memrow-src"
                                    type="button"
                                    onClick={() => {
                                      openSession(h.session!);
                                      if (h.kind === "message" && h.seq > 0) setState({ jump: { session: h.session!, seq: h.seq } });
                                    }}
                                  >
                                    <MessageSquare size={11} />
                                    <span>{t("sem.jumpChat")}</span>
                                  </button>
                                </div>
                              )}
                            </div>
                          </div>
                        );
                      })}
                    </div>
                  </>
                )}
              </div>
            ) : (
              <>
                {!data && !err && <Skeleton kind="rows" />}
                {err && <EmptyState icon={<Brain size={18} />} title={t("memp.loadFailed")} desc={err} action={<button className="btn" type="button" onClick={load}>{t("common.retry")}</button>} />}
                {data && !hasFilters && rows.length === 0 && <MemoryEmptyGuide />}
                {data && scope.kind !== "all" && !hasSubFilters && scopeRows.length === 0 && (
                  <EmptyState
                    compact
                    icon={scope.kind === "team" ? <Users size={18} /> : <Brain size={18} />}
                    title={scope.kind === "team" ? t("memp.teamEmptyMain") : t("memp.agentEmptyMain")}
                    desc={scope.kind === "team" ? t("memp.emptyTeamDesc") : t("memp.agentEmptyMainDesc")}
                  />
                )}
                {data && hasSubFilters && shown.length === 0 && (
                  <EmptyState
                    compact
                    icon={<Search size={18} />}
                    title={t("memp.noMatch")}
                    desc={t("memp.noMatchDesc")}
                    action={
                      hasFilters ? (
                        <button className="btn sm" type="button" onClick={resetFilters}>
                          {t("memp.clearFilters")}
                        </button>
                      ) : undefined
                    }
                  />
                )}

                {scope.kind === "agent" && shown.length > 0 && (
                  <div className="memp-list memp-flat">
                    {shown.map((r, i) => (
                      <MemRow key={r.kind + (r.line ?? "") + (r.name ?? "") + (r.raw ?? r.text) + i} r={r} q={q} agentName={r.agent ? names[r.agent] || r.agent : ""} onPatch={(n) => patch(r, n)} />
                    ))}
                  </div>
                )}

                {scope.kind !== "agent" && shown.length > 0 && (
                  <>
                    {groups.length > 1 && (
                      <div className="memp-gtools">
                        <span className="small muted">{t("memp.groupsSummary", { groups: groups.length, n: shown.length })}</span>
                        <button type="button" className="memp-gtool" onClick={toggleAllGroups}>
                          {allFolded ? <ChevronsUpDown size={13} /> : <ChevronsDownUp size={13} />}
                          <span>{allFolded ? t("memp.expandAll") : t("memp.collapseAll")}</span>
                        </button>
                      </div>
                    )}
                    {groups.map(([key, list]) => {
                      const isTeam = key.startsWith("t:");
                      const id = key.slice(2);
                      const a: AgentView | undefined = isTeam ? undefined : live[id];
                      const isFolded = !!collapsed[key];
                      const hideHeader = scope.kind === "team" && groups.length === 1;
                      return (
                        <section className={"memp-group" + (hideHeader ? " flat" : "")} key={key}>
                          {!hideHeader && (
                            <div className="memp-gh">
                              <button
                                type="button"
                                className="memp-ghtog"
                                aria-expanded={!isFolded}
                                onClick={() => setCollapsed((c) => ({ ...c, [key]: !c[key] }))}
                              >
                                <span className="memp-gchev" aria-hidden>
                                  {isFolded ? <ChevronRight size={14} /> : <ChevronDown size={14} />}
                                </span>
                                {isTeam ? (
                                  <span className="memp-gico">
                                    <Users size={14} />
                                  </span>
                                ) : a ? (
                                  <Avatar agent={a} size={22} />
                                ) : (
                                  <span className="memp-gico">
                                    <Brain size={14} />
                                  </span>
                                )}
                                <b>{isTeam ? t("memp.teamOf", { name: teamName[id] || id }) : names[id] || id}</b>
                                <span className="memp-gn">{t("memp.n", { n: list.length })}</span>
                              </button>
                              <span className="memp-gline" aria-hidden />
                              {!isTeam && scope.kind === "all" && (
                                <button type="button" className="memp-gfocus" onClick={() => selectScope({ kind: "agent", id })}>
                                  {t("memp.focusAgent")}
                                </button>
                              )}
                            </div>
                          )}
                          {(!isFolded || hideHeader) && (
                            <div className="memp-list">
                              {list.map((r, i) => (
                                <MemRow key={r.kind + (r.line ?? "") + (r.name ?? "") + (r.raw ?? r.text) + i} r={r} q={q} agentName={r.agent ? names[r.agent] || r.agent : ""} onPatch={(n) => patch(r, n)} />
                              ))}
                            </div>
                          )}
                        </section>
                      );
                    })}
                  </>
                )}
              </>
            )}
        </div>
      </div>
    </div>
  );
}

/** Informative empty state explaining the three sources of memory. */
function MemoryEmptyGuide() {
  return (
    <div className="memp-empty">
      <div className="memp-empty-hero">
        <span className="memp-empty-ico" aria-hidden>
          <Brain size={22} />
        </span>
        <b>{t("memp.empty")}</b>
        <p className="small muted">{t("memp.emptyDesc")}</p>
      </div>
      <div className="memp-guide">
        <div className="memp-gcard" data-kind="memory">
          <span className="memrow-ico" aria-hidden>
            <Brain size={14} />
          </span>
          <b>{t("memp.g.memory")}</b>
          <p className="small muted">{t("memp.emptyMemoryDesc")}</p>
        </div>
        <div className="memp-gcard" data-kind="team">
          <span className="memrow-ico" aria-hidden>
            <Users size={14} />
          </span>
          <b>{t("memp.g.team")}</b>
          <p className="small muted">{t("memp.emptyTeamDesc")}</p>
        </div>
        <div className="memp-gcard" data-kind="working">
          <span className="memrow-ico" aria-hidden>
            <ClipboardList size={14} />
          </span>
          <b>{t("memp.g.working")}</b>
          <p className="small muted">{t("memp.emptyWorkingDesc")}</p>
        </div>
      </div>
    </div>
  );
}

// An older model's vectors cannot be searched with the current model.
function activeVectorCount(info: SemanticInfo) {
  return info.status.byModel[info.status.model] ?? 0;
}

function semanticSourceFields({ config, availableModels }: SemanticInfo) {
  const model = config.model ?? "";
  const known = !model || model === "local" || availableModels?.some((m) => m.ref === model);
  const choice = !config.endpoint && known ? model : "__custom__";
  return { choice, custom: choice === "local" ? "" : model };
}

/** Semantic Vector Engine configuration drawer, toggled from the header pill. */
function SemanticEngineDrawer({ info, onChange, onClose }: { info: SemanticInfo; onChange: (next: SemanticInfo) => void; onClose: () => void }) {
  const [enabled, setEnabled] = useState(info.config.enabled);
  const [autoIndex, setAutoIndex] = useState(info.config.autoIndex);
  const [sourceChoice, setSourceChoice] = useState(() => semanticSourceFields(info).choice);
  const [customModel, setCustomModel] = useState(() => semanticSourceFields(info).custom);
  const [endpoint, setEndpoint] = useState(info.config.endpoint ?? "");
  const [apiKey, setApiKey] = useState("");
  const [alpha, setAlpha] = useState(typeof info.config.alpha === "number" ? info.config.alpha : 0.5);
  const [busy, setBusy] = useState<"" | "save" | "test" | "reindex">("");
  const [testRes, setTestRes] = useState<SemanticTestResult | null>(null);
  const dirtyRef = useRef(false);

  const syncForm = (si: SemanticInfo) => {
    setEnabled(si.config.enabled);
    setAutoIndex(si.config.autoIndex);
    setAlpha(typeof si.config.alpha === "number" ? si.config.alpha : 0.5);
    setEndpoint(si.config.endpoint ?? "");
    const { choice, custom } = semanticSourceFields(si);
    setSourceChoice(choice);
    setCustomModel(custom);
  };

  useEffect(() => {
    if (!dirtyRef.current) syncForm(info);
  }, [info]);

  const isCustom = sourceChoice === "__custom__";
  const effectiveModel = isCustom ? customModel.trim() : sourceChoice;
  const effectiveEndpoint = isCustom ? endpoint.trim() : "";
  // Both save and probe must send empty strings when leaving a custom
  // endpoint or selecting auto. Omission means "keep the saved value".
  const source = {
    model: effectiveModel,
    endpoint: effectiveEndpoint,
    ...(isCustom && apiKey.trim() ? { apiKey: apiKey.trim() } : {}),
  };
  const neuralModels = (info.availableModels ?? []).filter((m) => m.ref !== "local");
  const isNeural = info.status.mode === "neural";
  const badgeLabel = isNeural
    ? t("sem.badgeNeural", { model: info.status.model, dim: info.status.dim || "?" })
    : t("sem.badgeLocal", { model: info.status.model, dim: info.status.dim || 256 });

  const doTest = async () => {
    if (busy) return;
    setBusy("test");
    setTestRes(null);
    try {
      const r = await MemAPI.testSemantic(source);
      setTestRes(r);
    } catch (e) {
      setTestRes({ ok: false, mode: "", model: effectiveModel, dim: 0, ms: 0, error: errMsg(e) });
    } finally {
      setBusy("");
    }
  };

  const doSave = async () => {
    if (busy) return;
    setBusy("save");
    try {
      const next = await MemAPI.setSemantic({ enabled, autoIndex, alpha, ...source });
      dirtyRef.current = false;
      setApiKey("");
      onChange(next);
      syncForm(next);
      toast(t("sem.savedToast"));
    } catch (e) {
      toastError(e);
    } finally {
      setBusy("");
    }
  };

  const doReindex = async () => {
    if (busy) return;
    setBusy("reindex");
    try {
      const r = await MemAPI.reindexSemantic();
      if (r.reindexing) onChange({ ...info, status: { ...info.status, reindexing: true, reindexFailed: false } });
      else onChange(await MemAPI.semantic());
      toast(r.started ? t("sem.reindexStarted") : t("sem.reindexing"));
    } catch (e) {
      toastError(e);
    } finally {
      setBusy("");
    }
  };

  return (
    <div className="sem-box drawer">
      <div className="sem-dhead">
        <Cpu size={14} className="muted" />
        <b>{t("sem.engineTitle")}</b>
        <span className={"sem-badge " + (isNeural ? "neural" : "local")} title={badgeLabel}>
          {badgeLabel}
        </span>
        <span className="small muted">{t("sem.indexedCount", { n: activeVectorCount(info) })}</span>
        <span className="sp" />
        <button type="button" className="ix" aria-label={t("common.close")} onClick={onClose}>
          <X size={14} />
        </button>
      </div>

      <div className="sem-body">
        <div className="tglist">
          <div className="tgrow">
            <span className="g">
              <b>{t("sem.enableTitle")}</b>
              <span>{t("sem.enableDesc")}</span>
            </span>
            <button
              className="tg"
              type="button"
              role="switch"
              aria-checked={enabled}
              aria-label={t("sem.enableTitle")}
              onClick={() => {
                dirtyRef.current = true;
                setEnabled(!enabled);
              }}
            />
          </div>
          <div className="tgrow">
            <span className="g">
              <b>{t("sem.autoIndexTitle")}</b>
              <span>{t("sem.autoIndexDesc")}</span>
            </span>
            <button
              className="tg"
              type="button"
              role="switch"
              aria-checked={autoIndex}
              aria-label={t("sem.autoIndexTitle")}
              onClick={() => {
                dirtyRef.current = true;
                setAutoIndex(!autoIndex);
              }}
            />
          </div>
        </div>

        <div className="sem-grid">
          <label htmlFor="sem-source">{t("sem.sourceLabel")}</label>
          <span className="ssel sm">
            <select
              id="sem-source"
              disabled={!!busy}
              value={sourceChoice}
              onChange={(e) => {
                dirtyRef.current = true;
                setSourceChoice(e.target.value);
                setApiKey("");
                setTestRes(null);
              }}
            >
              <option value="">{t("sem.sourceAuto")}</option>
              <option value="local">{t("sem.sourceLocal")}</option>
              {neuralModels.map((m) => (
                <option key={m.ref} value={m.ref}>
                  {m.name && m.name !== m.model ? `${m.name} (${m.ref})` : m.ref}
                </option>
              ))}
              <option value="__custom__">{t("sem.sourceCustom")}</option>
            </select>
          </span>

          {isCustom && (
            <>
              <label htmlFor="sem-model">{t("sem.customModelLabel")}</label>
              <input
                id="sem-model"
                disabled={!!busy}
                className="fi sm mono"
                value={customModel}
                placeholder="ollama/bge-m3 · openai/text-embedding-3-small"
                onChange={(e) => {
                  dirtyRef.current = true;
                  setCustomModel(e.target.value);
                  setTestRes(null);
                }}
              />
              <label htmlFor="sem-ep">{t("sem.endpointLabel")}</label>
              <input
                id="sem-ep"
                disabled={!!busy}
                className="fi sm mono"
                value={endpoint}
                placeholder={t("sem.endpointPh")}
                onChange={(e) => {
                  dirtyRef.current = true;
                  setEndpoint(e.target.value);
                  setTestRes(null);
                }}
              />
              <label htmlFor="sem-key">{t("sem.apiKeyLabel")}</label>
              <input
                id="sem-key"
                disabled={!!busy}
                className="fi sm mono"
                type="password"
                autoComplete="off"
                value={apiKey}
                placeholder={info.config.apiKeyRef && effectiveEndpoint === info.config.endpoint ? t("sem.apiKeyStoredPh") : t("sem.apiKeyPh")}
                onChange={(e) => {
                  dirtyRef.current = true;
                  setApiKey(e.target.value);
                  setTestRes(null);
                }}
              />
            </>
          )}

          <label htmlFor="sem-alpha">{t("sem.alphaLabel")}</label>
          <div className="sem-range">
            <input
              id="sem-alpha"
              type="range"
              min={0}
              max={1}
              step={0.05}
              value={alpha}
              onChange={(e) => {
                dirtyRef.current = true;
                setAlpha(Number(e.target.value));
              }}
            />
            <span className="small mono" style={{ minWidth: 112, textAlign: "right" }}>
              {t("sem.alphaReadout", { sem: Math.round(alpha * 100), lex: Math.round((1 - alpha) * 100) })}
            </span>
          </div>
        </div>

        {info.status.reindexFailed && !info.status.reindexing && (
          <div role="alert" className="sem-test err">{t("sem.reindexFailed")}</div>
        )}
        {testRes && (
          <div className={"sem-test " + (testRes.ok ? "ok" : "err")}>
            {testRes.ok ? (
              <>
                <CheckCircle2 size={14} />
                <span>{t("sem.testOk", { model: testRes.model, dim: testRes.dim, ms: testRes.ms })}</span>
              </>
            ) : (
              <span>{t("sem.testErr", { error: testRes.error || "failed" })}</span>
            )}
          </div>
        )}

        <div className="acts sm">
          <button className="btn" type="button" disabled={!!busy} onClick={() => void doTest()}>
            {busy === "test" ? <span className="spin sm" /> : <Zap size={12} />}
            {t("sem.testBtn")}
          </button>
          <button className="btn pri" type="button" disabled={!!busy} onClick={() => void doSave()}>
            {busy === "save" ? <span className="spin sm" /> : null}
            {t("sem.saveBtn")}
          </button>
          <span className="sp" />
          <button className="btn ghost" type="button" disabled={!!busy || info.status.reindexing} onClick={() => void doReindex()}>
            {busy === "reindex" || info.status.reindexing ? <span className="spin sm" /> : <RefreshCw size={12} />}
            {t("sem.reindexBtn")}
          </button>
        </div>
      </div>
    </div>
  );
}

type Mode = "view" | "edit" | "wrong" | "delete";

/** One entry: read it, edit it in place, mark it wrong or delete it — every
 *  step opens right in the row. */
export function MemRow({ r, q = "", agentName, onPatch, compact }: { r: Row; q?: string; agentName: string; onPatch: (next: Partial<MemEntry> | null) => void; compact?: boolean }) {
  const sessions = useStore((s) => s.sessions);
  const [mode, setMode] = useState<Mode>("view");
  const [draft, setDraft] = useState("");
  const [tell, setTell] = useState(false);
  const [versions, setVersions] = useState<Awaited<ReturnType<typeof MemAPI.versions>> | null>(null);
  useEffect(() => setVersions(null), [r.raw, r.line, r.agent, r.team]);
  const [busy, setBusy] = useState(false);
  const [open, setOpen] = useState(false);
  const area = useRef<HTMLTextAreaElement>(null);
  useEffect(() => {
    if (mode === "edit" || mode === "wrong") area.current?.focus();
  }, [mode]);

  const editable = r.kind !== "doc";
  const flaggable = r.kind === "memory" || r.kind === "team";
  const startEdit = async () => {
    if (r.kind === "task" || r.kind === "note") {
      try {
        const full = r.kind === "task" ? await API.taskProgress(r.agent!, r.name!) : await API.note(r.agent!, r.name!);
        setDraft(full.text);
      } catch (e) {
        toastError(e);
        return;
      }
    } else setDraft(r.text);
    setMode("edit");
  };
  const run = async (f: () => Promise<void>) => {
    if (busy) return;
    setBusy(true);
    try {
      await f();
      setMode("view");
    } catch (e) {
      toastError(e);
    } finally {
      setBusy(false);
    }
  };
  const save = () => {
    if (!draft.trim()) return;
    return run(async () => {
      if (r.kind === "doc") return;
      const res = await MemAPI.update(r, draft);
      const text = r.kind === "task" || r.kind === "note" ? draft.replace(/\s+/g, " ").trim().slice(0, 600) : res.text;
      onPatch({ text, raw: res.raw ?? r.raw, line: res.line ?? r.line });
      toast(t("memp.saved"));
    });
  };
  const del = () =>
    run(async () => {
      if (r.kind === "doc") return;
      await MemAPI.remove(r);
      onPatch(null);
      toast(t("memp.deleted"));
    });
  const flag = () =>
    run(async () => {
      if (r.kind === "doc") return;
      const corr = draft.trim();
      const res = await MemAPI.wrong(r, corr, tell && r.kind === "memory");
      if (corr) onPatch({ text: res.text, raw: res.raw, line: res.line });
      else onPatch(null);
      toast(res.told ? t("memp.flaggedTold", { name: agentName }) : t("memp.flagged"));
    });
  const keys = (e: KeyboardEvent, ok: () => void) => {
    if (isComposing(e)) return;
    if (e.key === "Escape" && !busy) { e.preventDefault(); setMode("view"); }
    if (e.key === "Enter" && (e.metaKey || e.ctrlKey)) { e.preventDefault(); ok(); }
  };

  const restore = async (text: string) => {
    if (r.kind !== "memory" && r.kind !== "team") return;
    if (!(await confirmDialog(t("memp.restoreAsk", { text })))) return;
    await run(async () => {
      const res = await MemAPI.wrong(r, text, r.kind === "memory" && tell);
      onPatch({ text: res.text, raw: res.raw, line: res.line });
      setVersions(null);
      toast(t("memp.saved"));
    });
  };
  const when = whenLabel(r.saved);
  const meta = r.session ? sessions[r.session] : undefined;
  const title = meta?.topic || meta?.title;
  const long = r.text.length > 140;
  return (
    <div className={"memrow" + (mode !== "view" ? " on" : "") + (compact ? " compact" : "")} data-kind={r.kind}>
      <span className="memrow-ico" title={t(KIND_LABEL[r.kind])} aria-label={t(KIND_LABEL[r.kind])}>
        {KIND_ICON[r.kind]}
      </span>
      <div className="memrow-main">
        {flaggable && (mode === "edit" || mode === "wrong" || versions) && (
          <p className="small muted">{r.kind === "team" ? t("memp.teamEffect") : t("memp.agentEffect", { name: agentName })}</p>
        )}
        {mode === "edit" ? (
          <div className="memrow-edit">
            <textarea
              ref={area}
              className="fi sm"
              rows={r.kind === "task" || r.kind === "note" ? 8 : 3}
              value={draft}
              onChange={(e) => setDraft(e.target.value)}
              onKeyDown={(e) =>
                keys(e, () => {
                  if (!busy && draft.trim()) void save();
                })
              }
              aria-label={t("memp.edit")}
            />
            <div className="memrow-acts">
              <span className="small muted">{t("memp.editHint")}</span>
              <button className="btn ghost" type="button" onClick={() => setMode("view")} disabled={busy}>
                {t("common.cancel")}
              </button>
              <button className="btn pri" type="button" onClick={save} disabled={busy || !draft.trim()}>
                {busy ? <span className="spin sm" /> : null}
                {t("common.save")}
              </button>
            </div>
          </div>
        ) : (
          <div
            className={"memrow-text" + (long && !open ? " clamp" : "")}
            onClick={() => long && setOpen(!open)}
            role={long ? "button" : undefined}
            tabIndex={long ? 0 : undefined}
            aria-expanded={long ? open : undefined}
            onKeyDown={(e) => long && (e.key === "Enter" || e.key === " ") && (e.preventDefault(), setOpen(!open))}
          >
            {r.kind === "task" || r.kind === "note" || r.kind === "doc" ? <b className="memrow-name">{r.kind === "task" ? r.section || r.name : r.kind === "doc" ? r.text : r.name}</b> : null}
            {r.kind === "doc" ? null : r.kind === "task" ? <Hl text={plain(r.text)} q={q} /> : <Hl text={r.text} q={q} />}
          </div>
        )}
        {mode === "view" && (
          <div className="memrow-meta">
            {r.section && (r.kind === "memory" || r.kind === "team") && <span className="memrow-sec">{r.section}</span>}
            {compact ? null : <span className="memrow-kind">{t(KIND_LABEL[r.kind])}</span>}
            {when && <span title={r.saved}>{t("memp.savedAt", { when })}</span>}
            {r.used && <span title={r.used}>{t("memp.usedAt", { when: agoLabel(r.used) })}</span>}
            {r.by && <span>{t("memp.by", { name: r.by })}</span>}
            {r.kind !== "doc" && flaggable && <button type="button" className="memrow-src" disabled={busy}
              onClick={() => versions ? setVersions(null) : void run(async () => setVersions(await MemAPI.versions(r)))}
              aria-expanded={!!versions}>{t("memp.versions")}</button>}
            {r.session && (
              <button className="memrow-src" type="button" onClick={() => openSession(r.session!)} title={(title ? title + " · " : "") + t("memp.openSrc")}>
                <MessageSquare size={11} />
                <span>{compact ? t("memp.srcShort") : title || t("memp.srcConv")}</span>
              </button>
            )}
          </div>
        )}
        {mode === "view" && versions && (
          <div className="memrow-wrong">
            {!versions.length && <span className="small muted">{t("memp.noVersions")}</span>}
            {versions.map((v) => (
              <div key={v.time}>
                <span className="small muted">{t("memp.replaced", { time: new Date(v.time).toLocaleString(uiLocale()) })}</span>
                <p>{v.text}</p>
                <button type="button" className="btn sm" disabled={busy || v.text === r.text} onClick={() => void restore(v.text)}>{t("memp.restore")}</button>
              </div>
            ))}
          </div>
        )}
        {mode === "wrong" && (
          <div className="memrow-wrong">
            <div className="memrow-wq">
              <Flag size={13} />
              <b>{t("memp.wrongTitle")}</b>
            </div>
            <textarea
              ref={area}
              className="fi sm"
              rows={2}
              value={draft}
              placeholder={t("memp.wrongPh")}
              onChange={(e) => setDraft(e.target.value)}
              onKeyDown={(e) =>
                keys(e, () => {
                  if (!busy) void flag();
                })
              }
              aria-label={t("memp.wrongTitle")}
            />
            {r.kind === "memory" && (
              <label className="memrow-tell">
                <input type="checkbox" checked={tell} onChange={(e) => setTell(e.target.checked)} />
                <span>{t("memp.tell", { name: agentName })}</span>
              </label>
            )}
            <div className="memrow-acts">
              <button className="btn ghost" type="button" onClick={() => setMode("view")} disabled={busy}>
                {t("common.cancel")}
              </button>
              <button className="btn pri" type="button" onClick={flag} disabled={busy}>
                {busy ? <span className="spin sm" /> : null}
                {draft.trim() ? t("memp.wrongFix") : t("memp.wrongRemove")}
              </button>
            </div>
          </div>
        )}
        {mode === "delete" && (
          <div className="memrow-del" role="alert">
            <span>{r.kind === "task" ? t("memp.delTask") : r.kind === "note" ? t("memp.delNote") : t("memp.delAsk")}</span>
            <button className="btn ghost" type="button" onClick={() => setMode("view")} disabled={busy}>
              {t("common.cancel")}
            </button>
            <button className="btn dngfill" type="button" onClick={del} disabled={busy}>
              {busy ? <span className="spin sm" /> : <Trash2 size={13} />}
              {t("common.delete")}
            </button>
          </div>
        )}
      </div>
      {mode === "view" && (
        <div className="memrow-tools">
          {r.kind === "doc" ? (
            <button className="btn ghost sm" type="button" onClick={() => openLibrary((r as { doc: LibItem }).doc.id)}>
              {t("memp.openDoc")}
            </button>
          ) : (
            <>
              {editable && (
                <button className="ix" type="button" aria-label={t("memp.edit")} data-tip={t("memp.edit")} onClick={() => void startEdit()}>
                  <Pencil size={13} />
                </button>
              )}
              {flaggable && (
                <button
                  className="ix"
                  type="button"
                  aria-label={t("memp.wrong")}
                  data-tip={t("memp.wrong")}
                  onClick={() => {
                    setDraft("");
                    setMode("wrong");
                  }}
                >
                  <Flag size={13} />
                </button>
              )}
              <button className="ix dng" type="button" aria-label={t("common.delete")} data-tip={t("common.delete")} onClick={() => setMode("delete")}>
                <Trash2 size={13} />
              </button>
            </>
          )}
        </div>
      )}
    </div>
  );
}

/** The agent panel's 记忆: its long-term memory, editable in place, and a
 *  way to the 记忆 page for everything else. */
export function AgentMemories({ agent }: { agent: AgentView }) {
  const memoryTick = useStore((s) => s.memoryTick);
  const personal = usePersonalSummary(agent.kind === "chat" ? undefined : agent.id);
  const [list, setList] = useState<MemEntry[] | null>(null);
  const [all, setAll] = useState(false);
  const seq = useRef(0);
  useEffect(() => {
    if (agent.kind === "chat") return;
    const n = ++seq.current;
    MemAPI.list().then(
      (r) => n === seq.current && setList(r.entries.filter((e) => e.agent === agent.id && e.kind === "memory")),
      () => n === seq.current && setList(null),
    );
  }, [agent.id, agent.kind, agent.status, memoryTick]);
  if (agent.kind === "chat" || list === null) return null;
  const SHOW = 4;
  const newest = [...list].reverse();
  const shown = all ? newest : newest.slice(0, SHOW);
  const patch = (r: MemEntry, next: Partial<MemEntry> | null) => setList((l) => (l ? (next === null ? l.filter((x) => x !== r) : l.map((x) => (x === r ? { ...x, ...next } : x))) : l));
  return (
    <>
      {personal && (
        <div className="psec apf-sech">
          <span><PanelLabel icon={Users}>{t("pm.personal")}</PanelLabel> <span className="pn-sech">{t("memp.n", { n: personal.count })}</span>
            {personal.shared ? " · " + t("pm.shared") : personal.paused ? " · " + t("pm.paused") : ""}
          </span>
          <button className="linkbtn" type="button" onClick={() => openDesk("memory", { agent: agent.id })}>
            {t("memp.openAll")}
          </button>
        </div>
      )}
      <div className="psec apf-sech">
        <span>
          <PanelLabel icon={Brain}>{t("memp.agentSec")}</PanelLabel> <span className="pn-sech">{list.length ? t("memp.n", { n: list.length }) : ""}</span>
        </span>
        <button className="linkbtn" type="button" onClick={() => openMemory(agent.id)}>
          {t("memp.openAll")}
        </button>
      </div>
      {list.length === 0 ? (
        <div className="small muted memp-none">{t("memp.agentEmpty")}</div>
      ) : (
        <div className="memp-list inpanel">
          {shown.map((r, i) => (
            <MemRow key={(r.raw ?? r.text) + i} r={r} agentName={agent.name} compact onPatch={(n) => patch(r, n)} />
          ))}
          {list.length > SHOW && (
            <button className="memp-more" type="button" aria-expanded={all} onClick={() => setAll(!all)}>
              {all ? t("memp.less") : t("memp.more", { n: list.length - SHOW })}
            </button>
          )}
        </div>
      )}
    </>
  );
}

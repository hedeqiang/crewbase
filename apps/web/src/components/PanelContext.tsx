import "../styles/panel-context.css";
import { Suspense, useEffect, useId, useMemo, useRef, useState } from "react";
import { ChartPie, ChevronDown, ChevronRight, Gauge, Minimize2 } from "lucide-react";
import { PanelLabel } from "./PanelLabel";
import { API, type AgentView, type ContextBreakdown, type ContextItem } from "../api";
import { t, type Key, uiLocale } from "../i18n";
import { lazyRetry } from "../lib/chunks";
import { contextBudget, tokenLabel, type BudgetKind, type BudgetRow } from "../lib/contextBudget";
import { errMsg } from "../lib/errors";
import { project } from "../projection";
import { toast, toastError, useStore } from "../store";

const ContextMap = lazyRetry(() => import("./ContextMap").then((m) => ({ default: m.ContextMap })));
const ContextItemDialog = lazyRetry(() => import("./ContextMap").then((m) => ({ default: m.ContextItemDialog })));

const colors: Record<BudgetKind, string> = {
  messages: "var(--cat-1)", toolio: "var(--cat-7)", mcpTools: "var(--cat-2)", tools: "var(--cat-3)",
  system: "var(--cat-4)", skills: "var(--cat-8)", memory: "var(--cat-8)", mcpInstructions: "var(--cat-8)",
  other: "var(--cat-5)", buffer: "var(--border2)", free: "var(--seg-free)",
};

function itemName(item: ContextItem) {
  if (item.count) return t("cmap.more", { n: item.count });
  if (item.mcp && item.group && item.label.startsWith(item.group + "__")) {
    return item.group + " · " + item.label.slice(item.group.length + 2);
  }
  if (item.kind === "messages" && item.group) {
    const role = t(`cmap.role.${item.group}` as Key);
    if (!role.startsWith("cmap.")) return role + " · " + item.label;
  }
  return item.label;
}

function rowKey(row: BudgetRow) {
  return (row.deferred ? "deferred-" : "") + row.kind;
}

function rowLabel({ kind, deferred }: BudgetRow) {
  return (kind === "tools" ? t("ctx.systemTools") : t(`ctx.seg.${kind}` as Key)) + (deferred ? t("ctx.deferredSuffix") : "");
}

function BudgetLine({ row, windowSize, onToggle, expanded, controls }: {
  row: BudgetRow;
  windowSize: number;
  onToggle: () => void;
  expanded: boolean;
  controls: string;
}) {
  const { kind, items, tokens, deferred } = row;
  const line = <>
    <i style={{ background: deferred ? colors.buffer : colors[kind] }} />
    <span className="pc-name">{rowLabel(row)}</span>
    <span className="pc-num" title={tokens.toLocaleString(uiLocale())}>{tokenLabel(tokens)}</span>
    <span className="pc-pct">{deferred || !windowSize ? "—" : (tokens / windowSize * 100).toFixed(1) + "%"}</span>
  </>;
  if (!items.length) return <div className="pc-line">{line}</div>;
  return (
    <button className="pc-line" type="button" aria-expanded={expanded} aria-controls={expanded ? controls : undefined}
      onClick={onToggle} title={rowLabel(row)}>
      {line}
    </button>
  );
}

function BudgetItems({ row, id, onClose, onPick }: {
  row: BudgetRow;
  id: string;
  onClose: () => void;
  onPick: (item: ContextItem) => void;
}) {
  const [limit, setLimit] = useState(8);
  const first = useRef<HTMLButtonElement>(null);
  useEffect(() => {
    first.current?.scrollIntoView({ block: "nearest" });
  }, []);
  const { items } = row;
  const count = items.reduce((n, it) => n + (it.count || 1), 0);
  return (
    <div className="pc-children" id={id}>
      <button className="pc-fold" type="button" onClick={onClose} aria-expanded>
        <ChevronDown size={13} /><span>{rowLabel(row)}</span><span>{count}</span>
      </button>
      {items.slice(0, limit).map((it, index) => {
        const name = itemName(it);
        return (
          <button key={it.id} ref={index === 0 ? first : undefined} type="button" className="pc-child" title={name} aria-haspopup="dialog" onClick={() => onPick(it)}>
            <span>{name}</span><span title={it.tokens.toLocaleString(uiLocale())}>{tokenLabel(it.tokens)}</span>
          </button>
        );
      })}
      {items.length > limit && <button type="button" className="pc-more" onClick={() => setLimit(limit + 20)}>{t("ctx.showMore", { n: Math.min(20, items.length - limit) })}</button>}
    </div>
  );
}

/** Mounted per agent and session. Refresh on completed turns as well as
 * periodically during a run. Superseded reads never replace a newer result. */
export function PanelContext({ agent, sessionId }: { agent: AgentView; sessionId: string }) {
  const events = useStore((s) => s.events[sessionId]);
  const channel = useStore((s) => !!s.channels[sessionId]);
  const ctx = useMemo(() => project(events ?? []).context[agent.id], [events, agent.id]);
  const [bd, setBd] = useState<ContextBreakdown | null>(null);
  const [error, setError] = useState("");
  const [open, setOpen] = useState(true);
  const [busy, setBusy] = useState<"compact" | "save" | null>(null);
  const [selected, setSelected] = useState("");
  const [dialog, setDialog] = useState<"map" | ContextItem | null>(null);
  const [revision, reload] = useState(0);
  const id = useId();
  const bucket = Math.floor((events?.length ?? 0) / 5);
  const last = events?.at(-1)?.type;
  const finished = last === "turn/end" || last === "compaction/end";
  const alwaysLoad = agent.alwaysLoad?.join("\n");
  useEffect(() => {
    let live = true;
    API.context(agent.id, sessionId)
      .then((data) => {
        if (!live) return;
        setBd(data);
        setError("");
      })
      .catch((e) => { if (live) setError(errMsg(e)); });
    return () => { live = false; };
  }, [agent.id, sessionId, agent.compactAt, agent.toolSearch, alwaysLoad, bucket, finished, revision]);

  const budget = useMemo(() => bd && contextBudget(bd), [bd]);
  const used = bd?.used ?? ctx?.tokens ?? 0;
  const win = bd?.window || ctx?.window || 0;
  const pct = win ? Math.round(used / win * 100) : null;
  const threshold = bd ? Math.round(bd.threshold * 100) : 0;
  const options = [50, 60, 70, 80, 90, 95];
  if (bd?.compactAt && !options.includes(bd.compactAt)) options.push(bd.compactAt);

  async function update(value: number | "compact") {
    setBusy(value === "compact" ? "compact" : "save");
    try {
      if (value === "compact") {
        await API.compact(agent.id, sessionId);
        toast(t("ctx.compacted", { name: agent.name }));
      } else {
        await API.patchAgent(agent.id, { compactAt: value });
        toast(t("panel.saved"));
      }
      reload((n) => n + 1);
    } catch (e) {
      if (value === "compact") toast(t("ctx.compactFailed", { error: errMsg(e) }), "error");
      else toastError(e);
    } finally {
      setBusy(null);
    }
  }
  const groupId = id + "-group";
  const group = budget && [...budget.rows, ...budget.deferred].find((r) => rowKey(r) === selected && r.items.length);
  const line = (row: BudgetRow) => {
    const key = rowKey(row);
    return <BudgetLine key={key} row={row} windowSize={win} controls={groupId} expanded={key === selected}
      onToggle={() => setSelected((current) => key === current ? "" : key)} />;
  };
  const close = () => setDialog(null);
  return (
    <section className="pc" aria-label={t("panel.context")}>
      <button className="pc-heading" type="button" aria-expanded={open} aria-controls={open ? id : undefined} onClick={() => setOpen(!open)}>
        <PanelLabel icon={Gauge}>{t("panel.context")}</PanelLabel>{open ? <ChevronDown size={15} /> : <ChevronRight size={15} />}
      </button>
      <button type="button" className="pc-meter" aria-haspopup="dialog" onClick={() => setDialog("map")} aria-label={t("cmap.title") + (pct !== null ? " · " + t("ctx.used", { pct }) : "")} title={t("cmap.title")}>
        <span className="pc-summary">
          <span>{pct === null ? "—" : t("ctx.used", { pct })}</span>
          <span>{win ? tokenLabel(used) + " / " + tokenLabel(win) : "—"}</span>
        </span>
        <span className="pc-track" aria-hidden="true">
          {budget ? [...budget.rows, ...budget.space].filter((r) => r.tokens > 0).map((r) =>
            <i key={r.kind} title={t(`ctx.seg.${r.kind}` as Key) + " · " + tokenLabel(r.tokens)}
              style={{ flexGrow: r.tokens, background: colors[r.kind] }} />)
            : <i style={{ width: Math.min(pct ?? 0, 100) + "%", background: colors.messages }} />}
        </span>
      </button>
      {open && <div id={id}>
        {error && <p role="alert" className="pc-note">{t("cmap.failed", { error })} <button className="linkbtn" type="button" onClick={() => reload((n) => n + 1)}>{t("common.retry")}</button></p>}
        {!bd && !error && <span className="small" role="status">{t("common.loading")}</span>}
        {bd && budget && <>
          <label className="pc-auto">
            {t("ctx.autoAt")}
            {bd.compactAt == null ? <span>{threshold}%</span> :
              <select aria-label={t("ctx.autoAt")} value={bd.compactAt} disabled={!!busy}
                onChange={(event) => void update(Number(event.target.value))}>
                <option value={0}>{t("ctx.auto")}</option>
                {options.sort((a, b) => a - b).map((n) => <option key={n} value={n}>{n}%</option>)}
              </select>}
          </label>
          <p className="pc-note">{t("ctx.autoHint", { pct: threshold })}</p>
          {bd.overThreshold && <p className="pc-note warnline">{t("ctx.over")}</p>}
          {budget.rows.map(line)}
          <div className="pc-space">{budget.space.map(line)}</div>
          {budget.deferred.length > 0 && <div className="pc-deferred">{budget.deferred.map(line)}</div>}
          {group && <BudgetItems key={selected} id={groupId} row={group} onClose={() => setSelected("")} onPick={setDialog} />}
          <p className="pc-note">
            {budget.deferred.length > 0 && t("ctx.deferredNote") + " "}
            {t(budget.scaled ? "ctx.scaled" : bd.counted ? "ctx.countedBrief" : "ctx.estimatedBrief")}
          </p>
          <div className="acts sm">
            <button type="button" className="btn" disabled={!!busy} onClick={() => void update("compact")} title={t("ctx.compactDesc")}>
              {busy === "compact" ? <span className="spin sm" /> : <Minimize2 size={15} />}{t("ctx.compact")}
            </button>
            <button type="button" className="btn ghost" onClick={() => setDialog("map")}><ChartPie size={15} />{t("cmap.showDetail")}</button>
          </div>
        </>}
      </div>}
      {dialog && <Suspense fallback={<span className="spin sm" />}>
        {dialog === "map" ? <ContextMap startDetailed agent={agent} sessionId={sessionId} channel={channel} ctx={ctx} onClose={close} />
          : bd && <ContextItemDialog agent={agent} bd={bd} item={dialog} onClose={close} />}
      </Suspense>}
    </section>
  );
}

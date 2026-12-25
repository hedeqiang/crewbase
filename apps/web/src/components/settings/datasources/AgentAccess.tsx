import { useMemo, useState, type ReactNode } from "react";
import { Check, ChevronDown, Folder, Users, X } from "lucide-react";
import type { AgentView, DataSourceView } from "../../../api";
import { t } from "../../../i18n";
import { toast, toastError } from "../../../store";
import { Avatar, FallbackAvatar } from "../../Avatar";
import { confirmDialog } from "../../Confirm";
import { Dialog, DialogTitle } from "../../Dialog";
import { DriverBadge } from "../../DriverBadge";
import { FilterSearch } from "../../FilterSearch";
import { accessLabel } from "./util";
import { accessChanges, accessDraft, accessPatch, changeMembers, filterRoster, rosterFor, selectedMembers, toggleAutomatic, type MemberFilter, type RosterEntry } from "./access";

function Person({ row }: { row: RosterEntry }) {
  return <>
    {row.agent ? <Avatar agent={row.agent} animated={false} size={32} /> : <FallbackAvatar id={row.id} size={32} />}
    <span className="dx-person-name">
      <span>{row.name || t("ds.ac.unavailable")}</span>
      <small title={row.id}>@{row.id}</small>
    </span>
    {row.folder && <small className="dx-folder" title={row.folder}><Folder size={13} /><span>{row.folder}</span></small>}
  </>;
}

export function AccessSummary({ ds, byId, open }: {
  ds: DataSourceView; byId: Map<string, AgentView>; open: () => void;
}) {
  const ids = ds.agents ?? [];
  const label = accessLabel(ds);
  return (
    <button type="button" className="dx-faces" title={label} aria-label={ds.name + " · " + label} onClick={open}>
      {!ids.length ? <><Users size={16} />{label}</> : ids.slice(0, 3).map((id) => {
        const a = byId.get(id);
        return <span key={id} title={a?.name || id}>{a ? <Avatar agent={a} size={25} animated={false} /> : <FallbackAvatar id={id} size={25} />}</span>;
      })}
      {ids.length > 3 && <b>+{ids.length - 3}</b>}
    </button>
  );
}

function SearchPeople({ rows, query, folder, filter, onQuery, onFolder }: {
  rows: RosterEntry[]; query: string; folder: string; filter?: MemberFilter; onQuery: (s: string) => void; onFolder: (s: string) => void;
}) {
  const folders = [...new Set(rows.map((r) => r.folder).filter((s): s is string => !!s))].sort((a, b) => a.localeCompare(b));
  const label = t(filter === "selected" ? "ds.ac.findSelected" : filter === "unselected" ? "ds.ac.findUnselected" : "ds.ac.find");
  return <div className="dx-find-people">
    <FilterSearch className="ds-search" label={label} value={query} onChange={onQuery} />
    {(!!folder || folders.length > 0) && <select className="fi" value={folder} aria-label={t("ds.ac.folders")} onChange={(e) => onFolder(e.target.value)}>
      <option value="">{t("ds.ac.folders")}</option>
      {folders.map((s) => <option key={s}>{s}</option>)}
    </select>}
  </div>;
}

// Bound the number of mounted SVGs. Selection and bulk changes always use the
// complete filtered set, never only the portion currently in the viewport.
function PeopleList({ rows, render, empty }: { rows: RosterEntry[]; empty?: string; render: (row: RosterEntry) => ReactNode }) {
  const [limit, setLimit] = useState(48);
  const more = () => setLimit((n) => n + 48);
  return <div className="dx-people" onScroll={(e) => {
    const el = e.currentTarget;
    if (rows.length > limit && el.scrollHeight - el.scrollTop - el.clientHeight < 240) more();
  }}>
    {rows.slice(0, limit).map(render)}
    {!rows.length && <p className="small muted">{empty ?? t("ds.ac.noMatch")}</p>}
    {rows.length > limit && <button type="button" className="btn sm" onClick={more}>{t("ds.ac.more", { n: rows.length - limit })}</button>}
  </div>;
}

export function AgentChooser({ agents, value, onChange }: {
  agents: AgentView[]; value: AgentView; onChange: (id: string) => void;
}) {
  const [open, setOpen] = useState(false);
  const [query, setQuery] = useState("");
  const [folder, setFolder] = useState("");
  const rows = useMemo(() => rosterFor(agents), [agents]);
  const filtered = filterRoster(rows, query, folder, "all", new Set());
  return <>
    <button className="dx-chooser" type="button" onClick={() => { setQuery(""); setFolder(""); setOpen(true); }} aria-haspopup="dialog">
      <Person row={{ ...value, agent: value }} /><ChevronDown size={16} />
    </button>
    {open && <Dialog className="dx-choose-dialog" onClose={() => setOpen(false)}>
      <div className="ds-mhead"><DialogTitle as="b">{t("ds.ac.switch")}</DialogTitle>
        <button className="ix" type="button" onClick={() => setOpen(false)} aria-label={t("common.close")}><X size={16} /></button>
      </div>
      <SearchPeople rows={rows} query={query} folder={folder} onQuery={setQuery} onFolder={setFolder} />
      <PeopleList rows={filtered} key={JSON.stringify([query, folder])} render={(row) => (
        <button className="dx-person" type="button" key={row.id} aria-pressed={value.id === row.id}
          onClick={() => { onChange(row.id); setOpen(false); }}>
          <Person row={row} />{value.id === row.id && <Check size={16} />}
        </button>
      )} />
    </Dialog>}
  </>;
}

export function AccessDialog({ ds, agents, onClose, onSave, limits }: {
  ds: DataSourceView; agents: AgentView[]; onClose: () => void; onSave: (patch: ReturnType<typeof accessPatch>) => Promise<unknown>; limits: ReactNode;
}) {
  const [draft, setDraft] = useState(() => accessDraft(ds));
  const [saving, setSaving] = useState(false);
  const [query, setQuery] = useState("");
  const [folder, setFolder] = useState("");
  const [filter, setFilter] = useState<MemberFilter>(ds.agents?.length ? "selected" : "all");
  const [review, setReview] = useState(false);
  const [expanded, setExpanded] = useState(false);
  const before = useMemo(() => accessDraft(ds), [ds]);
  const rows = useMemo(() => rosterFor(agents, before.exceptions), [agents, before]);
  const roster = useMemo(() => rows.map((r) => r.id), [rows]);
  const selected = selectedMembers(draft, roster);
  const shown = filterRoster(rows, query, folder, filter, selected);
  const allShown = shown.every((r) => selected.has(r.id));
  const filtered = !!query.trim().replace(/^@/, "") || !!folder || filter !== "all";
  const { added, removed, changed } = accessChanges(before, draft, roster);
  const plus = new Set(added);
  const minus = new Set(removed);
  const changedRows = review ? rows.filter((r) => plus.has(r.id) || minus.has(r.id)) : [];
  const filters = [
    ["all", t("ds.ac.listAll"), rows.length],
    ["selected", t("ds.ac.selected"), selected.size],
    ["unselected", t("ds.ac.unselected"), rows.length - selected.size],
  ] as const;
  const scope = t("ds.ac.total", { n: selected.size, total: rows.length });
  const impact = t("ds.ac.delta", { plus: added.length, minus: removed.length });
  const notice = draft.automatic
    ? draft.exceptions.length ? t("ds.ac.exceptHint", { n: draft.exceptions.length }) : t("ds.ac.future")
    : selected.size ? t("ds.ac.reviewHint", { n: selected.size }) : t("ds.ac.manualHint");
  const canClose = () => !saving && (!changed || confirmDialog({ text: t("files.discard"), danger: true }));
  const save = async () => {
    setSaving(true);
    try {
      await onSave(accessPatch(draft));
      toast(t("ds.sec.saved"));
      onClose();
    } catch (e) {
      toastError(e);
    } finally {
      setSaving(false);
    }
  };
  const close = async () => { if (await canClose()) onClose(); };
  return <Dialog className="dx-drawer" canClose={canClose} onClose={onClose} portal>
    <div className="ds-mhead">
      <DialogTitle as="b">{t("ds.ac.manage")}</DialogTitle>
      <button type="button" className="ix" aria-label={t("common.close")} onClick={close}><X size={15} /></button>
    </div>
    <div className="dx-id"><DriverBadge driver={ds.driver} size="lg" /><div><b>{ds.name}</b><small>{t(`ds.driver.${ds.driver}`)}</small></div></div>
    <div className="dx-access">
      {review ? <>
        <div className="dx-notice">{notice}</div>
        <div className="dx-bulk"><b>{t("ds.ac.review")}</b><span>{impact}</span></div>
        <PeopleList key="changes" rows={changedRows} render={(row) => (
          <div className="dx-person" key={row.id}><Person row={row} />
            <strong className={plus.has(row.id) ? "dx-good" : "dx-bad"}>{t(plus.has(row.id) ? "ds.ac.added" : "ds.ac.removed")}</strong>
          </div>
        )} empty={t("ds.ac.futureOnly")} />
      </> : <>
        <label className="dx-auto">
          <input type="checkbox" checked={draft.automatic} onChange={() => setDraft(toggleAutomatic(draft, roster))} />
          {t("ds.ac.automatic")}
        </label>
        <SearchPeople rows={rows} query={query} folder={folder} filter={filter} onQuery={setQuery} onFolder={setFolder} />
        <div className="dx-tabs">
          {filters.map(([id, name, count]) => <button key={id} type="button" aria-pressed={filter === id} onClick={() => setFilter(id)}>{name}<small>{count}</small></button>)}
        </div>
        <div className="dx-bulk">
          <span>{t("ds.ac.matches", { n: shown.length })}</span>
          {filtered ? !!shown.length && <button type="button" className="link"
            onClick={() => setDraft(changeMembers(draft, shown.map((row) => row.id), !allShown))}>
            {t(allShown ? "ds.ac.removeMatches" : "ds.ac.addMatches", { n: shown.length })}
          </button> : <div className="dx-actions">
            <button type="button" className="link" disabled={draft.automatic && !draft.exceptions.length}
              onClick={() => setDraft({ automatic: true, exceptions: [] })}>{t("ds.ac.grantAll")}</button>
            <button type="button" className="link" disabled={!draft.automatic && !draft.exceptions.length}
              onClick={() => setDraft({ automatic: false, exceptions: [] })}>{t("ds.ac.revokeAll")}</button>
          </div>}
        </div>
        <PeopleList key={JSON.stringify([query, folder, filter])} rows={shown} render={(row) => (
          <label className="dx-person" key={row.id}><Person row={row} />
            <input type="checkbox" checked={selected.has(row.id)}
              onChange={(e) => setDraft(changeMembers(draft, [row.id], e.target.checked))} />
          </label>
        )} />
      </>}
      <div className="dx-save">
        <div className="dx-between"><b>{scope}</b>
          <button type="button" className="link" aria-expanded={expanded} onClick={() => setExpanded(!expanded)}>{t("ds.ac.limits")}<ChevronDown size={14} /></button>
        </div>
        {expanded && <div className="dx-limits">{limits}</div>}
        <div className="dx-between">
          <span className="small muted" aria-live="polite">{changed ? added.length || removed.length ? impact : t("ds.ac.autoChanged") : t("ds.ac.unchanged")}</span>
          <div className="dx-actions">
            <button type="button" className="btn" disabled={saving} onClick={() => review ? setReview(false) : void close()}>
              {t(review ? "common.back" : "common.cancel")}
            </button>
            <button type="button" className="btn pri" disabled={saving || !changed} onClick={() => review ? void save() : setReview(true)}>
              {t(review ? "ds.ac.confirm" : "ds.ac.review")}
            </button>
          </div>
        </div>
      </div>
    </div>
  </Dialog>;
}

import { Suspense, useEffect, useMemo, useRef, useState, type PointerEvent } from "react";
import { ChevronDown, ChevronUp, Maximize2, Minimize2, Plus, SquareTerminal, Trash2, Unplug, RefreshCw } from "lucide-react";
import { API } from "../api";
import { t } from "../i18n";
import type { Remote } from "../lib/ssh";
import { lazyRetry } from "../lib/chunks";
import { toastError } from "../store";
import { confirmDialog } from "./Confirm";

const TerminalTab = lazyRetry(() => import("./TerminalTab").then((m) => ({ default: m.TerminalTab })));
const slots = ["1", "2", "3", "4"];
type Props = {
  remote: Remote;
  session: string;
  cwd: string;
  working: boolean;
  full: boolean;
  setFull: (value: boolean) => void;
};

function remembered(key: string) {
  try { return sessionStorage.getItem(key); } catch { return null; }
}

export default function TerminalDock({ remote, session, cwd, working, full, setFull }: Props) {
  const key = "crewbase.terminal." + remote.id;
  const dock = useRef<HTMLDivElement>(null);
  const [height, setHeight] = useState(() => Math.max(25, Math.min(78, Number(remembered("crewbase.sshHeight")) || 42)));
  const [paths, setPaths] = useState<Record<string, string>>({});
  const [active, setActive] = useState("");
  const [loaded, setLoaded] = useState(false);
  const [open, setOpen] = useState(() => remembered(key) !== "hidden");
  const [stopping, setStopping] = useState(false);

  useEffect(() => {
    if (remote.state) return;
    let alive = true;
    const sync = async () => {
      try {
        const live = await API.sshTerminals(remote, session);
        if (!alive) return;
        const existing = Object.fromEntries(Object.entries(live).map(([id, st]) => [id, st.cwd || remote.dir]));
        if (!loaded) {
          const last = remembered(key);
          if (remote.revision) {
            try {
              const saved = JSON.parse(remembered(key + ".paths") || "{}");
              for (const slot of slots) {
                const path = saved[slot];
                if (typeof path === "string" && (path === remote.dir || path.startsWith(remote.dir.replace(/\/$/, "") + "/"))) {
                  existing[slot] = path;
                }
              }
            } catch { /* Fall back to live terminal paths. */ }
          }
          if (last !== "hidden" && !Object.keys(existing).length && (last === null || remote.revision)) {
            existing[last && slots.includes(last) ? last : "1"] = remote.dir;
          }
          setActive(last && existing[last] ? last : Object.keys(existing)[0] || "");
          setPaths(existing);
          setLoaded(true);
          if (!Object.keys(existing).length) setOpen(false);
        } else {
          setPaths((prev) => {
            const next = remote.persistent ? { ...existing, ...prev } : { ...prev, ...existing };
            if (!live.agent && active !== "agent") delete next.agent;
            return next;
          });
        }
      } catch (e) {
        if (alive && !loaded && !remote.login) { setOpen(false); toastError(e); }
      }
    };
    void sync();
    const interval = working ? window.setInterval(sync, 2000) : undefined;
    return () => { alive = false; window.clearInterval(interval); };
  }, [remote, session, key, loaded, working, active]);

  useEffect(() => {
    if (!loaded) return;
    try {
      sessionStorage.setItem(key, open ? active : "hidden");
      sessionStorage.setItem(key + ".paths", JSON.stringify(paths));
    } catch { /* storage disabled */ }
  }, [active, key, loaded, open, paths]);

  useEffect(() => {
    try { sessionStorage.setItem("crewbase.sshHeight", String(height)); } catch { /* storage disabled */ }
  }, [height]);

  const path = paths[active];
  const ssh = useMemo(() => ({ remote: remote.id, session, terminal: active, path }), [remote.id, session, active, path]);
  const free = slots.find((id) => !paths[id]);
  const start = () => {
    if (!free) return;
    setPaths((prev) => ({ ...prev, [free]: cwd }));
    setActive(free);
    setOpen(true);
  };
  const toggle = () => {
    if (!active) return start();
    setFull(false);
    setOpen(!open);
  };
  const stop = async () => {
    if (!active || stopping || !await confirmDialog(t("term.killConfirm"))) return;
    setStopping(true);
    try {
      await API.sshTerminals(remote, session, active);
      const next = { ...paths };
      delete next[active];
      const id = Object.keys(next)[0] || "";
      setPaths(next);
      setActive(id);
      if (!id) { setFull(false); setOpen(false); }
    } catch (e) { toastError(e); }
    finally { setStopping(false); }
  };
  const resize = (e: PointerEvent<HTMLDivElement>) => {
    if (!e.currentTarget.hasPointerCapture(e.pointerId)) return;
    const box = dock.current?.parentElement?.getBoundingClientRect();
    if (box) setHeight(Math.max(25, Math.min(78, 100 * (box.bottom - e.clientY) / box.height)));
  };
  return (
    <div ref={dock} className={"ssh-dock" + (open ? " expanded" : "") + (full ? " maximized" : "")}
      style={open && !full ? { height: height + "%" } : undefined}>
      {open && !full && <div className="ssh-split" role="separator" aria-label={t("panel.resize")} aria-orientation="horizontal"
        aria-valuemin={25} aria-valuemax={78} aria-valuenow={Math.round(height)} tabIndex={0}
        onKeyDown={(e) => {
          if (e.key === "ArrowUp" || e.key === "ArrowDown") {
            e.preventDefault();
            setHeight(Math.max(25, Math.min(78, height + (e.key === "ArrowUp" ? 5 : -5))));
          }
        }} onDoubleClick={() => setHeight(42)}
        onPointerDown={(e) => e.currentTarget.setPointerCapture(e.pointerId)} onPointerMove={resize} />}
      <div className="ssh-dock-head">
        <button className="ssh-toggle" onClick={toggle} disabled={!loaded} aria-expanded={open}
          title={t(open ? "term.collapse" : "term.expand")}><SquareTerminal size={15} />{t("panel.terminal")}</button>
        <div className="ssh-slots">
          {Object.keys(paths).map((id) => <button type="button" key={id} className="ib" title={paths[id]}
            aria-pressed={open && active === id} onClick={() => { setActive(id); setOpen(true); }}>
            {id === "agent" ? "Agent" : id}
          </button>)}
        </div>
        {free && <button className="ib" title={t("term.new", { path: cwd })} disabled={!loaded || !!remote.state} onClick={start}><Plus size={15} /></button>}
        {open && active && <button className="ib" title={t("term.kill")} disabled={stopping || !!remote.state} onClick={stop}><Trash2 size={14} /></button>}
        {open && <button className="ib" title={t(full ? "term.restore" : "term.max")} onClick={() => setFull(!full)}>
          {full ? <Minimize2 size={14} /> : <Maximize2 size={14} />}</button>}
        <button className="ib" onClick={toggle} disabled={!loaded} title={t(open ? "term.collapse" : "term.expand")}>
          {open ? <ChevronDown size={16} /> : <ChevronUp size={16} />}</button>
      </div>
      {open && remote.state && <div className="ssh-connection-note" role="status">
        {remote.state === "reconnecting" ? <RefreshCw size={20} /> : <Unplug size={20} />}
        <b>{t(remote.state === "reconnecting" ? "run.retrying" : "run.disconnected")}</b>
        {t(remote.state === "reconnecting" ? remote.persistent ? "run.reattachNote" : "run.reconnectNote" : "run.offlineHelp")}
      </div>}
      {open && active && !remote.state && <Suspense fallback={<span className="spin sm" />}>
        <TerminalTab key={active + ":" + (remote.revision ?? 0)} agent={{ id: remote.agent, workspace: path }} ssh={ssh} />
      </Suspense>}
    </div>
  );
}

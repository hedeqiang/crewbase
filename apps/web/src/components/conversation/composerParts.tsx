import { useCallback, useEffect, useRef, useState } from "react";
import { Check, ChevronDown, ChevronRight, ChevronLeft, CornerLeftUp, Folder, FolderOpen, GitBranch, Clock, Undo2, Shield, ShieldAlert, Hand, ListPlus, ChevronUp, CornerDownRight, X } from "lucide-react";
import { API, desktop, type AgentView, type WorktreeMode } from "../../api";
import { t } from "../../i18n";
import { isComposing } from "../../ime";
import { copyText } from "../../clipboard";
import { refreshAgent, setState, toast, toastError } from "../../store";
import { shortPath, dirName, recentDirs, rememberDir, tailPath } from "./util";
import { errMsg, errStatus } from "../../lib/errors";

/** Folders on the host, one level at a time (no native picker here). */
export function DirBrowser({ start, busy, onPick, onBack }: { start: string; busy: boolean; onPick: (dir: string) => void; onBack: () => void }) {
  const [at, setAt] = useState<{ path: string; parent: string; home: string; dirs: { name: string; path: string }[] } | null>(null);
  const [err, setErr] = useState("");
  const [typed, setTyped] = useState("");
  const seq = useRef(0);
  // fast clicks: only the newest folder counts
  const go = useCallback((p?: string): Promise<void> => {
    const n = ++seq.current;
    return API.browseDirs(p).then(
      (r) => {
        if (n !== seq.current) return;
        setAt(r);
        setErr("");
      },
      (e: unknown) => {
        if (n !== seq.current) return;
        if (errStatus(e) === 404 && p) return void go(); // the folder is gone: start at home
        setErr(errStatus(e) === 403 ? t("dir.browseOwner") : errMsg(e));
      },
    );
  }, []);
  useEffect(() => {
    void go(start || undefined);
  }, [go, start]);
  const atHome = at && at.path === at.home;
  return (
    <div className="dirbrowse">
      <div className="dbhead">
        <button className="ix" type="button" aria-label={t("ap.back")} onClick={onBack}>
          <ChevronLeft size={15} />
        </button>
        <span className="mono g" title={at?.path}>
          {at ? tailPath(shortPath(at.path)) : "…"}
        </span>
        {at && !atHome && (
          <button className="btn sm ghost" type="button" disabled={busy} onClick={() => onPick(at.path)}>
            {t("dir.useHere")}
          </button>
        )}
      </div>
      <form
        className="dirtype"
        onKeyDown={(e) => {
          if (isComposing(e) && e.key === "Enter") e.preventDefault();
        }}
        onSubmit={(e) => {
          e.preventDefault();
          const v = typed.trim();
          if (v && !busy) onPick(v);
        }}
      >
        <input className="fi sm mono" value={typed} spellCheck={false} autoComplete="off" onChange={(e) => setTyped(e.target.value)} placeholder={t("dir.pathPh")} />
        <button className="btn sm" type="submit" disabled={busy || !typed.trim()}>
          {t("dir.useShort")}
        </button>
      </form>
      {err && <p className="small errt" style={{ margin: "6px 9px" }}>{err}</p>}
      <div className="dblist" key={at?.path}>
        {at && !atHome && at.parent && (
          <button className="mi" type="button" onClick={() => void go(at.parent)}>
            <CornerLeftUp size={15} />
            <span className="g">{t("dir.up")}</span>
          </button>
        )}
        {at?.dirs.map((x) => (
          <div key={x.path} className="dbrow">
            <button className="mi" type="button" title={t("dir.open")} onClick={() => void go(x.path)}>
              <Folder size={15} />
              <span className="g">{x.name}</span>
              <ChevronRight size={13} className="muted" />
            </button>
            <button className="btn sm dbuse" type="button" disabled={busy} onClick={() => onPick(x.path)}>
              {t("dir.useShort")}
            </button>
          </div>
        ))}
        {at && at.dirs.length === 0 && <p className="small muted" style={{ margin: "6px 9px" }}>{t("dir.noSub")}</p>}
      </div>
    </div>
  );
}

/** The composer's folder menu: where this agent works (a project folder
 *  or its own workspace). */
export function DirMenu({ agent, onDone }: { agent: AgentView; onDone: () => void }) {
  const [busy, setBusy] = useState(false);
  const [browsing, setBrowsing] = useState(false);
  const [typed, setTyped] = useState("");
  const d = desktop();
  const project = agent.projectRoot || agent.sharedWorkspace || "";
  const effectiveWT: "isolated" | "shared" =
    agent.worktreeMode === "isolated" || agent.worktreeMode === "shared"
      ? agent.worktreeMode
      : agent.localAgent
        ? "isolated"
        : "shared";
  const choose = async (dir: string) => {
    setBusy(true);
    try {
      const a = await API.setProjectDir(agent.id, dir);
      setState((s) => ({ agents: { ...s.agents, [a.id]: a } }));
      if (dir) rememberDir(a.projectRoot || dir);
      toast(dir ? t("dir.set", { dir: shortPath(a.workspace) }) : t("dir.reset"));
      onDone();
    } catch (e) {
      toastError(e);
    } finally {
      setBusy(false);
    }
  };
  const setWTMode = async (mode: WorktreeMode) => {
    setBusy(true);
    try {
      const a = await API.patchAgent(agent.id, { worktreeMode: mode });
      setState((s) => ({ agents: { ...s.agents, [a.id]: a } }));
      toast(t(mode === "isolated" ? "la.wtSetIsolated" : "la.wtSetShared"));
    } catch (e) {
      toastError(e);
    } finally {
      setBusy(false);
    }
  };
  // the system's folder picker in the desktop app; elsewhere (a browser,
  // the relay) a folder browser served by the host
  const pick = async () => {
    if (!d?.pickFolder) return setBrowsing(true);
    const dir = await d.pickFolder(project || undefined).catch(() => "");
    if (dir) await choose(dir);
  };
  if (browsing) return <DirBrowser start={project || ""} busy={busy} onPick={(dir) => void choose(dir)} onBack={() => setBrowsing(false)} />;
  const recents = recentDirs().filter((x) => x !== project);
  return (
    <>
      <div className="mlbl">{t("dir.title", { name: agent.name })}</div>
      <button
        className="mi"
        type="button"
        title={t("comp.copyPath")}
        onClick={() => void copyText(agent.workspace).then((ok) => toast(ok ? t("comp.copied") : t("msg.copyFailed")))}
      >
        <Folder size={16} />
        <span className="g">
          {project ? dirName(project, true) + (agent.worktreeBranch ? ` · ${agent.worktreeBranch}` : "") : t("dir.default")}
          <span className="mono">{shortPath(agent.workspace)}</span>
        </span>
        <span className="ck">
          <Check size={14} />
        </span>
      </button>
      {project && (
        <>
          <div className="mlbl">{t("la.wtGroup")}</div>
          <button className="mi" type="button" disabled={busy} onClick={() => void setWTMode("isolated")}>
            <GitBranch size={16} />
            <span className="g">
              {t("la.wtIsolated")}
              <span>{agent.worktreeBranch ? `${agent.worktreeBranch} · ${t("la.wtIsolatedDesc")}` : t("la.wtIsolatedDesc")}</span>
            </span>
            <span className="ck">{effectiveWT === "isolated" && <Check size={14} />}</span>
          </button>
          <button className="mi" type="button" disabled={busy} onClick={() => void setWTMode("shared")}>
            <FolderOpen size={16} />
            <span className="g">
              {t("la.wtShared")}
              <span>{t("la.wtSharedDesc")}</span>
            </span>
            <span className="ck">{effectiveWT === "shared" && <Check size={14} />}</span>
          </button>
          <hr />
        </>
      )}
      {recents.map((r) => (
        <button key={r} className="mi" type="button" disabled={busy} onClick={() => void choose(r)}>
          <Clock size={16} />
          <span className="g">
            {dirName(r, true)}
            <span className="mono">{shortPath(r)}</span>
          </span>
        </button>
      ))}
      <hr />
      <button className="mi" type="button" disabled={busy} onClick={() => void pick()}>
        <FolderOpen size={16} />
        <span className="g">{t("dir.pick")}</span>
      </button>
      <form
        className="dirtype"
        onKeyDown={(e) => {
          if (isComposing(e) && e.key === "Enter") e.preventDefault();
        }}
        onSubmit={(e) => {
          e.preventDefault();
          const v = typed.trim();
          if (v && !busy) void choose(v);
        }}
      >
        <input className="fi sm mono" value={typed} spellCheck={false} autoComplete="off" onChange={(e) => setTyped(e.target.value)} placeholder={t("dir.pathPh")} />
        <button className="btn sm" type="submit" disabled={busy || !typed.trim()}>
          {t("dir.useShort")}
        </button>
      </form>
      {project && (
        <button className="mi" type="button" disabled={busy} onClick={() => void choose("")}>
          <Undo2 size={16} />
          <span className="g">
            {t("dir.back")}
            <span>{t("dir.backDesc")}</span>
          </span>
        </button>
      )}
      <p className="small" style={{ margin: "4px 9px 6px" }}>
        {t("dir.note")}
      </p>
    </>
  );
}


/** A run mode's icon: hand (每次询问), shield (沙箱自动), shield with a mark (完全权限). */
export function ModeIcon({ mode, size }: { mode: string; size: number }) {
  return mode === "ask" || mode === "read-only" ? <Hand size={size} /> : mode === "host" ? <ShieldAlert size={size} /> : <Shield size={size} />;
}

/** The messages waiting for the running turn (排队), above the composer:
 *  sooner / later, 插话 (join the turn now) and cancel. */
export function QueueStack({ agent, session, busy }: { agent: AgentView; session: string; busy: boolean }) {
  const items = agent.queue.filter((q) => q.session === session && !q.from);
  if (!items.length) return null;
  // an input the daemon no longer has queued (claimed, or gone) answers
  // 404: the queue shown was out of date, so read it again, no error
  const act = (p: Promise<unknown>) =>
    void p.catch((e) => {
      if (e?.status === 404) void refreshAgent(agent.id);
      else toastError(e);
    });
  const all = agent.queue;
  return (
    <div className="qstack" aria-label={t("chat.queue", { n: items.length })}>
      <div className="qshd small">
        <ListPlus size={13} />
        {t("qs.head", { n: items.length })}
      </div>
      {items.map((q) => {
        const at = all.findIndex((x) => x.id === q.id);
        const canSteer = busy && !q.acceptanceCriteria?.length && !q.deliverables?.length;
        const joining = !q.queue && canSteer;
        return (
          <div className="qsrow" key={q.id}>
            <span className="qstx">{q.text || t("qs.attach")}</span>
            {joining ? (
              <span className="small muted qsj">{t("qs.joining")}</span>
            ) : (
              <>
                <button className="ix" type="button" disabled={at <= 0} aria-label={t("qs.up")} title={t("qs.up")} onClick={() => act(API.moveInput(agent.id, q.id, -1))}>
                  <ChevronUp size={14} />
                </button>
                <button className="ix" type="button" disabled={at >= all.length - 1} aria-label={t("qs.down")} title={t("qs.down")} onClick={() => act(API.moveInput(agent.id, q.id, 1))}>
                  <ChevronDown size={14} />
                </button>
                {canSteer && (
                  <button
                    className="btn sm qssteer"
                    type="button"
                    title={t("steer.nowTitle")}
                    onClick={() => act(API.steer(agent.id, q.id).then(() => toast(t("steer.sent", { name: agent.name }))))}
                  >
                    <CornerDownRight size={13} />
                    {t("steer.now")}
                  </button>
                )}
              </>
            )}
            <button className="ix" type="button" aria-label={t("panel.queueCancel")} title={t("panel.queueCancel")} onClick={() => act(API.cancelInput(agent.id, q.id))}>
              <X size={14} />
            </button>
          </div>
        );
      })}
    </div>
  );
}

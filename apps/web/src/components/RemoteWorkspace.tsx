import { useEffect, useRef, useState } from "react";
import { ArrowUp, Check, ChevronRight, FileCode2, FilePlus2, Folder, FolderOpen, PanelRightClose, RefreshCw, Save, SquareTerminal, X } from "lucide-react";
import { API } from "../api";
import { t } from "../i18n";
import { editorTab, remoteDrafts as drafts, setSSH, type Remote, type RemoteEntry, type RemoteFile, type RemoteDraft as Draft } from "../lib/ssh";
import { draftKey, sshProfile, readMachines, rememberMachine, writeMachines } from "../lib/machines";
import { setState, toast, useStore } from "../store";
import { confirmTerminalExit } from "./confirmTerminalExit";
import SSHTerminalDock from "./SSHTerminalDock";
import { Dialog, DialogTitle } from "./Dialog";
import { confirmDialog } from "./Confirm";
import "../styles/remoteWorkspace.css";

const join = (dir: string, name: string) => dir ? dir + "/" + name : name;

// Serialize local snapshots so a slow update cannot resurrect a discarded draft.
const pending = new Map<string, Promise<void>>();
function snapshot(remote: Remote, session: string, tab: string, draft: Draft | null) {
  if (!tab || remote.state === "failed") return;
  const id = remote.id;
  const prev = pending.get(id) ?? Promise.resolve();
  const next = prev.then(async () => {
    if (pending.get(id) === next) await API.sshDraft(remote, session, tab, draft);
  }).catch(() => {
    if (draft && pending.get(id) === next && drafts.get(draftKey(session, remote)) === draft) {
      toast(t("run.draftLocal"), "error");
    }
  })
    .finally(() => { if (pending.get(id) === next) pending.delete(id); });
  pending.set(id, next);
}

export default function RemoteWorkspace({ remote, session }: { remote: Remote; session: string }) {
  const key = draftKey(session, remote);
  const [tab] = useState(editorTab);
  const [file, setFile] = useState<Draft | null>(() => drafts.get(key) ?? null);
  const [review, setReview] = useState<RemoteFile | null>(null);
  const [saving, setSaving] = useState(false);
  const latest = useRef(file);
  const touched = useRef(false);
  const timer = useRef<number | undefined>(undefined);
  const [saveError, setSaveError] = useState("");
  const [dir, setDir] = useState(() => file?.path.split("/").slice(0, -1).join("/") || "");
  const [entries, setEntries] = useState<RemoteEntry[] | null>(null);
  const [revision, refresh] = useState(0);
  const [creating, setCreating] = useState(false);
  const [full, setFull] = useState(false);
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);
  const agent = useStore((s) => s.agents[remote.agent]);
  const locked = agent?.status === "running" || agent?.status === "waiting" || !!agent?.queue.length;
  const wasLocked = useRef(locked);
  const lastConnection = useRef(remote.revision);
  const dirty = file && (!file.version || file.text !== file.content);
  const cwd = dir ? remote.dir.replace(/\/$/, "") + "/" + dir : remote.dir;
  const update = (next: Draft | null) => {
    touched.current = true;
    latest.current = next;
    const hadDraft = drafts.has(key);
    const changed = next && (!next.version || next.text !== next.content);
    window.clearTimeout(timer.current);
    if (changed) {
      drafts.set(key, next);
      if (!hadDraft) snapshot(remote, session, tab, next);
      else timer.current = window.setTimeout(() => snapshot(remote, session, tab, next), 250);
    } else {
      drafts.delete(key);
      setSaveError("");
      if (hadDraft) snapshot(remote, session, tab, null);
    }
    setFile(next);
  };
  useEffect(() => {
    if (!tab || touched.current) return;
    const existing = drafts.get(key);
    if (existing) {
      snapshot(remote, session, tab, existing);
      return;
    }
    let active = true;
    void Promise.resolve(pending.get(remote.id)).then(() => API.sshDraft(remote, session, tab)).then((draft) => {
      if (!draft || !active || touched.current) return;
      drafts.set(key, draft);
      latest.current = draft;
      setFile(draft);
      setDir(draft.path.split("/").slice(0, -1).join("/"));
      toast(t("run.restoreDraft"));
    }).catch(() => { /* The service may be restarting. */ });
    return () => { active = false; };
  }, [remote, session, key, tab]);
  useEffect(() => {
    const flush = () => {
      window.clearTimeout(timer.current);
      const draft = drafts.get(key);
      if (draft) snapshot(remote, session, tab, draft);
    };
    const onHide = () => { if (document.hidden) flush(); };
    document.addEventListener("visibilitychange", onHide);
    return () => {
      document.removeEventListener("visibilitychange", onHide);
      flush();
    };
  }, [key, remote, session, tab]);
  useEffect(() => {
    const ctl = new AbortController();
    if (remote.state) return;
    const restored = lastConnection.current !== remote.revision;
    lastConnection.current = remote.revision;
    if (restored) setError("");
    const finished = restored || (wasLocked.current && !locked);
    wasLocked.current = locked;
    if (file && !dirty && finished) {
      API.ssh(remote, session, "read", { path: file.path }, ctl.signal).then(({ content, version }) => {
        if (!ctl.signal.aborted && version !== file.version) setFile({ path: file.path, content, version, text: content });
      }).catch((e) => { if (!ctl.signal.aborted) setError(e.message); });
    } else if (!file) {
      API.ssh(remote, session, "list", { path: dir }, ctl.signal).then((r) => {
        if (!ctl.signal.aborted) setEntries(r.entries ?? []);
      }).catch((e) => { if (!ctl.signal.aborted) setError(e.message); });
    }
    return () => ctl.abort();
  }, [remote, session, file, dir, revision, locked, dirty]);

  async function perform(action: () => Promise<void>) {
    setError("");
    setBusy(true);
    try { await action(); }
    catch (e) { setError((e as Error).message); }
    finally { setBusy(false); }
  }

  function browse(path: string) {
    setCreating(false);
    setEntries(null);
    setError("");
    setDir(path);
  }

  function open(path: string) {
    void perform(async () => {
      if (dirty && !await confirmDialog(t("run.discard"))) return;
      const { content, version } = await API.ssh(remote, session, "read", { path });
      setCreating(false);
      update({ path, content, version, text: content });
    });
  }

  function compare() {
    if (!file || busy || remote.state) return;
    void perform(async () => {
      const { content, version } = await API.ssh(remote, session, "read", { path: file.path });
      if (content === file.text) {
        update({ ...file, content, version });
        toast(t("run.match"));
      } else setReview({ content, version });
    });
  }

  function save() {
    if (!file || !dirty || busy || remote.state) return;
    setSaving(true);
    setSaveError("");
    void perform(async () => {
      try {
        const text = file.content.includes("\r\n") ? file.text.replace(/\r?\n/g, "\r\n") : file.text;
        const { version } = await API.ssh(remote, session, "write", { path: file.path, content: text, version: file.version });
        const current = latest.current?.text ?? file.text;
        const edited = current !== file.text;
        update({ ...file, version, text: edited ? current : text, content: text });
        toast(t(edited ? "run.newEdits" : "run.saved"));
      } catch (e) {
        const message = (e as Error).message;
        setSaveError(/changed|removed|exist/.test(message) ? t("run.conflict") :
          /deadline|timeout|EOF|closed|disconnect|reset|lost|failed to fetch|broken pipe/i.test(message) ? t("run.checkSave") : message);
      } finally { setSaving(false); }
    });
  }

  function chooseRoot() {
    void perform(async () => {
      if (!await confirmTerminalExit(remote, session)) return;
      const machine = { ...sshProfile(remote), dir: cwd };
      const binding = await API.changeSSHRoot(remote, session, cwd);
      setSSH(session, { ...machine, ...binding, agent: remote.agent });
      writeMachines(rememberMachine(readMachines(), machine));
    });
  }

  return <section className="ssh-work">
    <header>
      <SquareTerminal size={17} /><strong title={remote.address}>{remote.address}</strong>
      <span className="ssh-status" data-state={remote.state} role="status"
        title={t(remote.state === "reconnecting" ? "run.retrying" : remote.state === "failed" ? "run.offlineHelp" : remote.persistent ? "run.keepHint" : "run.connected")}>
        {t(remote.state === "reconnecting" ? "run.retrying" : remote.state === "failed" ? "run.disconnected" : remote.persistent ? "run.tmuxLabel" : "run.sshLabel")}
      </span>
      <button className="ib" title={t("common.close")} onClick={() => setState({ panelOpen: false })}><PanelRightClose size={16} /></button>
    </header>
    <div className="ssh-browser" hidden={full}>
    <div className="ssh-path" title={cwd}><FolderOpen size={14} /><bdi dir="ltr">{cwd}</bdi></div>
    <div className="ssh-bar">
      {file ? <>
        <button className="ib" disabled={busy} title={t("common.close")} onClick={async () => {
          if (!dirty || await confirmDialog(t("run.discard"))) { update(null); setError(""); }
        }}><X size={15} /></button>
        <strong title={file.path}>{file.path.split("/").pop()}</strong>
        {dirty && !saving && <span className="ssh-dirty">{t("run.draft")}</span>}
        {dirty && (file.version || saveError) && <button className="btn ghost ssh-compare" disabled={busy || !!remote.state} onClick={compare}>{t("run.compare")}</button>}
        {!dirty && <button className="ib" disabled={busy || !!remote.state} title={t("run.refresh")} onClick={() => open(file.path)}><RefreshCw size={15} /></button>}
        <button className="btn pri" disabled={!dirty || busy || !!remote.state} onClick={save}>{saving ? <span className="spin sm" /> : <Save size={14} />}{t(saving ? "run.saving" : "common.save")}</button>
      </> : <>
        {dir && <button className="ib" title={t("run.up")} disabled={busy} onClick={() => browse(dir.split("/").slice(0,-1).join("/"))}><ArrowUp size={16} /></button>}
        <strong>{t("run.files")}</strong>
        {dir && <button className="btn" onClick={chooseRoot} disabled={locked || busy || !!remote.state}><Check size={14} />{t("run.root")}</button>}
        <button className="ib" disabled={busy} title={t("run.new")} onClick={() => setCreating(!creating)}><FilePlus2 size={16} /></button>
        <button className="ib" disabled={busy} title={t("run.refresh")} onClick={() => { setError(""); refresh(revision + 1); }}><RefreshCw size={15} /></button>
      </>}
    </div>
    {creating && <form className="ssh-create" onSubmit={(e) => {
      e.preventDefault();
      const name = String(new FormData(e.currentTarget).get("filename") ?? "").trim();
      if (!name || name.includes("/") || name === "." || name === ".." || entries?.some((entry) => entry.name === name)) {
        setError(t("run.badName"));
        return;
      }
      setCreating(false);
      setError("");
      update({ path: join(dir, name), content: "", text: "", version: "" });
    }}>
      <FileCode2 size={15} />
      <input autoFocus name="filename" autoComplete="off" placeholder={t("run.filename")} onKeyDown={(e) => { if (e.key === "Escape") setCreating(false); }} />
      <button className="ib" type="submit" title={t("run.new")}><Check size={15} /></button>
      <button className="ib" type="button" title={t("common.cancel")} onClick={() => setCreating(false)}><X size={15} /></button>
    </form>}
    {(saveError || error) && <div className="ssh-error" role="alert">{error || saveError}</div>}
    {file ? <textarea className="ssh-editor" aria-label={file.path} autoCapitalize="none" spellCheck={false}
      readOnly={busy && !saving} value={file.text} onChange={(e) => update({ ...file, text: e.target.value })}
      onKeyDown={(e) => { if ((e.ctrlKey || e.metaKey) && e.key === "s") { e.preventDefault(); save(); } }} />
      : <div className="ssh-list">
        {entries === null && !error && !remote.state && <p><span className="spin sm" /></p>}
        {entries?.length === 0 && !error && <p>{t("run.empty")}</p>}
        {entries?.map((e) => <button key={e.name} disabled={busy || !!remote.state} onClick={() => e.dir ? browse(join(dir, e.name)) : open(join(dir, e.name))}>
          {e.dir ? <Folder size={16} /> : <FileCode2 size={16} />}
          <span title={e.name}>{e.name}</span>
          {e.dir ? <ChevronRight size={14} /> : <small>{e.size < 1024 ? e.size + " B" : Math.ceil(e.size/1024) + " KB"}</small>}
        </button>)}
      </div>}
    </div>
    {file && review && <Dialog portal className="ssh-review" onClose={() => setReview(null)}>
      <div className="mhd">
        <DialogTitle>{t("run.compareTitle")}</DialogTitle>
        <button type="button" className="ib" aria-label={t("common.close")} onClick={() => setReview(null)}><X size={16} /></button>
      </div>
      <div className="mbd">
        <p className="mono">{file.path}</p>
        <div className="ssh-versions">
          <label>{t("run.remoteCopy")}<textarea readOnly value={review.content} spellCheck={false} /></label>
          <label>{t("run.myDraft")}<textarea data-autofocus spellCheck={false} autoCapitalize="none" value={file.text}
            onKeyDown={(e) => { if ((e.ctrlKey || e.metaKey) && e.key === "s") e.preventDefault(); }}
            onChange={(e) => update({ ...file, text: e.target.value })} /></label>
        </div>
        <p>{t("run.reviewHint")}</p>
        <div className="mft">
          <button type="button" className="btn" onClick={() => setReview(null)}>{t("common.close")}</button>
          <button type="button" className="btn pri" onClick={() => {
            update({ ...file, ...review });
            setSaveError("");
            setReview(null);
          }}>{t("run.reviewDone")}</button>
        </div>
      </div>
    </Dialog>}
    <SSHTerminalDock remote={remote} session={session} cwd={cwd} full={full} setFull={setFull} working={locked} />
  </section>;
}

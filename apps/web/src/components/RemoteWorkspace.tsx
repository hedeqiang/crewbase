import { useEffect, useRef, useState } from "react";
import { ArrowUp, Check, SquarePen, FileCode2, FilePlus2, RefreshCw, Save, Server, X } from "lucide-react";
import { FileGlyph, FileName } from "../lib/fileicons";
import { FileList } from "./FileMenu";
import { RemoteFileTree } from "./RemoteFileTree";
import { parentDir, toggleDir, treeAt } from "../lib/fileTree";
import { API, desktop } from "../api";
import { t } from "../i18n";
import { editorTab, remoteDrafts as drafts, setSSH, type Remote, type RemoteEntry, type RemoteFile, type RemoteDraft as Draft } from "../lib/ssh";
import { queueDraft, restoreDraft } from "../lib/sshDraft";
import { draftKey, sshProfile, readMachines, rememberMachine, writeMachines } from "../lib/machines";
import { toast, useStore } from "../store";
import { confirmTerminalExit } from "./confirmTerminalExit";
import SSHTerminalDock from "./SSHTerminalDock";
import { Dialog, DialogTitle } from "./Dialog";
import { confirmDialog } from "./Confirm";
import "../styles/remoteWorkspace.css";

const join = (dir: string, name: string) => dir ? dir + "/" + name : name;

function snapshot(remote: Remote, session: string, tab: string, draft: Draft | null) {
  queueDraft(remote, session, tab, draft, () => toast(t("run.draftLocal"), "error"));
}

type Props = {
  remote: Remote;
  session: string;
  visible: boolean;
  full: boolean;
  setFull: (value: boolean) => void;
};

// Delay the first SSH connection until the user visits files or terminal.
// Afterwards keep the editor, current directory and terminal alive together.
export default function RemoteWorkspace(props: Props) {
  const [visited, setVisited] = useState(props.visible);
  if (props.visible && !visited) setVisited(true);
  return visited ? <Workspace {...props} /> : null;
}

function Workspace({ remote, session, visible, full, setFull }: Props) {
  const key = draftKey(session, remote);
  const [tab] = useState(editorTab);
  const [file, setFile] = useState<Draft | null>(() => drafts.get(key) ?? null);
  const [review, setReview] = useState<RemoteFile | null>(null);
  const [saving, setSaving] = useState(false);
  const latest = useRef(file);
  const touched = useRef(false);
  const timer = useRef<number | undefined>(undefined);
  const [saveError, setSaveError] = useState("");
  const [tree, setTree] = useState(() => treeAt(parentDir(file?.path ?? "")));
  const { dir } = tree;
  const [entries, setEntries] = useState<RemoteEntry[] | null>(null);
  const [revision, refresh] = useState(0);
  const [creating, setCreating] = useState(false);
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
    void restoreDraft(remote, session, tab).then((draft) => {
      if (!draft || !active || touched.current) return;
      drafts.set(key, draft);
      latest.current = draft;
      setFile(draft);
      setTree(treeAt(parentDir(draft.path)));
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
    if (finished && !restored) refresh((n) => n + 1);
    if (file && !dirty && finished) {
      API.ssh(remote, session, "read", { path: file.path }, ctl.signal).then(({ content, version }) => {
        if (!ctl.signal.aborted && version !== file.version) setFile({ path: file.path, content, version, text: content });
      }).catch((e) => { if (!ctl.signal.aborted) setError(e.message); });
    }
    return () => ctl.abort();
  }, [remote, session, file, locked, dirty]);

  async function perform(action: () => Promise<void>) {
    setError("");
    setBusy(true);
    try { await action(); }
    catch (e) { setError((e as Error).message); }
    finally { setBusy(false); }
  }

  function browse(next: typeof tree) {
    setCreating(false);
    if (next.dir !== dir) setEntries(null);
    setError("");
    setTree(next);
  }

  function open(path: string) {
    void perform(async () => {
      if (dirty && !await confirmDialog(t("run.discard"))) return;
      const { content, version } = await API.ssh(remote, session, "read", { path });
      browse(treeAt(parentDir(path), tree.open));
      update({ path, content, version, text: content });
    });
  }

  const nativeEditor = desktop()?.editDocument;
  function editDraft() {
    if (!nativeEditor || !file || busy) return;
    void perform(async () => {
      const text = await nativeEditor({ path: file.path, text: file.text, mode: "draft" });
      if (text !== null && text !== file.text) update({ ...file, text });
    });
  }

  function compare() {
    if (!file || busy || remote.state) return;
    void perform(async () => {
      const { content, version } = await API.ssh(remote, session, "read", { path: file.path });
      if (content === file.text) {
        update({ ...file, content, version });
        toast(t("run.match"));
      } else if (nativeEditor) {
        try {
          const text = await nativeEditor({ path: file.path, text: file.text, mode: "compare", original: content });
          if (text !== null) {
            update({ path: file.path, content, version, text });
            setSaveError("");
          }
        } catch {
          setReview({ content, version });
        }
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
        if (!file.version) refresh((n) => n + 1);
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
      writeMachines(rememberMachine(readMachines(), machine, undefined, binding));
    });
  }

  return <section className="ssh-work" hidden={!visible}>
    <header>
      <span className="ssh-host-icon"><Server size={17} /></span>
      <div className="ssh-host">
        <strong title={remote.address}>{remote.address}</strong>
        <bdi dir="ltr" title={cwd}>{cwd}</bdi>
      </div>
      <span className="ssh-status" data-state={remote.state} role="status"
        title={t(remote.state === "reconnecting" ? "run.retrying" : remote.state === "failed" ? "run.offlineHelp" : remote.persistent ? "run.keepHint" : "run.connected")}>
        {t(remote.state === "reconnecting" ? "run.retrying" : remote.state === "failed" ? "run.disconnected" : remote.persistent ? "run.tmuxLabel" : "run.sshLabel")}
      </span>
    </header>
    <div className="ssh-browser" hidden={full}>
    <div className="ssh-bar">
      {file ? <>
        <button className="ib" disabled={busy} title={t("common.close")} onClick={async () => {
          if (!dirty || await confirmDialog(t("run.discard"))) { update(null); setError(""); }
        }}><X size={16} /></button>
        <FileGlyph path={file.path} />
        <strong title={file.path}><FileName name={file.path.split("/").pop() ?? file.path} /></strong>
        {dirty && !saving && <span className="ssh-dirty">{t("run.draft")}</span>}
        {dirty && (file.version || saveError) && <button className="btn ghost ssh-compare" disabled={busy || !!remote.state} onClick={compare}>{t("run.compare")}</button>}
        {nativeEditor && <button type="button" className="ib" disabled={busy} title={t("fx.native")} aria-label={t("fx.native")} onClick={editDraft}><SquarePen size={16} /></button>}
        {!dirty && <button className="ib" disabled={busy || !!remote.state} title={t("run.refresh")} onClick={() => open(file.path)}><RefreshCw size={16} /></button>}
        <button className="btn pri" disabled={!dirty || busy || !!remote.state} onClick={save}>{saving ? <span className="spin sm" /> : <Save size={15} />}{t(saving ? "run.saving" : "common.save")}</button>
      </> : <>
        {dir && <button className="ib" title={t("run.up")} disabled={busy} onClick={() => browse(treeAt(parentDir(dir), tree.open))}><ArrowUp size={16} /></button>}
        <strong className="ssh-dir" title={cwd}>{t("panel.files")}{entries && <span>{entries.length}</span>}</strong>
        {dir && <button className="btn" onClick={chooseRoot} disabled={locked || busy || !entries || !!remote.state}><Check size={14} />{t("run.root")}</button>}
        <button className="ib" disabled={busy || !entries} title={t("run.new")} aria-pressed={creating} onClick={() => setCreating(!creating)}><FilePlus2 size={16} /></button>
        <button className="ib" disabled={busy} title={t("run.refresh")} onClick={() => { setError(""); refresh(revision + 1); }}><RefreshCw size={16} /></button>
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
      <FileCode2 size={16} />
      <input autoFocus name="filename" autoComplete="off" placeholder={t("run.filename")} onKeyDown={(e) => { if (e.key === "Escape") setCreating(false); }} />
      <button className="ib" type="submit" title={t("run.new")}><Check size={16} /></button>
      <button className="ib" type="button" title={t("common.cancel")} onClick={() => setCreating(false)}><X size={16} /></button>
    </form>}
    {(saveError || error) && <div className="ssh-error" role="alert">{error || saveError}</div>}
    {file && <textarea className="ssh-editor" aria-label={file.path} autoCapitalize="none" spellCheck={false}
      readOnly={busy && !saving} value={file.text} onChange={(e) => update({ ...file, text: e.target.value })}
      onKeyDown={(e) => { if ((e.ctrlKey || e.metaKey) && e.key === "s") { e.preventDefault(); save(); } }} />}
    <FileList remote={remote} session={session} className="ssh-list" hidden={!!file} inactive={!visible || busy || !!remote.state}>
      <RemoteFileTree remote={remote} session={session} tree={tree} busy={busy}
        revision={revision} onEntries={setEntries} onMissing={(parent) => browse(treeAt(parent, tree.open))}
        onToggle={(path) => browse(toggleDir(tree, path))} onOpen={open} />
    </FileList>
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

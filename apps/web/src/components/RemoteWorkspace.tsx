import { useEffect, useRef, useState } from "react";
import { ArrowUp, Check, ChevronRight, FileCode2, FilePlus2, Folder, PanelRightClose, Play, RefreshCw, Save, SquareTerminal, X } from "lucide-react";
import { API } from "../api";
import { t } from "../i18n";
import { remoteDrafts as drafts, setSSH, type Remote, type RemoteEntry, type RemoteDraft as Draft } from "../lib/ssh";
import { readMachines, rememberMachine, writeMachines } from "../lib/machines";
import { setState, toast, useStore } from "../store";
import { confirmDialog } from "./Confirm";
import "../styles/remoteWorkspace.css";

const join = (dir: string, name: string) => dir ? dir + "/" + name : name;

export default function RemoteWorkspace({ remote, session }: { remote: Remote; session: string }) {
  const [file, setFile] = useState<Draft | null>(() => drafts.get(remote.id) ?? null);
  const [dir, setDir] = useState(() => file?.path.split("/").slice(0, -1).join("/") || "");
  const [entries, setEntries] = useState<RemoteEntry[] | null>(null);
  const [revision, refresh] = useState(0);
  const [creating, setCreating] = useState(false);
  const [command, setCommand] = useState("");
  const [output, setOutput] = useState("");
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);
  const agent = useStore((s) => s.agents[remote.agent]);
  const locked = agent?.status === "running" || agent?.status === "waiting" || !!agent?.queue.length;
  const wasLocked = useRef(locked);
  const dirty = file && (!file.version || file.text !== file.content);
  const cwd = dir ? remote.dir.replace(/\/$/, "") + "/" + dir : remote.dir;
  const update = (next: Draft | null) => {
    if (next && (!next.version || next.text !== next.content)) drafts.set(remote.id, next);
    else drafts.delete(remote.id);
    setFile(next);
  };
  useEffect(() => {
    const ctl = new AbortController();
    const finished = wasLocked.current && !locked;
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
    setOutput("");
  }

  function open(path: string) {
    void perform(async () => {
      if (dirty && !await confirmDialog(t("run.discard"))) return;
      const { content, version } = await API.ssh(remote, session, "read", { path });
      setCreating(false);
      update({ path, content, version, text: content });
    });
  }

  function save() {
    if (!file || !dirty || busy) return;
    void perform(async () => {
      const text = file.content.includes("\r\n") ? file.text.replace(/\r?\n/g, "\r\n") : file.text;
      const { version } = await API.ssh(remote, session, "write", { path: file.path, content: text, version: file.version });
      update({ ...file, version, text, content: text });
      toast(t("run.saved"));
    });
  }

  function chooseRoot() {
    void perform(async () => {
      const machine = { kind: "ssh" as const, address: remote.address, port: remote.port, name: remote.name, dir: cwd };
      const binding = await API.connectSSH(remote.agent, session, machine);
      setSSH(session, { ...machine, ...binding, agent: remote.agent });
      writeMachines(rememberMachine(readMachines(), machine));
    });
  }

  return <section className="ssh-work">
    <header>
      <SquareTerminal size={17} /><strong title={remote.address}>{remote.address}</strong>
      <span>SSH</span>
      <button className="ib" title={t("common.close")} onClick={() => setState({ panelOpen: false })}><PanelRightClose size={16} /></button>
    </header>
    <div className="ssh-path" title={cwd}>{cwd}</div>
    <div className="ssh-bar">
      {file ? <>
        <button className="ib" disabled={busy} title={t("common.close")} onClick={async () => {
          if (!dirty || await confirmDialog(t("run.discard"))) { update(null); setError(""); }
        }}><X size={15} /></button>
        <strong title={file.path}>{dirty && "● "}{file.path.split("/").pop()}</strong>
        <button className="ib" disabled={busy || !file.version} title={t("run.refresh")} onClick={() => open(file.path)}><RefreshCw size={15} /></button>
        <button className="btn pri" disabled={!dirty || busy} onClick={save}><Save size={14} />{t("common.save")}</button>
      </> : <>
        {dir && <button className="ib" title={t("run.up")} disabled={busy} onClick={() => browse(dir.split("/").slice(0,-1).join("/"))}><ArrowUp size={16} /></button>}
        <strong>{t("run.files")}</strong>
        {dir && <button className="btn" onClick={chooseRoot} disabled={locked || busy}><Check size={14} />{t("run.root")}</button>}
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
    {error && <div className="ssh-error" role="alert">{error}</div>}
    {file ? <textarea className="ssh-editor" aria-label={file.path} autoCapitalize="none" spellCheck={false}
      readOnly={busy} value={file.text} onChange={(e) => update({ ...file, text: e.target.value })}
      onKeyDown={(e) => { if ((e.ctrlKey || e.metaKey) && e.key === "s") { e.preventDefault(); save(); } }} />
      : <div className="ssh-list">
        {entries === null && !error && <p><span className="spin sm" /></p>}
        {entries?.length === 0 && !error && <p>{t("run.empty")}</p>}
        {entries?.map((e) => <button key={e.name} disabled={busy} onClick={() => e.dir ? browse(join(dir, e.name)) : open(join(dir, e.name))}>
          {e.dir ? <Folder size={16} /> : <FileCode2 size={16} />}
          <span title={e.name}>{e.name}</span>
          {e.dir ? <ChevronRight size={14} /> : <small>{e.size < 1024 ? e.size + " B" : Math.ceil(e.size/1024) + " KB"}</small>}
        </button>)}
      </div>}
    {output && <pre className="ssh-output">{output}</pre>}
    <form className="ssh-command" onSubmit={(e) => {
      e.preventDefault();
      if (!command.trim() || busy) return;
      void perform(async () => {
        setOutput("$ " + command);
        const result = await API.ssh(remote, session, "exec", { path: dir, command });
        setOutput("$ " + command + "\n" + result.content + "\n" + t("run.exit", { code: result.code }));
        setCommand("");
        refresh(revision + 1);
      });
    }}>
      <SquareTerminal size={16} />
      <input spellCheck={false} autoComplete="off" value={command} disabled={busy} placeholder={t("run.command")} onChange={(e) => setCommand(e.target.value)} />
      <button className="ib" disabled={busy || !command.trim()} title={t("run.command")}>{busy ? <span className="spin sm"/> : <Play size={14} />}</button>
    </form>
  </section>;
}

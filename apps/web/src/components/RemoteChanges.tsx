import { useEffect, useRef, useState } from "react";
import { GitBranch, RefreshCw } from "lucide-react";
import { API } from "../api";
import { t } from "../i18n";
import type { Remote } from "../lib/ssh";
import { splitChanges, sshChangesCommand } from "../lib/sshChanges";
import "../styles/remoteWorkspace.css";

function Patch({ title, patch }: { title: string; patch: string }) {
  if (!patch) return null;
  return <>
    <b>{title}</b>{"\n"}
    {patch.split("\n").map((line, i) => (
      <span key={i} className={line.startsWith("+") ? "added" : line.startsWith("-") ? "removed" : undefined}>{line}{"\n"}</span>
    ))}
  </>;
}

export default function RemoteChanges({ remote, session }: { remote: Remote; session: string }) {
  const [changes, setChanges] = useState<ReturnType<typeof splitChanges> | null>(null);
  const [error, setError] = useState("");
  const [loading, setLoading] = useState(false);
  const request = useRef<AbortController | null>(null);
  useEffect(() => () => request.current?.abort(), []);

  async function load() {
    const ctl = new AbortController();
    request.current = ctl;
    setLoading(true);
    setError("");
    setChanges(null);
    try {
      const { code, content } = await API.ssh(remote, session, "exec", { command: sshChangesCommand }, ctl.signal);
      if (ctl.signal.aborted) return;
      if (code) setError(content.replaceAll("\0", "\n").trim() || t("run.gitError", { code }));
      else setChanges(splitChanges(content));
    } catch (e) {
      if (!ctl.signal.aborted) setError((e as Error).message);
    } finally {
      if (!ctl.signal.aborted) setLoading(false);
    }
  }

  return <section className="ssh-changes">
    <div className="ssh-path">
      <GitBranch size={16} />
      <bdi dir="ltr">{remote.address} · {remote.dir}</bdi>
      <button type="button" className="btn" disabled={loading || !!remote.state} onClick={load}>
        {loading ? <span className="spin sm" /> : <RefreshCw size={16} />}
        {t(changes ? "git.refresh" : "run.gitChanges")}
      </button>
    </div>
    {remote.state ? <p role="status">{t(remote.state === "failed" ? "run.disconnected" : "run.retrying")}</p>
      : !changes && <p className="muted">{t("run.gitHint")}</p>}
    {error && <div role="alert" className="ssh-error">{error}</div>}
    {changes && <pre>{changes.status}{"\n"}
      <Patch title={t("git.staged")} patch={changes.staged} />
      <Patch title={t("run.gitWork")} patch={changes.work} />
    </pre>}
  </section>;
}

import { Fragment, useEffect, useEffectEvent, useState } from "react";
import { ChevronRight } from "lucide-react";
import { FileRow } from "./FileMenu";
import { FileGlyph, FileName, treeIndent } from "../lib/fileicons";
import { API } from "../api";
import { t } from "../i18n";
import type { Remote, RemoteEntry } from "../lib/ssh";
import type { TreeLocation } from "../lib/fileTree";

type Props = {
  remote: Remote;
  session: string;
  tree: TreeLocation;
  busy: boolean;
  revision: number;
  onEntries: (entries: RemoteEntry[] | null) => void;
  onMissing: (parent: string) => void;
  onToggle: (path: string) => void;
  onOpen: (path: string) => void;
};

// Each expanded directory owns just its own listing. Collapsing a branch
// cancels outstanding reads without reloading the other branches.
export function RemoteFileTree({ path = "", depth = 0, ...props }: Props & { path?: string; depth?: number }) {
  const { remote, session, tree, busy, revision, onEntries, onMissing, onToggle, onOpen } = props;
  const [entries, setEntries] = useState<RemoteEntry[] | null>(null);
  const [error, setError] = useState("");
  const listed = useEffectEvent((items: RemoteEntry[]) => {
    setEntries(items);
    // A refresh can remove a selected folder. Fall back to the nearest
    // listed parent so subsequent actions don't target the deleted path.
    const prefix = path ? path + "/" : "";
    const child = tree.dir.startsWith(prefix) && tree.dir.slice(prefix.length).split("/")[0];
    if (child && !items.some((entry) => entry.dir && entry.name === child)) onMissing(path);
  });
  useEffect(() => {
    if (remote.state) return;
    const ctl = new AbortController();
    setError("");
    API.ssh(remote, session, "list", { path }, ctl.signal).then((result) => {
      if (!ctl.signal.aborted) listed(result.entries ?? []);
    }).catch((e) => {
      if (!ctl.signal.aborted) setError(e.message);
    });
    return () => ctl.abort();
  }, [remote, session, path, revision]);

  const current = tree.dir === path;
  useEffect(() => {
    if (current) onEntries(error ? null : entries);
  }, [current, entries, error, onEntries]);

  const style = treeIndent(depth);
  if (error) return <div className="ssh-error tree-note" role="alert" style={style}>{error}</div>;
  if (!entries) return remote.state ? null : <p className="tree-note" style={style}><span className="spin sm" /></p>;
  if (!entries.length) return <p className="tree-note" style={style}>{t("run.empty")}</p>;

  return entries.map((entry) => {
    const child = path ? path + "/" + entry.name : entry.name;
    const expanded = entry.dir && tree.open.has(child);
    const size = entry.size < 1024 ? entry.size + " B" : Math.ceil(entry.size / 1024) + " KB";
    return <Fragment key={child}>
      <FileRow path={child} type="button" className="file-row" style={style} disabled={busy || !!remote.state}
        aria-expanded={entry.dir ? expanded : undefined} aria-current={entry.dir && tree.dir === child ? "true" : undefined}
        aria-label={entry.name} title={entry.dir ? child : child + "\n" + size}
        onClick={() => entry.dir ? onToggle(child) : onOpen(child)}>
        {entry.dir ? <ChevronRight size={14} className="tree-chevron" /> : <FileGlyph path={child} />}
        {entry.dir ? <span className="g">{entry.name}</span> : <FileName className="g" name={entry.name} />}
      </FileRow>
      {expanded && <RemoteFileTree {...props} path={child} depth={depth + 1} />}
    </Fragment>;
  });
}

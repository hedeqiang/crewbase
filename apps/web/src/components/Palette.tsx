import "../styles/05b-palette.css";
import { leaveEditor } from "../lib/editorGuard";
import { keyLabel } from "../shortcuts";
import { isComposing } from "../ime";
import { useEffect, useLayoutEffect, useMemo, useRef, useState, type ReactNode } from "react";
import { Bot, Hash, ListChecks, Monitor, Search, Shield, Square, SunMoon, MessageSquare } from "lucide-react";
import { SidebarIcon } from "./SidebarIcon";
import { API, type SearchHit } from "../api";
import { t, type Key } from "../i18n";
import { ago, modeLabel } from "../format";
import { imRow, imRows, imSender } from "../lib/imSessions";
import { newChat, openDesk, openNewAgent, openSession, openSettings, sessionAgent, setState, setTheme, stopAgent, toast, useStore } from "../store";
import { Avatar } from "./Avatar";
import { SlotIcon, runCommand, useSlot } from "./UISlots";
import { DESK, availableSections, sectionKeywords, settingsSearchTab, SECTION_ICONS } from "./settings/nav";

interface Item {
  group: string;
  icon: ReactNode;
  title: string;
  sub?: string;
  keywords?: string[];
  staysInView?: boolean;
  /** highlight this in the title (a message found) */
  mark?: string;
  run: () => void;
}

/** text with each case-insensitive occurrence of m in <mark> */
function Marked({ text, m }: { text: string; m?: string }) {
  if (!m) return <>{text}</>;
  const low = text.toLowerCase();
  const out: ReactNode[] = [];
  let i = 0;
  for (let j = low.indexOf(m); j >= 0 && out.length < 20; j = low.indexOf(m, i)) {
    out.push(text.slice(i, j), <mark key={j}>{text.slice(j, j + m.length)}</mark>);
    i = j + m.length;
  }
  out.push(text.slice(i));
  return <>{out}</>;
}

export function Palette() {
  const open = useStore((s) => s.palette);
  if (!open) return null;
  return <PaletteInner />;
}

function PaletteInner() {
  const agents = useStore((s) => s.agents);
  const sessions = useStore((s) => s.sessions);
  const summaries = useStore((s) => s.summaries);
  const team = useStore((s) => s.team);
  const approvals = useStore((s) => s.approvals);
  const current = useStore((s) => s.current);
  const theme = useStore((s) => s.theme);
  const [q, setQ] = useState("");
  const [sel, setSel] = useState(0);
  const inp = useRef<HTMLInputElement>(null);
  const listRef = useRef<HTMLDivElement>(null);
  const close = () => setState({ palette: false });
  const paletteCmds = useSlot("palette.command");

  const manage = useStore((s) => s.tier === "desktop");
  const docs = useStore((s) => !!s.agentDocs);
  const artifacts = useStore((s) => s.openArtifact);
  const artideck = useStore((s) => s.artideck);
  useLayoutEffect(() => {
    const previous = document.activeElement;
    inp.current?.focus();
    return () => {
      if (previous instanceof HTMLElement && previous.isConnected && document.activeElement?.closest(".palette")) previous.focus({ preventScroll: true });
    };
  }, []);

  // messages: asked from the daemon as the person types (a moment after)
  const [hits, setHits] = useState<{ q: string; list: SearchHit[]; failed?: boolean } | null>(null);
  const [attempt, setAttempt] = useState(0);
  const query = q.trim();
  const searchable = [...query].length >= 2;
  const pending = searchable && hits?.q !== query;
  const failed = hits?.q === query && hits.failed;
  useEffect(() => {
    if (!searchable) return;
    let active = true;
    const id = setTimeout(() => {
      API.search(query).then(
        (r) => { if (active) setHits({ q: query, list: r.hits ?? [] }); },
        () => { if (active) setHits({ q: query, list: [], failed: true }); },
      );
    }, 180);
    return () => {
      active = false;
      clearTimeout(id);
    };
  }, [query, searchable, attempt]);

  const items = useMemo(() => {
    const it: Item[] = [];
    const cur = sessionAgent(current);
    for (const a of Object.values(agents).filter((x) => !x.ephemeral))
      it.push({ group: t("pal.agents"), icon: <Avatar agent={a} size={20} />, title: a.name, sub: [a.role, a.folder].filter(Boolean).join(" · "), run: () => openSession(a.session) });
    for (const m of Object.values(sessions))
      if (m.kind === "channel") it.push({ group: t("pal.channels"), icon: <Hash size={16} />, title: m.title || m.id, keywords: ["# " + (m.title || m.id), "#" + (m.title || m.id)], sub: m.folder, run: () => openSession(m.id) });
    for (const r of approvals)
      it.push({
        group: t("pal.pending"),
        icon: <ListChecks size={16} />,
        title: t("appr.wants", { agent: agents[r.agent]?.name ?? r.agent, summary: r.summary || r.tool }),
        sub: r.reason,
        run: () => openSession(r.session),
      });
    for (const d of DESK) it.push({ group: t("desk.title"), icon: d.icon, title: t(d.title), run: () => openDesk(d.id) });
    for (const s of availableSections(manage, docs, artifacts, artideck)) {
      const tab = settingsSearchTab(s, q, manage);
      it.push({ keywords: sectionKeywords(s, manage), group: t("pal.settings"), icon: SECTION_ICONS[s],
        title: t(`set.${s}` as Key), sub: tab ? t("set.agentPermissions") : undefined, run: () => openSettings(s, tab) });
    }
    it.push({ group: t("pal.commands"), icon: <MessageSquare size={16} />, title: t("list.newChat"), sub: keyLabel("newChat"), run: () => void newChat() });
    it.push({ group: t("pal.commands"), icon: <Bot size={16} />, title: t("pal.cmd.newAgent"), sub: keyLabel("newAgent"), run: () => openNewAgent() });
    const nextTheme = theme === "system" ? "light" : theme === "light" ? "dark" : "system";
    it.push({ group: t("pal.commands"), staysInView: true, icon: <SunMoon size={16} />, title: t("pal.cmd.theme", { theme: t(`theme.${nextTheme}`) }), run: () => setTheme(nextTheme) });
    it.push({ group: t("pal.commands"), icon: <SidebarIcon side="right" size={16} />, title: t("pal.cmd.panel"), run: () => setState((s) => ({ panelOpen: !s.panelOpen, view: "chat" })) });
    if (cur) {
      for (const m of ["ask", "sandbox", "host"] as const)
        if (m !== cur.effectiveMode)
          it.push({
            group: t("pal.commands"),
            staysInView: m !== "host",
            icon: m === "host" ? <Monitor size={16} /> : <Shield size={16} />,
            title: t("pal.cmd.mode", { mode: modeLabel(m) }),
            sub: cur.name,
            run: () => {
              if (m === "host") setState({ hostConfirm: cur.id, view: "chat" });
              else API.patchAgent(cur.id, { mode: m }).then(() => toast(t("comp.modeSet", { name: cur.name, mode: modeLabel(m) })), (e) => toast(e.message));
            },
          });
      if (cur.status === "running" || cur.status === "waiting")
        it.push({ group: t("pal.commands"), staysInView: true, icon: <Square size={16} />, title: t("pal.cmd.stop", { name: cur.name }), run: () => void stopAgent(cur) });
    }
    for (const c of paletteCmds)
      it.push({ group: t("ui.pluginCmd"), icon: <SlotIcon name={c.icon} size={16} />, title: c.title || c.key, sub: c.desc || c.owner, run: () => void runCommand(c, current ?? "") });
    const ql = q.trim().toLowerCase();
    if (!ql) return it;
    const found = it.filter((x) => x.keywords?.some((word) => word.toLowerCase().includes(ql)) || x.title.toLowerCase().includes(ql) || x.sub?.toLowerCase().includes(ql) || x.group.toLowerCase().includes(ql));
    for (const row of imRows(sessions, summaries, agents, team, ql))
      found.push({ group: t("im.history"), icon: <Avatar agent={row.agentId ? agents[row.agentId] : undefined} size={20} />, title: row.title, sub: row.source, run: () => openSession(row.id) });
    // then the messages that say it
    if (hits?.q === q.trim())
      for (const h of hits.list) {
        const where = sessions[h.session];
        const owner = sessionAgent(h.session);
        const place = where?.kind === "im" ? imRow(where, summaries[h.session], owner).source : where?.kind === "channel" ? "# " + (where.title || where.id) : owner?.name ?? h.session;
        const who = h.agent ? agents[h.agent]?.name ?? h.agent : where?.kind === "im" && h.from ? imSender(h.from) : h.from || t("rx.you");
        found.push({
          group: t("pal.messages"),
          icon: h.agent && agents[h.agent] ? <Avatar agent={agents[h.agent]} size={20} /> : <MessageSquare size={16} />,
          title: h.snippet,
          sub: [who, place !== who ? place : "", ago(h.time)].filter(Boolean).join(" · "),
          mark: ql,
          run: () => {
            setState({ jump: { session: h.session, seq: h.seq } });
            openSession(h.session);
          },
        });
      }
    return found;
  }, [agents, sessions, summaries, team, approvals, current, theme, q, paletteCmds, hits, manage, docs, artifacts, artideck]);

  const selected = Math.max(0, Math.min(sel, items.length - 1));
  useEffect(() => {
    listRef.current?.querySelector('[aria-selected="true"]')?.scrollIntoView({ block: "nearest" });
  }, [selected, items.length, q]);

  const runAt = (i: number) => {
    const x = items[i];
    if (!x) return;
    close();
    if (x.staysInView) x.run();
    else leaveEditor(x.run);
  };

  let lastGroup = "";
  return (
    <>
      <div className="scrim" onMouseDown={(e) => e.preventDefault()} onClick={close} />
      <div
        className="palette"
        role="dialog"
        aria-modal="true"
        aria-label={t("keys.palette")}
        // a press on a heading or the footer keeps the search field focused (typing and ↑↓ go on working)
        onMouseDown={(e) => {
          if (!(e.target instanceof HTMLInputElement)) e.preventDefault();
        }}
      >
        <label className="pin">
          <Search size={16} />
          <input
            ref={inp}
            value={q}
            role="combobox"
            aria-expanded="true"
            aria-label={t("pal.placeholder")}
            aria-controls="palette-options"
            aria-activedescendant={items.length ? `palette-option-${selected}` : undefined}
            placeholder={t("pal.placeholder")}
            autoComplete="off"
            onChange={(e) => {
              const next = e.target.value;
              if (next.trim() !== query) setHits(null);
              setQ(next);
              setSel(0);
            }}
            onKeyDown={(e) => {
              if (isComposing(e)) return;
              if (e.key === "ArrowDown") {
                e.preventDefault();
                if (items.length) setSel(Math.min(items.length - 1, selected + 1));
              } else if (e.key === "ArrowUp") {
                e.preventDefault();
                setSel(Math.max(0, selected - 1));
              } else if (e.key === "Enter") {
                e.preventDefault();
                runAt(selected);
              } else if (e.key === "Escape") {
                e.preventDefault();
                close();
              }
            }}
          />
        </label>
        <div className="plist" role="listbox" id="palette-options" ref={listRef} aria-busy={pending}>
          {!pending && !failed && items.length === 0 && <p className="small" style={{ padding: "10px 12px", margin: 0 }}>{t("pal.empty")}</p>}
          {items.map((x, i) => {
            const head = x.group !== lastGroup ? <div className="pg">{x.group}</div> : null;
            lastGroup = x.group;
            return (
              <div key={i}>
                {head}
                <button className="pi" type="button" role="option" id={`palette-option-${i}`} tabIndex={-1} aria-selected={i === selected} onMouseMove={() => setSel(i)} onClick={() => runAt(i)}>
                  {x.icon}
                  {x.mark ? (
                    <span className="g msg">
                      <b>
                        <Marked text={x.title} m={x.mark} />
                      </b>
                      {x.sub && <span>{x.sub}</span>}
                    </span>
                  ) : (
                    <span className="g">
                      {x.title}
                      {x.sub && <span>{x.sub}</span>}
                    </span>
                  )}
                </button>
              </div>
            );
          })}
        </div>
        {(failed || pending) && (
          <div className="pfoot" role="status">
            {failed ? <>{t("pal.failed")}<button type="button" className="btn sm" onClick={() => {
              inp.current?.focus();
              setHits(null);
              setAttempt((x) => x + 1);
            }}>{t("common.retry")}</button></> : t("pal.searching")}
          </div>
        )}
        <div className="pfoot">
          <span>{t("pal.select")}</span>
          <span>{t("pal.open")}</span>
          <span>{t("pal.esc")}</span>
        </div>
      </div>
    </>
  );
}

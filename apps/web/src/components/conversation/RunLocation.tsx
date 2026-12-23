import { useEffect, useState, type KeyboardEvent } from "react";
import { Check, ChevronDown, ChevronLeft, ChevronRight, Cloud, Laptop, Pencil, Plus } from "lucide-react";
import { TerminalWindow } from "../../lib/icons";
import { API, desktop, mobile } from "../../api";
import { t } from "../../i18n";
import {
  draftKey, sameEndpoint, loopback, machineKey, machineURL, needsSSHHome, readMachines,
  rememberMachine, writeMachines, sshProfile, type SSHCredentials, type Machine, type SSHDirectory,
} from "../../lib/machines";
import { getSSH, remoteDrafts, setSSH, useSSH } from "../../lib/ssh";
import { setState, toast, toastError } from "../../store";
import { viaRelay } from "../../tunnel";
import { Popover, useMenu } from "../Popover";
import { confirmTerminalExit } from "../confirmTerminalExit";
import MachineDialog, { authLabels } from "./MachineDialog";
import "../../styles/machines.css";

type Screen = "main" | "all" | "cloud";
type Editor = { kind: Machine["kind"]; saved?: Machine };

function loginError(message: string) {
  switch (message) {
    case "tmux unavailable on SSH host": return t("run.noTmux");
    case "SSH workspace directory changed": return t("run.unsaved");
    case "saved SSH login unavailable": return t("run.keychainRead");
    case "cannot save SSH login in system keychain": return t("run.keychainWrite");
    case "cannot remove saved SSH login": return t("run.keychainDelete");
    case "SSH authentication failed": return t("run.denied");
    case "cannot unlock SSH private key":
    case "private key requires a passphrase": return t("run.unlock");
    case "invalid SSH private key": return t("run.invalidKey");
    case "expected an OpenSSH user certificate":
    case "SSH certificate does not match private key": return t("run.needCert");
    case "SSH certificate expired or not yet valid": return t("run.expiredCert");
  }
  if (/SSH host fingerprint changed|SSH host key conflicts with known_hosts/.test(message)) return t("run.hostChanged");
  return t("run.sshFailed") + " " + message;
}

function currentMachine() {
  const marker = new URLSearchParams(location.search).get("runOn");
  if (!desktop() && (marker === "cloud" || viaRelay() || !loopback(location.hostname))) return "cloud";
  return "local";
}

function menuKey(e: KeyboardEvent, back: () => void) {
  if (e.key === "ArrowLeft") { e.preventDefault(); back(); return; }
  if (!["ArrowUp", "ArrowDown", "Home", "End"].includes(e.key)) return;
  const buttons = Array.from(e.currentTarget.querySelectorAll<HTMLButtonElement>("button:enabled"));
  const i = buttons.indexOf(document.activeElement as HTMLButtonElement);
  const n = buttons.length;
  e.preventDefault();
  buttons[e.key === "Home" ? 0 : e.key === "End" ? n - 1 : (i + (e.key === "ArrowUp" ? n - 1 : 1)) % n]?.focus();
}

export default function RunLocation({ agent, session, locked, allowSSH, hideLocal }: { agent: string; session: string; locked: boolean; allowSSH: boolean; hideLocal?: boolean }) {
  const remote = useSSH(session);
  const menu = useMenu();
  const [screen, setScreen] = useState<Screen>("main");
  const [machines, setMachines] = useState<Machine[]>([]);
  const [editor, edit] = useState<Editor | null>(null);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const dt = desktop();
  const current = remote ? "ssh" : currentMachine();
  const canSSH = allowSSH && !viaRelay() && currentMachine() === "local";
  const [stale, setStale] = useState("");
  // Recover a running connection in another local window. An expired binding
  // must stay visible until the user reconnects or explicitly selects Local.
  useEffect(() => {
    if (!canSSH || mobile()) return;
    let active = true;
    let timer: number | undefined;
    async function sync() {
      const initial = getSSH(session);
      try {
        const binding = await API.currentSSH(agent, session);
        if (!active || getSSH(session) !== initial) return;
        if (!binding.id) {
          setStale(initial?.id ?? "");
          if (initial && initial.state !== "failed") setSSH(session, { ...initial, state: "failed" });
          return;
        }
        setStale(binding.state === "failed" ? binding.id : "");
        if (initial?.id === binding.id) {
          if (initial.revision !== binding.revision || initial.state !== binding.state || initial.login !== binding.login) {
            setSSH(session, { ...initial, login: binding.login, revision: binding.revision, state: binding.state });
            if (initial.revision !== binding.revision) toast(t("run.restored"));
          }
          return;
        }
        const key = machineKey({ kind: "ssh", name: "", ...binding });
        const saved = readMachines().find((m) => machineKey(m) === key);
        setSSH(session, { kind: "ssh", agent, name: saved?.name || "", ...binding });
      } catch { /* Keep the last known target if the daemon is offline. */ }
      finally {
        if (active && initial) timer = window.setTimeout(sync, initial.state === "reconnecting" ? 1200 : 3500);
      }
    }
    void sync();
    return () => { active = false; window.clearTimeout(timer); };
  }, [agent, canSSH, session, menu.open, remote?.id, remote?.login]);
  const [hostname, setHostname] = useState("");
  useEffect(() => {
    if (current !== "cloud" || mobile()) return;
    let active = true;
    void API.system().then((info) => {
      if (active && info.hostname) setHostname(info.hostname);
    }).catch(() => { /* the endpoint still identifies the connection */ });
    return () => { active = false; };
  }, [current]);
  const Icon = current === "local" ? Laptop : current === "cloud" ? Cloud : TerminalWindow;
  const label = remote?.state === "reconnecting" ? t("run.retrying") : stale && remote?.id === stale ? t("run.disconnected") : current === "local" ? t("run.local") : current === "cloud" ? t("run.cloud") : "SSH";
  const target = remote ? remote.name || remote.address : current === "local" ? "" : hostname || location.host;
  const title = [t("run.where"), label, remote?.address || hostname, remote?.dir || (target && location.host)].filter(Boolean).join(" · ");
  const remoteWindow = current === "cloud" && !dt && new URLSearchParams(location.search).get("runOn") === current;
  const rows = screen === "cloud" ? machines.filter((m) => m.kind === "cloud") : machines;
  const activeKey = remote && !remote.state && remote.id !== stale ? machineKey(remote) : null;
  // The mobile app has its own paired-host picker in the header.
  if (mobile() || (hideLocal && current === "local")) return null;

  function configure(kind: Machine["kind"], saved?: Machine) {
    menu.close();
    setError("");
    edit({ kind, saved });
  }

  function persist(list: Machine[]) {
    try {
      writeMachines(list);
      setMachines(list.filter((m) => m.kind === "cloud" || canSSH));
      return true;
    } catch { toast(t("run.storage"), "error"); return false; }
  }

  async function remove(forgetOnly: boolean) {
    const saved = editor?.saved;
    if (!saved || busy) return;
    setBusy(true);
    try {
      const list = readMachines();
      const next = list.filter((m) => machineKey(m) !== machineKey(saved));
      if (saved.kind === "ssh" && saved.login && (forgetOnly || !next.some((m) => m.kind === "ssh" && m.login === saved.login))) {
        await API.forgetSSH(agent, session, saved);
        if (remote?.login === saved.login) setSSH(session, { ...remote, login: undefined, state: undefined });
      }
      if (forgetOnly && saved.kind === "ssh") {
        persist(list.map((m) => m.kind === "ssh" && m.login === saved.login ? { ...m, login: undefined } : m));
        configure("ssh", { ...saved, login: undefined });
        toast(t("run.forgotten"));
      } else {
        persist(next);
        edit(null);
        setScreen("all");
        menu.setOpen(true);
      }
    } catch (e) { setError(loginError((e as Error).message)); }
    finally { setBusy(false); }
  }

  async function open(machine: Machine, credentials?: SSHCredentials) {
    if (busy) return;
    const url = machineURL(machine);
    if (machine.kind === "cloud" && (!url || new URL(url).origin === location.origin)) { setError(t("run.same")); return; }
    setBusy(true);
    setError("");
    try {
      let resolved: SSHDirectory | undefined;
      if (machine.kind === "ssh") {
        if (!canSSH || locked) { setError(t("run.locked")); return; }
        if (remote && remoteDrafts.has(draftKey(session, remote))) {
          if (remote.agent !== agent || stale !== remote.id || !sameEndpoint(machine, remote)) {
            setError(t("run.unsaved"));
            return;
          }
          // The daemon checks the canonical directory before replacing the binding.
          credentials = { ...credentials, expectedDir: remote.dir };
        }
        if (remote && stale !== remote.id && !await confirmTerminalExit(remote, session)) return;
        const binding = await API.connectSSH(agent, session, machine, credentials, needsSSHHome(readMachines(), machine));
        if ("verifyHost" in binding) return binding;
        resolved = binding;
        machine = { ...machine, fingerprint: binding.fingerprint, login: binding.login };
        setSSH(session, { ...machine, ...binding, agent });
        showFiles();
      } else if (!url) return;
      else if (dt?.openMachine) {
        await dt.openMachine(machine);
      } else if (dt?.openExternal) {
        dt.openExternal(url);
      } else {
        // Open synchronously in the user's click. No opener, local token,
        // draft, attachment paths or session identifiers go to the remote.
        const tab = window.open("about:blank", "_blank");
        if (!tab) { setError(t("run.popup")); return; }
        tab.opener = null;
        tab.location.replace(url);
      }
      const before = readMachines();
      const next = rememberMachine(before, machine, editor?.saved && machineKey(editor.saved), resolved);
      const stored = persist(next);
      edit(null);
      if (!stored) return;
      const kept = new Set(next.map((m) => m.kind === "ssh" && m.login));
      for (const old of before) {
        if (old.kind !== "ssh" || !old.login || kept.has(old.login)) continue;
        kept.add(old.login);
        try { await API.forgetSSH(agent, session, old); }
        catch { toast(t("run.keychainDelete"), "error"); }
      }
    } catch (e) {
      setError(machine.kind === "ssh" ? loginError((e as Error).message) : t("run.cloudFailed"));
    } finally { setBusy(false); }
  }

  function showFiles() {
    menu.close();
    setState({ panelOpen: true, panelTab: "files", fileOpen: null });
  }

  async function local() {
    if (!remote || locked || busy) return;
    if (remoteDrafts.has(draftKey(session, remote))) {
      showFiles();
      toast(t("run.unsaved"), "error");
      return;
    }
    menu.close();
    setBusy(true);
    try {
      if (stale !== remote.id && !await confirmTerminalExit(remote, session)) return;
      await API.ssh(remote, session, "disconnect");
      setSSH(session, null);
      setState({ panelOpen: false, panelTab: "agent", fileOpen: null });
    } catch (e) { toastError(e); }
    finally { setBusy(false); }
  }

  function reconnect(machine: Machine) {
    configure(machine.kind, machine);
    if (machine.kind === "cloud" || !machine.auth || machine.auth === "local" || machine.login) void open(machine);
  }

  function toggle() {
    if (!menu.open) {
      setMachines(readMachines().filter((m) => m.kind === "cloud" || canSSH));
      setScreen("main");
    }
    menu.toggle();
  }

  function show(screen: Screen) {
    setScreen(screen);
    requestAnimationFrame(() => document.querySelector<HTMLButtonElement>(".run-menu button")?.focus({ preventScroll: true }));
  }

  const currentRow = (
    <button type="button" className="mi" role="menuitemradio" aria-checked="true" onClick={remote ? showFiles : menu.close}>
      <Icon size={17} />
      <span className="g" title={title}>{remote ? remote.name || remote.address : label + (hostname && " · " + hostname)}{target && <span>{remote?.dir || location.host}</span>}</span>
      <span className="ck"><Check size={18} /></span>
    </button>
  );

  return (
    <>
      <button type="button" className={"cbtn run-location" + (current !== "local" ? " remote" : "")} ref={menu.ref}
        aria-label={title} title={title} aria-haspopup="menu" aria-expanded={menu.open} onClick={toggle}
        onKeyDown={(e) => {
          if (e.key !== "ArrowDown" && e.key !== "ArrowUp") return;
          e.preventDefault();
          if (!menu.open) toggle();
          show("main");
        }}>
        <Icon size={16} /><span className="lbl">{label}{target && <span className="run-host"> · {target}</span>}</span><ChevronDown size={14} />
      </button>
      <Popover anchor={menu.anchor} open={menu.open} onClose={menu.close} placement="top" width={screen === "all" ? 332 : 284} className="run-menu">
        <div onKeyDown={(e) => {
          if (e.key === "Escape" || e.key === "Tab") {
            menu.close();
            menu.anchor?.focus();
          } else menuKey(e, () => screen === "main" ? menu.close() : show("main"));
        }}>
          {screen === "main" ? (
            <>
              <div className="mlbl">{t("run.where")}</div>
              {remote && <button type="button" role="menuitemradio" aria-checked="false" className="mi" disabled={locked || busy} onClick={() => void local()}><Laptop size={17} />{t("run.local")}</button>}
              {currentRow}
              {remote && stale === remote.id && <button className="mi" type="button" disabled={locked} onClick={() => reconnect(sshProfile(remote))}><TerminalWindow size={16} />{t("run.reconnect")}</button>}
              {remote?.state === "reconnecting" && <div className="run-note" role="status">{t(remote.persistent ? "run.reattachNote" : "run.reconnectNote")}</div>}
              {locked && canSSH && <div className="run-note">{t("run.locked")}</div>}
              {remoteWindow ? (
                <div className="run-note">{t("run.return")}</div>
              ) : (
                <>
                  <button type="button" role="menuitem" className="mi" onClick={() => machines.some((m) => m.kind === "cloud") ? show("cloud") : configure("cloud")}>
                    <Cloud size={17} />{t(current === "cloud" ? "run.addCloud" : "run.cloud")}
                  </button>
                  {canSSH && <button disabled={locked} type="button" role="menuitem" className="mi" onClick={() => configure("ssh")}>
                    <Plus size={17} />{t("run.addSSH")}
                  </button>}
                  <button type="button" role="menuitem" className="mi" onClick={() => show("all")} onKeyDown={(e) => { if (e.key === "ArrowRight") show("all"); }}>
                    <TerminalWindow size={17} /><span className="g">{t("run.other")}</span>
                    {machines.length > 0 && <span className="muted small">{machines.length}</span>}<ChevronRight size={16} />
                  </button>
                </>
              )}
            </>
          ) : (
            <>
              <button type="button" role="menuitem" className="mi run-back" onClick={() => show("main")}><ChevronLeft size={16} />{t(screen === "cloud" ? "run.cloud" : "run.other")}</button>
              {rows.length === 0 && <div className="run-note">{t("run.none")}</div>}
              {rows.map((m) => {
                const key = machineKey(m);
                const active = key === activeKey;
                const host = m.address + (m.kind === "ssh" && m.port ? ":" + m.port : "");
                return <div className="run-saved" key={key}>
                  <button type="button" role="menuitem" className="mi" aria-current={active} disabled={!active && m.kind === "ssh" && locked}
                    onClick={active ? showFiles : () => reconnect(m)}>
                    {active ? <span className="ck"><Check size={17} /></span> : m.kind === "ssh" ? <TerminalWindow size={17} /> : <Cloud size={17} />}
                    <span className="g">
                      <b title={host}>{m.name || host}</b>
                      {m.kind === "ssh" ? <span>{t(authLabels[m.auth ?? "local"])}{m.name && " · " + host}</span> : m.name && <span>{host}</span>}
                      {m.kind === "ssh" && <span className="run-dir" title={m.dir}><bdi dir="ltr">{m.dir}</bdi></span>}
                    </span>
                  </button>
                  <button className="ib" type="button" role="menuitem" aria-label={t("common.edit") + " " + m.address + (m.kind === "ssh" ? " " + m.dir : "")} onClick={() => configure(m.kind, m)}><Pencil size={14} /></button>
                </div>;
              })}
              <div className="msep" />
              <button type="button" role="menuitem" className="mi" onClick={() => configure("cloud")}><Plus size={16} />{t("run.addCloud")}</button>
              {canSSH && screen === "all" && <button disabled={locked} type="button" role="menuitem" className="mi" onClick={() => configure("ssh")}><Plus size={16} />{t("run.addSSH")}</button>}
            </>
          )}
        </div>
      </Popover>
      {editor && <MachineDialog key={editor.saved?.kind === "ssh" ? editor.saved.login : undefined} {...editor} busy={busy} error={error} onOpen={open} clearError={() => setError("")}
        onClose={() => { if (!busy) { edit(null); menu.anchor?.focus(); } }}
        onForget={() => void remove(true)} onRemove={() => void remove(false)} />}
    </>
  );
}

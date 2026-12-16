import { useEffect, useState, type KeyboardEvent } from "react";
import { Check, ChevronDown, ChevronLeft, ChevronRight, Cloud, Laptop, Pencil, Plus, SquareTerminal } from "lucide-react";
import { API, desktop, mobile } from "../../api";
import { t } from "../../i18n";
import { loopback, machineKey, machineURL, readMachines, rememberMachine, writeMachines, type Machine } from "../../lib/machines";
import { toast } from "../../store";
import { viaRelay } from "../../tunnel";
import { Popover, useMenu } from "../Popover";
import MachineDialog from "./MachineDialog";
import "../../styles/machines.css";

type Screen = "main" | "all" | "cloud";
type Editor = { kind: Machine["kind"]; saved?: Machine };

function currentMachine() {
  const marker = new URLSearchParams(location.search).get("runOn");
  if (!desktop() && marker === "ssh" && loopback(location.hostname)) return "ssh";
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

export default function RunLocation() {
  const menu = useMenu();
  const [screen, setScreen] = useState<Screen>("main");
  const [machines, setMachines] = useState<Machine[]>([]);
  const [editor, edit] = useState<Editor | null>(null);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const dt = desktop();
  const current = currentMachine();
  const [hostname, setHostname] = useState("");
  useEffect(() => {
    if (current === "local" || mobile()) return;
    let active = true;
    void API.system().then((info) => {
      if (active && info.hostname) setHostname(info.hostname);
    }).catch(() => { /* the endpoint still identifies the connection */ });
    return () => { active = false; };
  }, [current]);
  const Icon = current === "local" ? Laptop : current === "cloud" ? Cloud : SquareTerminal;
  const label = current === "local" ? t("run.local") : current === "cloud" ? t("run.cloud") : "SSH";
  const target = current === "local" ? "" : hostname || location.host;
  const title = [t("run.where"), label, hostname, target && location.host].filter(Boolean).join(" · ");
  const remoteWindow = current !== "local" && !dt && new URLSearchParams(location.search).get("runOn") === current;
  const rows = screen === "cloud" ? machines.filter((m) => m.kind === "cloud") : machines;
  // The mobile app has its own paired-host picker in the header.
  if (mobile()) return null;

  function configure(kind: Machine["kind"], saved?: Machine) {
    menu.close();
    setError("");
    edit({ kind, saved });
  }

  function persist(list: Machine[]) {
    try {
      writeMachines(list);
      setMachines(list);
    } catch { toast(t("run.storage"), "error"); }
  }

  async function open(machine: Machine) {
    if (busy) return;
    const url = machineURL(machine);
    if (!url || (!(dt?.openMachine && machine.kind === "ssh") && new URL(url).origin === location.origin)) { setError(t("run.same")); return; }
    setBusy(true);
    setError("");
    try {
      if (dt?.openMachine) {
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
      persist(rememberMachine(readMachines(), machine, editor?.saved && machineKey(editor.saved)));
      edit(null);
    } catch {
      setError(t(machine.kind === "ssh" ? "run.sshFailed" : "run.cloudFailed"));
    } finally { setBusy(false); }
  }

  function reconnect(machine: Machine) {
    configure(machine.kind, machine);
    if (machine.kind !== "ssh" || dt?.openMachine) void open(machine);
  }

  function toggle() {
    if (!menu.open) {
      setMachines(readMachines());
      setScreen("main");
    }
    menu.toggle();
  }

  function show(screen: Screen) {
    setScreen(screen);
    requestAnimationFrame(() => document.querySelector<HTMLButtonElement>(".run-menu button")?.focus({ preventScroll: true }));
  }

  const currentRow = (
    <button type="button" className="mi" role="menuitemradio" aria-checked="true" onClick={menu.close}>
      <Icon size={17} />
      <span className="g" title={title}>{label}{hostname && " · " + hostname}{target && <span>{location.host}</span>}</span>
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
      <Popover anchor={menu.anchor} open={menu.open} onClose={menu.close} placement="top" width={284} className="run-menu">
        <div onKeyDown={(e) => {
          if (e.key === "Escape" || e.key === "Tab") {
            menu.close();
            menu.anchor?.focus();
          } else menuKey(e, () => screen === "main" ? menu.close() : show("main"));
        }}>
          {screen === "main" ? (
            <>
              <div className="mlbl">{t("run.where")}</div>
              {currentRow}
              {remoteWindow ? (
                <div className="run-note">{t("run.return")}</div>
              ) : (
                <>
                  <button type="button" role="menuitem" className="mi" onClick={() => machines.some((m) => m.kind === "cloud") ? show("cloud") : configure("cloud")}>
                    <Cloud size={17} />{t(current === "cloud" ? "run.addCloud" : "run.cloud")}
                  </button>
                  <button type="button" role="menuitem" className="mi" onClick={() => configure("ssh")}>
                    <Plus size={17} />{t("run.addSSH")}
                  </button>
                  <button type="button" role="menuitem" className="mi" onClick={() => show("all")} onKeyDown={(e) => { if (e.key === "ArrowRight") show("all"); }}>
                    <SquareTerminal size={17} /><span className="g">{t("run.other")}</span>
                    {machines.length > 0 && <span className="muted small">{machines.length}</span>}<ChevronRight size={16} />
                  </button>
                </>
              )}
            </>
          ) : (
            <>
              <button type="button" role="menuitem" className="mi run-back" onClick={() => show("main")}><ChevronLeft size={16} />{t(screen === "cloud" ? "run.cloud" : "run.other")}</button>
              {rows.length === 0 && <div className="run-note">{t("run.none")}</div>}
              {rows.map((m) => (
                <div className="run-saved" key={machineKey(m)}>
                  <button type="button" role="menuitem" className="mi" onClick={() => reconnect(m)}>
                    {m.kind === "ssh" ? <SquareTerminal size={17} /> : <Cloud size={17} />}
                    <span className="g"><b>{m.name || m.address}</b><span>{m.kind === "cloud" ? m.address : m.address + " · SSH" + (m.port ? " " + m.port : "")}</span></span>
                  </button>
                  <button className="ib" type="button" role="menuitem" aria-label={t("common.edit") + " " + m.address} onClick={() => configure(m.kind, m)}><Pencil size={14} /></button>
                </div>
              ))}
              <div className="msep" />
              <button type="button" role="menuitem" className="mi" onClick={() => configure("cloud")}><Plus size={16} />{t("run.addCloud")}</button>
              {screen === "all" && <button type="button" role="menuitem" className="mi" onClick={() => configure("ssh")}><Plus size={16} />{t("run.addSSH")}</button>}
            </>
          )}
        </div>
      </Popover>
      {editor && <MachineDialog {...editor} busy={busy} error={error} onOpen={open} clearError={() => setError("")}
        onClose={() => { if (!busy) { edit(null); menu.anchor?.focus(); } }}
        onRemove={() => {
          persist(readMachines().filter((m) => !editor.saved || machineKey(m) !== machineKey(editor.saved)));
          edit(null);
          setScreen("all");
          menu.setOpen(true);
        }} />}
    </>
  );
}

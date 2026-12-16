import { useState } from "react";
import { ArrowUpRight, Check, Cloud, Copy, SquareTerminal, X } from "lucide-react";
import { desktop } from "../../api";
import { useCopy } from "../../clipboard";
import { t } from "../../i18n";
import { cloudOrigin, forwardCommand, parsePort, sshAddress, type Machine } from "../../lib/machines";
import { Dialog, DialogTitle } from "../Dialog";

type Props = {
  kind: Machine["kind"];
  saved?: Machine;
  busy: boolean;
  error: string;
  onOpen: (machine: Machine) => void;
  clearError: () => void;
  onClose: () => void;
  onRemove: () => void;
};

export default function MachineDialog({ kind, saved, busy, error, onOpen, clearError, onClose, onRemove }: Props) {
  const ssh = kind === "ssh";
  const manual = ssh && !desktop()?.openMachine;
  const config = saved?.kind === "ssh" ? saved : null;
  const [address, setAddress] = useState(saved?.address || "");
  const [name, setName] = useState(saved?.name || "");
  const [port, setPort] = useState(String(config?.port || ""));
  const [service, setService] = useState(String(config?.service || 7788));
  const [local, setLocal] = useState(String(config?.local || 17788));
  const [forget, setForget] = useState(false);
  const [invalid, setInvalid] = useState(false);
  const { copied, copy } = useCopy();
  const target = address.trim();
  const machine: Machine = ssh
    ? { kind, address: target, name: name.trim(), port: port === "" ? 0 : parsePort(port), service: parsePort(service), local: parsePort(local) }
    : { kind, address: cloudOrigin(target) || "", name: name.trim() };
  const command = machine.kind === "ssh" ? forwardCommand(machine) : "";
  const valid = ssh ? !!command : !!machine.address;
  const message = invalid && !valid ? t(ssh ? sshAddress(target) ? "run.badPort" : "run.badSSH" : "run.badURL") : error;
  const Icon = ssh ? SquareTerminal : Cloud;

  return (
    <Dialog portal className="machine-dialog" onClose={onClose} dismissable={!busy}>
      <form onSubmit={(e) => {
        e.stopPropagation();
        e.preventDefault();
        if (busy) return;
        if (!valid) { setInvalid(true); return; }
        onOpen(machine);
      }} onChange={() => { clearError(); setInvalid(false); setForget(false); }}>
        <div className="machine-heading">
          <Icon size={21} />
          <DialogTitle>{t(saved ? "run.edit" : ssh ? "run.addSSH" : "run.addCloud")}</DialogTitle>
          <button type="button" className="ib" aria-label={t("common.close")} disabled={busy} onClick={onClose}><X size={17} /></button>
        </div>
        <p>{t(ssh ? manual ? "run.sshBrowser" : "run.sshDesktop" : "run.cloudHint")}</p>
        <fieldset disabled={busy}>
          <label>{t(ssh ? "run.address" : "run.url")}
            <input className="fi" autoComplete="off" spellCheck={false} autoCapitalize="none" placeholder={ssh ? "dev@build.example.com" : "https://crew.example.com"}
              value={address} onChange={(e) => setAddress(e.target.value)} maxLength={255} />
          </label>
          {ssh && <div className="machine-ports">
            <label>{t("run.port")}<input className="fi" inputMode="numeric" maxLength={5} placeholder={t("run.auto")} value={port} onChange={(e) => setPort(e.target.value)} /></label>
            <label>{t("run.service")}<input className="fi" inputMode="numeric" maxLength={5} value={service} onChange={(e) => setService(e.target.value)} /></label>
            {manual && <label>{t("run.localPort")}<input className="fi" inputMode="numeric" maxLength={5} value={local} onChange={(e) => setLocal(e.target.value)} /></label>}
          </div>}
          <label>{t("run.name")}<input className="fi" placeholder={t("run.example")} value={name} maxLength={48} onChange={(e) => setName(e.target.value)} /></label>
          {manual && command && <div className="machine-command">
            <code>{command}</code>
            <button type="button" className="ib" aria-label={t(copied ? "msg.copied" : "msg.copy")} onClick={() => void copy(command)}>
              {copied ? <Check size={16} /> : <Copy size={16} />}
            </button>
          </div>}
        </fieldset>
        <p>{t("run.separate")}</p>
        {message && <div className="ferr" role="alert">{message}</div>}
        <div className="machine-actions">
          {saved && <button type="button" className="btn ghost" disabled={busy} onClick={() => forget ? onRemove() : setForget(true)}>{t(forget ? "run.removeConfirm" : "run.remove")}</button>}
          <button className="btn" type="button" disabled={busy} onClick={onClose}>{t("common.cancel")}</button>
          <button className="btn pri" type="submit" disabled={busy || !target}>
            {busy ? <span className="spin sm" /> : <ArrowUpRight size={16} />}{t(busy ? "run.connecting" : "run.connect")}
          </button>
        </div>
      </form>
    </Dialog>
  );
}

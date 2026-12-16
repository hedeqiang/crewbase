import { useState } from "react";
import { ArrowUpRight, Cloud, SquareTerminal, X } from "lucide-react";
import { t } from "../../i18n";
import { cloudOrigin, validSSH, parsePort, sshAddress, type Machine } from "../../lib/machines";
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
  const config = saved?.kind === "ssh" ? saved : null;
  const [address, setAddress] = useState(saved?.address || "");
  const [name, setName] = useState(saved?.name || "");
  const [port, setPort] = useState(String(config?.port || ""));
  const [dir, setDir] = useState(config?.dir || "");
  const [forget, setForget] = useState(false);
  const [invalid, setInvalid] = useState(false);
  const target = address.trim();
  const machine: Machine = ssh
    ? { kind, address: target, name: name.trim(), port: port === "" ? 0 : parsePort(port), dir: dir.trim() || "~" }
    : { kind, address: cloudOrigin(target) || "", name: name.trim() };
  const valid = machine.kind === "ssh" ? validSSH(machine) : !!machine.address;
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
        <p>{t(ssh ? "run.sshDesktop" : "run.cloudHint")}</p>
        <fieldset disabled={busy}>
          <label>{t(ssh ? "run.address" : "run.url")}
            <input className="fi" autoComplete="off" spellCheck={false} autoCapitalize="none" placeholder={ssh ? "dev@build.example.com" : "https://crew.example.com"}
              value={address} onChange={(e) => setAddress(e.target.value)} maxLength={255} />
          </label>
          {ssh && <div className="machine-ports">
            <label>{t("run.port")}<input className="fi" inputMode="numeric" maxLength={5} placeholder={t("run.auto")} value={port} onChange={(e) => setPort(e.target.value)} /></label>
            <label>{t("run.dir")}<input className="fi" autoComplete="off" spellCheck={false} placeholder="~/projects/app" value={dir} onChange={(e) => setDir(e.target.value)} /></label>
          </div>}
          <label>{t("run.name")}<input className="fi" placeholder={t("run.example")} value={name} maxLength={48} onChange={(e) => setName(e.target.value)} /></label>
        </fieldset>
        <p>{t(ssh ? "run.rights" : "run.separate")}</p>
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

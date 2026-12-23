import { useState } from "react";
import { ArrowUpRight, Cloud, X, Laptop, KeyRound, LockKeyhole, FileBadge, ShieldCheck, Info } from "lucide-react";
import { TerminalWindow } from "../../lib/icons";
import { t } from "../../i18n";
import { cloudOrigin, validSSH, parsePort, sshAddress, type Machine, type HostChallenge, type SSHAuth, type SSHCredentials } from "../../lib/machines";
import { Dialog, DialogTitle } from "../Dialog";
import { CredentialFields, readCredentials } from "./SSHCredentials";

export const authLabels = { local: "run.localAuth", password: "run.password", key: "run.key", certificate: "run.cert" } as const;
const modes = { local: Laptop, password: LockKeyhole, key: KeyRound, certificate: FileBadge };

type Props = {
  kind: Machine["kind"];
  saved?: Machine;
  busy: boolean;
  error: string;
  onOpen: (machine: Machine, credentials?: SSHCredentials) => Promise<HostChallenge | void>;
  clearError: () => void;
  onClose: () => void;
  onRemove: () => void;
  onForget: () => void;
};

export default function MachineDialog({ kind, saved, busy, error, onOpen, clearError, onClose, onRemove, onForget }: Props) {
  const ssh = kind === "ssh";
  const config = saved?.kind === "ssh" ? saved : null;
  const [auth, setAuth] = useState<SSHAuth>(config?.auth ?? "local");
  const direct = ssh && auth !== "local";
  const [address, setAddress] = useState(saved?.address || "");
  const [challenge, setChallenge] = useState<HostChallenge>();
  const [trusted, setTrusted] = useState(config);
  const [fileError, setFileError] = useState("");
  const [persistent, setPersistent] = useState(!!config?.persistent);
  const [remember, setRemember] = useState(false);
  const [replace, setReplace] = useState(false);
  const [forgetLogin, setForgetLogin] = useState(false);
  const [reading, setReading] = useState(false);
  const pending = busy || reading;
  const [name, setName] = useState(saved?.name || "");
  const [port, setPort] = useState(String(config?.port || ""));
  const [dir, setDir] = useState(config?.dir || "");
  const [forget, setForget] = useState(false);
  const [invalid, setInvalid] = useState(false);
  const target = address.trim();
  const number = port === "" ? 0 : parsePort(port);
  const fingerprint = direct && target === trusted?.address && number === trusted.port ? trusted.fingerprint : undefined;
  const login = !replace && direct && config && auth === config.auth && target === config.address && number === config.port ? config.login : undefined;
  const machine: Machine = ssh
    ? { kind, address: target, name: name.trim(), port: number, dir: dir.trim() || "~", auth, fingerprint, login, persistent: direct && persistent ? true : undefined }
    : { kind, address: cloudOrigin(target) || "", name: name.trim() };
  const valid = machine.kind === "ssh" ? validSSH(machine) : !!machine.address;
  const message = invalid && !valid
    ? t(!ssh ? "run.badURL" : direct && (!sshAddress(target) || !target.includes("@")) ? "run.badDirect" : sshAddress(target) ? "run.badPort" : "run.badSSH")
    : fileError || error;
  const Icon = ssh ? TerminalWindow : Cloud;

  async function submit(form: HTMLFormElement, trust = false) {
    if (pending || (!!challenge !== trust)) return;
    if (!valid) { setInvalid(true); return; }
    const profile = machine.kind === "ssh" && challenge ? { ...machine, fingerprint: challenge.verifyHost } : machine;
    if (profile.kind === "ssh" && challenge) setTrusted(profile);
    setReading(true);
    setChallenge(undefined);
    try {
      const credentials = ssh && !login ? await readCredentials(auth, new FormData(form)) : undefined;
      const result = await onOpen(profile, credentials && remember ? { ...credentials, remember: true } : credentials);
      if (result) setChallenge(result);
    } catch (err) { setFileError((err as Error).message); }
    finally { setReading(false); }
  }

  return (
    <Dialog portal className={ssh ? "machine-dialog machine-ssh" : "machine-dialog"} onClose={onClose} dismissable={!pending} canClose={() => !pending}>
      <form onSubmit={(e) => {
        e.stopPropagation();
        e.preventDefault();
        void submit(e.currentTarget);
      }} onChange={() => { clearError(); setFileError(""); setChallenge(undefined); setInvalid(false); setForget(false); }}>
        <div className="machine-heading">
          <Icon size={21} />
          <DialogTitle>{t(saved ? "run.edit" : ssh ? "run.addSSH" : "run.addCloud")}</DialogTitle>
          <button type="button" className="ib" aria-label={t("common.close")} disabled={pending} onClick={onClose}><X size={17} /></button>
        </div>
        {!ssh && <p>{t("run.cloudHint")}</p>}
        <fieldset disabled={pending} hidden={!!challenge}>
          {ssh && <div className="ssh-auth" role="group" aria-label={t("run.auth")}>
            {(Object.keys(modes) as SSHAuth[]).map((mode) => {
              const Symbol = modes[mode];
              return <button type="button" key={mode} aria-pressed={mode === auth} onClick={() => {
                setAuth(mode); setRemember(false); setForgetLogin(false); clearError(); setInvalid(false); setFileError(""); setForget(false);
              }}><Symbol size={15} />{t(authLabels[mode])}</button>;
            })}
          </div>}
          <div className={ssh ? "ssh-destination" : ""}>
            <label>{t(direct ? "run.directAddress" : ssh ? "run.address" : "run.url")}
              <input className="fi" autoComplete="off" spellCheck={false} autoCapitalize="none" placeholder={ssh ? "dev@build.example.com" : "https://crew.example.com"}
                value={address} onChange={(e) => setAddress(e.target.value)} maxLength={255} />
            </label>
            {ssh && <label>{t("run.port")}<input className="fi" inputMode="numeric" maxLength={5} placeholder={direct ? "22" : t("run.auto")} value={port} onChange={(e) => setPort(e.target.value)} /></label>}
          </div>
          {login ? <div className="ssh-stored">
            <span><LockKeyhole size={15} />{t("run.stored")}</span>
            <button className="btn" type="button" onClick={() => { setReplace(true); setRemember(true); clearError(); }}>{t("run.replace")}</button>
            <button type="button" className="btn ghost" onClick={() => forgetLogin ? onForget() : setForgetLogin(true)}>
              {t(forgetLogin ? "run.confirmForget" : "run.forgetLogin")}
            </button>
          </div> : ssh && <CredentialFields key={auth} mode={auth} />}
          <div className={ssh ? "ssh-project" : ""}>
            {ssh && <label>{t("run.dir")}<input className="fi" autoComplete="off" spellCheck={false} placeholder="~/projects/app" value={dir} onChange={(e) => setDir(e.target.value)} /></label>}
            <label>{t("run.name")}<input className="fi" placeholder={t("run.example")} value={name} maxLength={48} onChange={(e) => setName(e.target.value)} /></label>
          </div>
          {direct && <div className="ssh-options">
            {!login && <label className="ssh-remember">
              <KeyRound size={16} />
              <span>{t(auth === "password" ? "run.rememberPassword" : "run.rememberKey")}
                <small>{t(auth === "password" ? "run.autoReconnect" : "run.sealIdentity")}</small>
              </span>
              <input className={remember ? "tg on" : "tg"} type="checkbox" role="switch" checked={remember} onChange={(e) => setRemember(e.target.checked)} />
            </label>}
            <label className="ssh-persistence">
              <TerminalWindow size={16} />
              <span>{t("run.keepTerminal")}
                <small>{t(!persistent ? "run.tmuxHint" : login || remember ? "run.resumeHint" : "run.keepHint")}</small>
              </span>
              <input className={persistent ? "tg on" : "tg"} type="checkbox" role="switch" checked={persistent} onChange={(e) => setPersistent(e.target.checked)} />
            </label>
          </div>}
        </fieldset>
        {challenge ? <div className="ssh-check" role="alert">
          <strong><ShieldCheck size={18} />{t("run.verify")}</strong>
          <p>{target} · {number || 22} · {challenge.algorithm}</p>
          <code>{challenge.verifyHost}</code>
          <p>{t("run.verifyHint")}</p>
        </div> : <p className="machine-notice"><Info size={14} />{t(ssh ? "run.rights" : "run.separate")}</p>}
        {message && <div className="ferr" role="alert">{message}</div>}
        <div className="machine-actions">
          {!challenge && saved && <button type="button" className="btn ghost" disabled={pending}
            onClick={() => forget ? onRemove() : setForget(true)}>{t(forget ? "run.removeConfirm" : "run.remove")}</button>}
          <button className="btn" type="button" disabled={pending} onClick={() => challenge ? setChallenge(undefined) : onClose}>{t("common.cancel")}</button>
          {challenge ? <button type="button" disabled={pending} className="btn pri"
            onClick={(event) => void submit(event.currentTarget.form!, true)}>{t("run.trust")}</button>
            : <button className="btn pri" type="submit" disabled={pending || !target}>
              {pending ? <span className="spin sm" /> : <ArrowUpRight size={16} />}{t(pending ? "run.connecting" : "run.connect")}
            </button>}
        </div>
      </form>
    </Dialog>
  );
}

import { useId, useRef, useState } from "react";
import { Eye, EyeOff, FileKey, Upload } from "lucide-react";
import { t } from "../../i18n";
import type { SSHAuth } from "../../lib/machines";

function IdentityFile({ certificate = false }: { certificate?: boolean }) {
  const [paste, setPaste] = useState(false);
  const [file, setFile] = useState("");
  const input = useRef<HTMLInputElement>(null);
  const id = useId();
  const name = certificate ? "certificate" : "privateKey";
  const label = t(certificate ? "run.certFile" : "run.keyFile");
  return <div className="ssh-identity">
    <div>
      <label htmlFor={id}>{label}</label>
      <button type="button" onClick={() => { setPaste(!paste); setFile(""); }}>{t(paste ? "run.choose" : "run.paste")}</button>
    </div>
    {paste ? <textarea className="fi" name={name} id={id} required rows={2} spellCheck={false} autoCapitalize="none" autoComplete="off"
      maxLength={65536} placeholder={certificate ? "ssh-ed25519-cert-v01@openssh.com …" : "-----BEGIN OPENSSH PRIVATE KEY-----"} />
      : <>
        <input hidden type="file" name={name} ref={input} id={id} onChange={(e) => setFile(e.target.files?.[0]?.name || "")} />
        <button className="fi ssh-file" type="button" aria-label={label} onClick={() => input.current?.click()}>
          {file ? <FileKey size={16} /> : <Upload size={16} />}
          <span>{file || t(certificate ? "run.chooseCert" : "run.chooseKey")}</span>
        </button>
      </>}
  </div>;
}

function Secret({ password }: { password: boolean }) {
  const [show, setShow] = useState(false);
  const id = useId();
  return <div className="ssh-secret">
    <label htmlFor={id}>{t(password ? "run.password" : "run.passphrase")}</label>
    <input className="fi" id={id} type={show ? "text" : "password"} autoComplete="new-password" name={password ? "password" : "passphrase"}
      required={password} spellCheck={false} maxLength={16384} autoCapitalize="none" placeholder={t(password ? "run.enterPassword" : "run.enterPassphrase")} />
    <button type="button" className="ib" aria-label={t(show ? "run.hide" : "run.show")} aria-pressed={show} onClick={() => setShow(!show)}>
      {show ? <EyeOff size={16} /> : <Eye size={16} />}
    </button>
  </div>;
}

export function CredentialFields({ mode }: { mode: SSHAuth }) {
  if (mode === "local") return <p>{t("run.sshDesktop")}</p>;
  return <>
    {mode !== "password" && <div className={mode === "certificate" ? "ssh-identities" : ""}>
      <IdentityFile />
      {mode === "certificate" && <IdentityFile certificate />}
    </div>}
    <Secret password={mode === "password"} />
    <p>{t("run.sessionOnly")}</p>
  </>;
}

async function identity(data: FormData, key: string) {
  const entry = data.get(key);
  if (entry instanceof File && entry.size > 65536) throw new Error(t("run.fileSize"));
  const text = entry instanceof File ? await entry.text() : entry;
  if (!text?.trim()) throw new Error(t(key === "privateKey" ? "run.needKey" : "run.needCert"));
  return text;
}

export async function readCredentials(mode: SSHAuth, data: FormData) {
  if (mode === "local") return;
  if (mode === "password") return { password: String(data.get("password") ?? "") };
  return {
    privateKey: await identity(data, "privateKey"),
    passphrase: String(data.get("passphrase") ?? ""),
    certificate: mode === "certificate" ? await identity(data, "certificate") : undefined,
  };
}

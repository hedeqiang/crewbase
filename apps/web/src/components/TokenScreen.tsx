import "../styles/05c-token-screen.css";
import { Check, Copy, QrCode, Server } from "lucide-react";
import { useState } from "react";
import { API, mobile, setToken } from "../api";
import { t } from "../i18n";
import { copyText } from "../clipboard";
import { toast } from "../store";
import { Logo } from "./Logo";

export function TokenScreen({ onAuthed }: { onAuthed: () => void }) {
  const mob = mobile();
  const remote = new URLSearchParams(location.search).get("runOn") === "cloud";
  const [v, setV] = useState("");
  const [err, setErr] = useState(false);
  const [busy, setBusy] = useState(false);

  if (mob) {
    return (
      <div className="tokscreen">
        <div className="tokcard">
          <Logo size={48} title="Crewbase" />
          <h1>{t("mobile.connectTitle")}</h1>
          <p>{t("mobile.connectDesc")}</p>
          <button
            className="btn pri big"
            type="button"
            onClick={() => {
              mob.haptic("light");
              void mob.openScanner();
            }}
          >
            <QrCode size={16} />
            {t("mobile.scanQR")}
          </button>
          <button
            className="btn ghost big"
            type="button"
            onClick={() => {
              mob.haptic("selection");
              void mob.openHosts();
            }}
          >
            <Server size={16} />
            {t("mobile.manageHosts")}
          </button>
        </div>
      </div>
    );
  }

  const submit = async () => {
    const tok = v.trim();
    if (!tok) return;
    setBusy(true);
    setToken(tok);
    try {
      await API.agents();
      onAuthed();
    } catch {
      setToken(null);
      setErr(true);
    } finally {
      setBusy(false);
    }
  };
  return (
    <div className="tokscreen">
      <form
        className="tokcard"
        onSubmit={(e) => {
          e.preventDefault();
          void submit();
        }}
      >
        <Logo size={48} title="Crewbase" />
        <h1>{t("token.title")}</h1>
        {remote ? <p>{t("run.login", { host: location.host })}</p> : (
          <>
            <p>{t("token.desc")}</p>
            <span className="cmdrow">
              <code className="cmd">{t("token.hint")}</code>
              <CopyCmd text={t("token.hint")} />
            </span>
            <p className="small tknote">{t("token.rootNote")}</p>
          </>
        )}
        <input
          className={"fi" + (err ? " bad" : "")}
          type="password"
          autoFocus
          value={v}
          placeholder={t("token.placeholder")}
          spellCheck={false}
          autoComplete="off"
          onChange={(e) => {
            setV(e.target.value);
            setErr(false);
          }}
        />
        {err && <div className="ferr">{t("token.invalid")}</div>}
        <button className="btn pri big" type="submit" disabled={!v.trim() || busy}>
          {t("token.submit")}
        </button>
      </form>
    </div>
  );
}

function CopyCmd({ text }: { text: string }) {
  const [done, setDone] = useState(false);
  return (
    <button
      type="button"
      className="ix cmdcopy"
      aria-label={t("msg.copy")}
      title={t("msg.copy")}
      onClick={() =>
        void copyText(text).then((ok) => {
          if (ok) {
            setDone(true);
            setTimeout(() => setDone(false), 1500);
          } else {
            toast(t("msg.copyFailed"));
          }
        })
      }
    >
      {done ? <Check size={14} /> : <Copy size={14} />}
    </button>
  );
}

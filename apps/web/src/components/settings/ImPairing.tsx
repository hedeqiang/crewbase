import { Check, Copy, Link2, LockKeyhole, Plus, Unlink } from "lucide-react";
import { useCallback, useEffect, useState } from "react";
import { API, type ImGateway } from "../../api";
import { api } from "../../api/client";
import { useCopy } from "../../clipboard";
import { t, uiLocale } from "../../i18n";
import { errMsg } from "../../lib/errors";
import { usePolling } from "../../lib/usePolling";
import { toast, toastError } from "../../store";
import { confirmDialog } from "../Confirm";
import "../../styles/im-pairing.css";

type Ticket = { gateway: string; code: string; expiresAt: string };
type Link = { id: string; gateway: string; at: string; scope?: string };

// The desktop issues a single outstanding code, even with several bots.
export function usePairing(gateways: ImGateway[], reload: () => Promise<void>) {
  const [ticket, setTicket] = useState<Ticket>();
  const [busy, setBusy] = useState(false);
  const current = gateways.find((g) => g.id === ticket?.gateway);
  useEffect(() => {
    if (!current || current.privateLink || !current.canPair) setTicket(undefined);
  }, [current]);
  const run = async (action: "pair" | "unlink", id: string) => {
    if (busy) return;
    if (action === "unlink" && !(await confirmDialog(t("imx.unlinkConfirm")))) return;
    setBusy(true);
    try {
      const result = await api<Omit<Ticket, "gateway">>("POST", "/api/primary", { action, id });
      if (action === "pair") setTicket({ ...result, gateway: id });
      else await reload();
    } catch (e) {
      toastError(e);
      await reload();
    } finally {
      setBusy(false);
    }
  };
  const clear = useCallback(() => setTicket(undefined), []);
  useEffect(() => {
    if (!ticket) return;
    const timer = window.setTimeout(clear, Math.max(0, Date.parse(ticket.expiresAt) - Date.now()));
    return () => window.clearTimeout(timer);
  }, [ticket, clear]);
  return { ticket, busy, run, clear };
}

function PairCommand({ ticket, name, brand, feishu }: { ticket: Ticket; name: string; brand: string; feishu: boolean }) {
  const remaining = useCallback(() => Math.max(0, Math.ceil((Date.parse(ticket.expiresAt) - Date.now()) / 1000)), [ticket]);
  const [seconds, setSeconds] = useState(remaining);
  const { copied, copy } = useCopy();
  useEffect(() => {
    const timer = window.setInterval(() => setSeconds(remaining()), 1000);
    return () => window.clearInterval(timer);
  }, [remaining]);
  const command = "/pair " + ticket.code;
  const copyCommand = async () => {
    if (!(await copy(command))) toast(t("msg.copyFailed"), "error");
  };
  return (
    <div className="im-command">
      <span>{t("imx.sendPair", { name, brand })}</span>
      <div className="im-command-line">
        <code>{command}</code>
        <span className="mono muted">{Math.floor(seconds / 60)}:{String(seconds % 60).padStart(2, "0")}</span>
        <button type="button" className="btn sm" onClick={() => void copyCommand()}>
          {copied ? <Check size={13} /> : <Copy size={13} />}{t(copied ? "msg.copied" : "imx.copyPair")}
        </button>
      </div>
      <span className="muted">{t("imx.singleUse")}</span>
      {feishu && <details className="im-pair-help">
        <summary>{t("imx.pairHelp")}</summary>
        {t("imx.pairCheck")}
      </details>}
    </div>
  );
}

type Pairing = ReturnType<typeof usePairing>;
export function PairRow({ g, name, pairing, manage, compact }: {
  g: ImGateway; name: string; pairing: Pairing; manage?: (id: string) => void; compact?: boolean;
}) {
  const link = g.privateLink;
  const ticket = pairing.ticket?.gateway === g.id ? pairing.ticket : undefined;
  const brand = g.platform === "feishu" ? (g.region === "intl" ? "Lark" : t("imx.feishu")) : g.platform;
  const blocked = g.chatMode === "groups" || (!g.chatMode && (!g.canPair || (g.platform === "feishu" && !!g.allowChats?.length)));
  const status = !g.enabled ? t("imx.paused") : g.error ? t("imx.st.error", { error: g.error }) :
    blocked ? t("imx.groupOnly") : !g.connected ? t("imx.st.connecting") :
    link ? t("imx.paired") : !g.canPair ? t("imx.pairUnavailable") : t("imx.waitingPair");
  if (compact) return link ? (
    <span className="im-paired" title={link.user + " · " + new Date(link.at).toLocaleString(uiLocale())}>
      <Link2 size={14} />{t("imx.privatePaired")}
      <button type="button" className="ix" title={t("pilot.unlink")} aria-label={t("pilot.unlink")}
        disabled={pairing.busy} onClick={() => void pairing.run("unlink", link.id)}><Unlink size={13} /></button>
    </span>
  ) : (
    <button className="btn sm ghost" type="button" title={t("pilot.code")} disabled={pairing.busy || !g.canPair}
      onClick={() => void pairing.run("pair", g.id)}><Link2 size={14} />{t("imx.pairPrivate")}</button>
  );
  const canManage = manage && (!g.enabled || g.error || blocked);
  return (
    <div className="im-pair">
      <div className="im-pair-line">
        <span className={"im-pair-icon" + (link ? " linked" : "")}>{link ? <Check size={15} /> : <LockKeyhole size={14} />}</span>
        <div className="im-pair-desc">
          <b>{manage ? name + " · " + brand : t("imx.pairTitle")}</b>
          <span className="muted" role="status">{status}</span>
          {link && <span className="mono muted" title={new Date(link.at).toLocaleString(uiLocale())}>{link.user}</span>}
        </div>
        {link ? (
          <button type="button" className="btn sm ghost" disabled={pairing.busy} onClick={() => void pairing.run("unlink", link.id)}>
            <Unlink size={13} />{t("pilot.unlink")}
          </button>
        ) : canManage ? (
          <button type="button" className="btn sm" onClick={() => manage(g.id)}>{t(blocked && g.enabled && !g.error && !g.briefOnly ? "imx.enablePrivate" : "imx.manage")}</button>
        ) : !ticket && (
          <button type="button" className="btn sm" disabled={pairing.busy || !g.canPair} onClick={() => void pairing.run("pair", g.id)}>
            <Link2 size={14} />{t("pilot.code")}
          </button>
        )}
      </div>
      {ticket && !link && <PairCommand key={ticket.code} ticket={ticket} name={name} brand={brand} feishu={g.platform === "feishu"} />}
    </div>
  );
}

export function PairingSettings({ links, manage }: { links: Link[]; manage: (id?: string) => void }) {
  const [gateways, setGateways] = useState<ImGateway[]>();
  const [error, setError] = useState("");
  const load = async () => {
    try {
      setGateways((await API.imConfig()).gateways);
      setError("");
    } catch (e) {
      setError(errMsg(e));
    }
  };
  const pairing = usePairing(gateways ?? [], load);
  usePolling(load, pairing.ticket ? 2000 : 10000);
  const legacy = (links ?? []).filter((l) => !l.scope);
  const linked = legacy.some((l) => l.gateway === pairing.ticket?.gateway && Date.parse(l.at) >= Date.parse(pairing.ticket.expiresAt) - 300000);
  const { clear } = pairing;
  useEffect(() => { if (linked) clear(); }, [linked, clear]);
  return (
    <div className="im-pair-list">
      {error && <div className="ferr">{error}</div>}
      {!gateways && !error && <span className="small muted">{t("common.loading")}</span>}
      {gateways?.filter((g) => g.platform === "feishu" || g.canPair).map((g) => (
        <PairRow key={g.id} g={g} name={g.botName || g.appId || g.id} pairing={pairing} manage={manage} />
      ))}
      {legacy.map((l) => (
        <div key={l.id} className="im-pair-line">
          <span>{l.gateway} · {new Date(l.at).toLocaleString(uiLocale())}</span>
          <button type="button" className="btn sm ghost" disabled={pairing.busy} onClick={() => void pairing.run("unlink", l.id)}>{t("pilot.unlink")}</button>
        </div>
      ))}
      <button type="button" className="btn sm" onClick={() => manage()}>
        <Plus size={14} />{t("imx.addPrivate")}
      </button>
    </div>
  );
}

import { Copy, ExternalLink, Loader2, Network, RefreshCw } from "lucide-react";
import { useRef, useState } from "react";
import { API, type TailscaleStatus } from "../../api";
import { copyText } from "../../clipboard";
import { t } from "../../i18n";
import { errCode, errStatus } from "../../lib/errors";
import { usePolling } from "../../lib/usePolling";
import { toast } from "../../store";
import { confirmDialog } from "../Confirm";

export function useTailscale(local: boolean) {
  const [status, setStatus] = useState<TailscaleStatus | null>(null);
  const [busy, setBusy] = useState<"check" | "change" | null>(null);
  const request = useRef(0);

  async function check(manual = false) {
    if (!local) return null;
    const id = ++request.current;
    if (manual) setBusy("check");
    try {
      const next = await API.tailscale();
      if (id === request.current) setStatus(next);
      return next;
    } catch (e) {
      // Older hosts and non-owners do not have this route.
      if (id === request.current) setStatus([403, 404].includes(errStatus(e) ?? 0) ? null : { state: "unavailable" });
      return null;
    } finally {
      if (manual) setBusy(null);
    }
  }

  usePolling(async () => {
    if (!busy) await check();
  }, 45_000, { enabled: local });

  async function change() {
    if (!status?.url || busy) return;
    const enable = status.state === "available";
    const ok = await confirmDialog({
      text: t(enable ? "ts.confirmOn" : "ts.confirmOff", { url: status.url }),
      ok: t(enable ? "ts.enable" : "ts.disable"),
      danger: !enable,
    });
    if (!ok) return;
    ++request.current;
    setBusy("change");
    try {
      const next = await API.setTailscale(enable ? "enable" : "disable", status.url);
      setStatus(next);
      toast(t(enable ? "ts.enabled" : "ts.disabled"));
    } catch (e) {
      await check();
      toast(t(errCode(e) === "tailscale_changed" ? "ts.changed" : "ts.failed"));
    } finally {
      setBusy(null);
    }
  }

  return { status, busy, check, change };
}

export function TailscaleRow({ access }: { access: ReturnType<typeof useTailscale> }) {
  const { status, busy, check, change } = access;
  if (!status) return null;
  const { state, url } = status;
  const ready = state === "ready";
  const setup = state === "https" || state === "dns";
  const help = state === "missing" ? "https://tailscale.com/download" : setup ? "https://login.tailscale.com/admin/dns" : "https://tailscale.com/kb/1312/serve";
  return (
    <div className="relayrow tsrow">
      <Network size={16} />
      <div className="g">
        <div className="tsheading">
          <b>Tailscale</b>
          {ready && <span className="pill ok">{t("ts.online")}</span>}
          <button className="ix" type="button" title={t("ts.refresh")} aria-label={t("ts.refresh")} disabled={!!busy} onClick={() => void check(true)}>
            <RefreshCw size={13} className={busy === "check" ? "spin" : ""} />
          </button>
        </div>
        <span className={"small" + (state === "public" ? " errt" : "")} aria-live="polite">{t(`ts.${state}`)}</span>
        {ready && url && (
          <div className="tsaddress">
            <span className="mono">{url}</span>
            <button className="ix" type="button" aria-label={t("ts.copy")} title={t("ts.copy")} onClick={() => void copyText(url).then((ok) => toast(ok ? t("dev.copied") : t("msg.copyFailed")))}>
              <Copy size={13} />
            </button>
          </div>
        )}
      </div>
      {state === "available" || status.canDisable ? (
        <button className={"btn sm" + (ready ? "" : " pri")} type="button" disabled={!!busy} onClick={() => void change()}>
          {busy === "change" && <Loader2 size={13} className="spin" />}
          {t(ready ? "ts.disable" : "ts.enable")}
        </button>
      ) : !ready && (
        <a className="btn sm" href={help} target="_blank" rel="noreferrer noopener">
          {t(state === "missing" ? "ts.install" : setup ? "ts.configure" : "ts.guide")} <ExternalLink size={12} />
        </a>
      )}
    </div>
  );
}

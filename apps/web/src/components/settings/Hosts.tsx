import "../../styles/hosts.css";
import { EmptyState } from "../EmptyState";
import { Cloud, Copy, Laptop, Loader2, Pencil, RefreshCw, ShieldCheck, Smartphone, Trash2, Wifi, X } from "lucide-react";
import qrcode from "qrcode-generator";
import { useEffect, useMemo, useRef, useState } from "react";
import { API, type DeviceView, type MemberView, type PairingCode, type RelayStatus } from "../../api";
import { ago } from "../../format";
import { t, type Key } from "../../i18n";
import { isComposing } from "../../ime";
import { copyText } from "../../clipboard";
import { setState, toast, toastError, useStore } from "../../store";
import { Head } from "./Head";
import { confirmDialog } from "../Confirm";
import { Dialog } from "../Dialog";
import { usePolling } from "../../lib/usePolling";
import { directPairLink, localHost, pairingRoutes, type PairRoute } from "../../lib/deviceAccess";
import { TailscaleRow, useTailscale } from "./Tailscale";
import { errMsg } from "../../lib/errors";

/** A QR code drawn as SVG rects (no HTML injection). */
function QR({ text, size = 176 }: { text: string; size?: number }) {
  const cells = useMemo(() => {
    const q = qrcode(0, "M");
    q.addData(text);
    q.make();
    const n = q.getModuleCount();
    const out: [number, number][] = [];
    for (let r = 0; r < n; r++) for (let c = 0; c < n; c++) if (q.isDark(r, c)) out.push([c, r]);
    return { n, out };
  }, [text]);
  const m = 4; // quiet zone, in modules
  return (
    <svg className="qr" width={size} height={size} viewBox={`${-m} ${-m} ${cells.n + 2 * m} ${cells.n + 2 * m}`} role="img" aria-label={t("dev.qr")} shapeRendering="crispEdges">
      <rect x={-m} y={-m} width={cells.n + 2 * m} height={cells.n + 2 * m} fill="#fff" />
      {cells.out.map(([x, y]) => (
        <rect key={x + "," + y} x={x} y={y} width={1} height={1} fill="#111" />
      ))}
    </svg>
  );
}

function useNow(ms = 1000) {
  const [now, setNow] = useState(Date.now());
  useEffect(() => {
    const i = window.setInterval(() => setNow(Date.now()), ms);
    return () => window.clearInterval(i);
  }, [ms]);
  return now;
}

const RELAY_PATCH = "- id: relay\n  config:\n    url: https://relay.example.org";
const RELAY_DOCS = "https://github.com/hedeqiang/crewbase/blob/main/docs/deploy.md";

const osNames = new Map([["darwin", "macOS"], ["windows", "Windows"], ["linux", "Linux"], ["ios", "iOS"], ["android", "Android"]]);

/** Native clients send GOOS, while browsers may already send display names. */
function osName(os?: string) {
  return os ? osNames.get(os) ?? os : "";
}

/** 设置 › 主机与设备: pair phones and computers, see the relay link. */
export function Hosts() {
  const [devices, setDevices] = useState<DeviceView[] | null>(null);
  const [relay, setRelay] = useState<RelayStatus | null>(null);
  const [err, setErr] = useState("");
  // had: how many devices there were when the code was shown
  const [open, setOpen] = useState<{ p: PairingCode; link: string; had: number; via: PairRoute["via"] } | null>(null);
  const [need, setNeed] = useState<"mobile" | "desktop" | null>(null);
  const local = localHost(location.hostname);
  const tail = useTailscale(local);
  const routes = pairingRoutes(location.origin, !!relay?.configured, tail.status);
  const [preferred, setPreferred] = useState<PairRoute["via"]>();
  const route = routes.find((r) => r.via === (preferred ?? (relay?.status?.online ? "relay" : "tailscale"))) ?? routes[0];
  const [busy, setBusy] = useState("");
  const [rename, setRename] = useState<{ id: string; name: string } | null>(null);
  const savingName = useRef(false);
  const sys = useStore((s) => s.profile.system);
  const pairFor = useStore((s) => s.pairFor);
  const [members, setMembers] = useState<MemberView[]>([]);
  const [who, setWho] = useState("");
  const now = useNow();
  useEffect(() => {
    API.members()
      .then((r) => setMembers(r.members))
      .catch(() => {});
  }, []);
  useEffect(() => {
    if (pairFor) {
      setWho(pairFor);
      setState({ pairFor: null });
    }
  }, [pairFor]);

  const load = async () => {
    try {
      const [d, r] = await Promise.allSettled([API.devices(), API.relay()]);
      if (d.status === "fulfilled") {
        setDevices(d.value.devices);
        setErr("");
      } else setErr(d.reason?.status === 404 ? t("dev.old") : errMsg(d.reason));
      setRelay(r.status === "fulfilled" ? r.value : null);
    } catch (e) {
      setErr(errMsg(e));
    }
  };
  // paused while the window is hidden
  usePolling(load, 5000);

  const start = async (tier: "mobile" | "desktop", recheck = false) => {
    if (busy || tail.busy) return;
    setBusy(tier);
    let p: PairingCode | undefined;
    try {
      // Revalidate before issuing a code. A VPN disconnect must not silently
      // switch a private invitation to a relay or to the loopback origin.
      let selected = route;
      if (recheck || !selected || selected.via === "tailscale") {
        const ts = await tail.check();
        const useTail = selected?.via === "tailscale" || (recheck && tail.status?.state === "ready");
        const rs = useTail ? relay : await API.relay().catch((e) => (e?.status === 404 ? null : Promise.reject(e)));
        if (!useTail) setRelay(rs);
        const fresh = pairingRoutes(location.origin, !!rs?.configured, ts);
        const current = useTail ? fresh.find((r) => r.via === "tailscale") : fresh[0];
        if (!current) {
          setNeed(tier);
          if (recheck) toast(t("dev.needStill"));
          return;
        }
        selected = current;
      }
      p = await API.startPairing(tier, who);
      const link = selected.via === "relay" ? (await API.relayPairLink(p.code)).url : directPairLink(selected.origin, p.code);
      setNeed(null);
      setOpen({ p, link, had: devices?.length ?? 0, via: selected.via });
    } catch (e) {
      if (p) void API.cancelPairing(p.code).catch(() => {});
      toastError(e);
    } finally {
      setBusy("");
    }
  };

  const close = async () => {
    if (open) void API.cancelPairing(open.p.code).catch(() => {});
    setOpen(null);
    void load();
  };

  // the dialog closes itself when the code is used or expires
  useEffect(() => {
    if (!open) return;
    if (new Date(open.p.expires).getTime() <= now) setOpen(null);
  }, [now, open]);
  useEffect(() => {
    if (open && devices && devices.length > open.had) {
      toast(t("dev.pairedToast", { name: devices[0]?.name ?? "" }));
      setOpen(null);
    }
  }, [devices, open]);

  const revoke = async (d: DeviceView) => {
    if (!(await confirmDialog(t("dev.revokeConfirm", { name: d.name })))) return;
    try {
      await API.revokeDevice(d.id);
      toast(t("dev.revoked", { name: d.name }));
      void load();
    } catch (e) {
      toastError(e);
    }
  };

  const saveName = async () => {
    if (!rename || busy !== "" || savingName.current) return;
    savingName.current = true;
    setBusy("rename");
    try {
      await API.renameDevice(rename.id, rename.name);
      setRename(null);
      void load();
    } catch (e) {
      toastError(e);
    } finally {
      savingName.current = false;
      setBusy("");
    }
  };

  const left = open ? Math.max(0, Math.round((new Date(open.p.expires).getTime() - now) / 1000)) : 0;

  return (
    <>
      <Head title={t("set.hosts")} sub={t("sub.hosts")} />
      <div className="vb">
        <div className="vsec">{t("dev.thisHost")}</div>
        <div className="box hostcard">
          <span className="hosticon">
            <Laptop size={18} />
          </span>
          <span className="g">
            <b>{sys?.hostname || t("dev.thisComputer")}</b>
            <span className="small">
              <span title={sys ? `${sys.os ?? ""} ${sys.arch ?? ""}`.trim() : undefined}>{osName(sys?.os)}</span> · {t("dev.pairRequired")}
            </span>
          </span>
          <span className="pill ok">{t("dev.online")}</span>
        </div>

        <div className="vsec">{t("dev.relay")}</div>
        <div className="box relaybox">
          <TailscaleRow access={tail} />
          {relay?.configured && relay.status ? (
            <div className="relayrow">
              <Cloud size={16} />
              <span className="g">
                <b className="mono">{relay.status.relay.replace(/^https?:\/\//, "")}</b>
                <span className="small">
                  {relay.status.online ? t("dev.relayOnline", { n: relay.status.devices }) : relay.status.error ? t("dev.relayErr", { error: relay.status.error }) : t("dev.relayConnecting")}
                </span>
              </span>
              <span className={"pill " + (relay.status.online ? "ok" : "amber")}>{relay.status.online ? t("dev.connected") : t("dev.offline")}</span>
            </div>
          ) : (
            <div className="relayrow">
              <Wifi size={16} />
              <span className="g">
                <b>{t("dev.relayName")}</b>
                <span className="small">{t("dev.relayOptional")}</span>
              </span>
            </div>
          )}
          {relay?.configured && (
            <p className="small relaynote">
              <ShieldCheck size={13} /> {t("dev.e2eNote")}
            </p>
          )}
        </div>

        <div className="vsec devhead">
          <span>{t("dev.devices")}</span>
          <span className="sp" />
          {routes.length > 1 && (
            <span className="ssel sm">
              <select aria-label={t("ts.route")} value={route.via} onChange={(e) => setPreferred(e.target.value as PairRoute["via"])}>
                <option value="relay">{t("dev.viaRelay")}</option>
                <option value="tailscale">Tailscale</option>
              </select>
            </span>
          )}
          {members.length > 0 && (
            <span className="ssel sm" title={t("team.pairWho")}>
              <select value={who} aria-label={t("team.pairWho")} onChange={(e) => setWho(e.target.value)}>
                <option value="">{t("team.pairOwner")}</option>
                {members.map((m) => (
                  <option key={m.id} value={m.id}>
                    {m.name} · {t(`team.role.${m.role}` as Key)}
                  </option>
                ))}
              </select>
            </span>
          )}
          <button className="btn sm" type="button" disabled={!!busy || !!tail.busy || !!err || !devices} hidden={!!who} onClick={() => void start("desktop")}>
            {busy === "desktop" ? <Loader2 size={13} className="spin" /> : <Laptop size={13} />} {t("dev.pairComputer")}
          </button>
          <button className="btn sm" type="button" disabled={!!busy || !!tail.busy || !!err || !devices} onClick={() => void start("mobile")}>
            {busy === "mobile" ? <Loader2 size={13} className="spin" /> : <Smartphone size={13} />} {t("dev.pairPhone")}
          </button>
        </div>
        {err && <p className="small errt">{err}</p>}
        {devices && devices.length === 0 && !err && <EmptyState compact icon={<Smartphone size={22} />} title={t("es.devices")} desc={t("dev.none")} />}
        {devices && devices.length > 0 && (
          <div className="htable">
            {devices.map((d) => (
              <div key={d.id} className="hrow devrow">
                <span className="hosticon sm">{d.tier === "desktop" ? <Laptop size={15} /> : <Smartphone size={15} />}</span>
                <span className="g">
                  {rename?.id === d.id ? (
                    <input
                      className="fi sm"
                      autoFocus
                      value={rename.name}
                      maxLength={40}
                      onChange={(e) => setRename({ id: d.id, name: e.target.value })}
                      onBlur={() => void saveName()}
                      onKeyDown={(e) => {
                        if (isComposing(e)) return;
                        if (e.key === "Enter") void saveName();
                        if (e.key === "Escape") setRename(null);
                      }}
                    />
                  ) : (
                    <b>{d.name}</b>
                  )}
                  <span>
                    {[d.member ? members.find((m) => m.id === d.member)?.name : "", osName(d.platform), d.tier === "desktop" ? t("dev.tierDesktop") : t("dev.tierMobile"), d.via === "tailscale" ? "Tailscale" : d.via === "relay" ? t("dev.viaRelay") : t("dev.viaLan"), d.lastSeen ? t("dev.seen", { t: ago(d.lastSeen) }) : ""]
                      .filter(Boolean)
                      .join(" · ")}
                  </span>
                </span>
                <button className="ix" type="button" title={t("dev.rename")} aria-label={t("dev.rename")} onClick={() => setRename({ id: d.id, name: d.name })}>
                  <Pencil size={13} />
                </button>
                <button className="ix dng" type="button" title={t("dev.revoke")} aria-label={t("dev.revoke")} onClick={() => void revoke(d)}>
                  <Trash2 size={13} />
                </button>
              </div>
            ))}
          </div>
        )}
        <p className="small" style={{ marginTop: 12 }}>
          {t("dev.tierNote")}
        </p>
      </div>

      {need && (
        <>
          <Dialog onClose={() => setNeed(null)} canClose={() => !busy && !tail.busy} scrim="overlay" className="pairdlg" label={t("dev.pairTitle")}>
            <div className="mhd">
              <h3>{need === "desktop" ? t("dev.pairComputer") : t("dev.pairPhone")}</h3>
              <button className="ix" type="button" aria-label={t("common.close")} disabled={!!busy || !!tail.busy} onClick={() => setNeed(null)}>
                <X size={14} />
              </button>
            </div>
            <div className="mbd pairneed">
              {tail.status?.state !== "ready" && (
                <p className="pnlead">
                  <Cloud size={16} />
                  <span>{t(need === "desktop" ? "dev.needRelayComputer" : "dev.needRelay")}</span>
                </p>
              )}
              <TailscaleRow access={tail} />
              <details className="relayguide" open={!tail.status}>
                <summary>{t("dev.relaySetup")}</summary>
                <ol className="pnsteps">
                  <li>{t("dev.needStep1")}</li>
                  <li>
                    {t("dev.needStep2")}
                    <div className="pncode">
                      <pre className="mono">{RELAY_PATCH}</pre>
                      <button className="ix" type="button" aria-label={t("dev.copySnippet")} title={t("dev.copySnippet")} onClick={() => void copyText(RELAY_PATCH).then((ok) => toast(ok ? t("dev.copied") : t("msg.copyFailed")))}>
                        <Copy size={13} />
                      </button>
                    </div>
                  </li>
                  <li>{t("dev.needStep3")}</li>
                </ol>
                <p className="small">
                  <ShieldCheck size={13} className="pnshield" /> {t("dev.e2eNote")}
                </p>
              </details>
            </div>
            <div className="mft">
              <a className="btn sm" href={RELAY_DOCS} target="_blank" rel="noreferrer noopener">
                {t("dev.needDocs")}
              </a>
              <span className="sp" />
              <button className="btn sm pri" type="button" disabled={!!busy || !!tail.busy} onClick={() => void start(need, true)}>
                {busy ? <Loader2 size={13} className="spin" /> : <RefreshCw size={13} />} {t(tail.status?.state === "ready" ? "ts.continue" : "dev.needRecheck")}
              </button>
            </div>
          </Dialog>
        </>
      )}

      {open && (
        <>
          <Dialog onClose={() => void close()} scrim="overlay" className="pairdlg" label={t("dev.pairTitle")}>
            <div className="mhd">
              <h3>{open.p.tier === "desktop" ? t("dev.pairComputer") : t("dev.pairPhone")}</h3>
              <button className="ix" type="button" aria-label={t("common.close")} onClick={() => void close()}>
                <X size={14} />
              </button>
            </div>
            <div className="mbd pairbody">
              <QR text={open.link} />
              <div className="pairinfo">
                <p className="small">{t(open.via === "tailscale" ? "ts.scan" : open.via === "relay" ? "dev.scanRelay" : "dev.scanLan")}</p>
                <div className="paircodebig mono">{open.p.code}</div>
                <p className="small">
                  {t("dev.expires", { s: `${Math.floor(left / 60)}:${String(left % 60).padStart(2, "0")}` })}
                </p>
                <button
                  className="btn sm"
                  type="button"
                  onClick={() => {
                    void copyText(open.link).then((ok) => toast(ok ? t("dev.copied") : t("msg.copyFailed")));
                  }}
                >
                  <Copy size={13} /> {t("dev.copyLink")}
                </button>
                <p className="small waitpair">
                  <RefreshCw size={12} className="spin" /> {t("dev.waiting")}
                </p>
              </div>
            </div>
          </Dialog>
        </>
      )}
    </>
  );
}

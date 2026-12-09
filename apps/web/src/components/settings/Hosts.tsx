import { EmptyState } from "../EmptyState";
import { Cloud, Copy, Laptop, Loader2, Pencil, RefreshCw, ShieldCheck, Smartphone, Trash2, Wifi, X } from "lucide-react";
import qrcode from "qrcode-generator";
import { useEffect, useMemo, useRef, useState } from "react";
import { API, type DeviceView, type MemberView, type PairingCode, type RelayStatus } from "../../api";
import { ago } from "../../format";
import { t, type Key } from "../../i18n";
import { isComposing } from "../../ime";
import { copyText } from "../../clipboard";
import { setState, toast, useStore } from "../../store";
import { Head } from "../Settings";
import { confirmDialog } from "../Confirm";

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
  const m = 2; // quiet zone, in modules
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

/** darwin → macOS: the system as people call it (details on hover) */
function osName(os?: string) {
  return os === "darwin" ? "macOS" : os === "windows" ? "Windows" : os === "linux" ? "Linux" : os ?? "";
}

/** 设置 › 主机与设备: pair phones and computers, see the relay link. */
export function Hosts() {
  const [devices, setDevices] = useState<DeviceView[] | null>(null);
  const [relay, setRelay] = useState<RelayStatus | null>(null);
  const [err, setErr] = useState("");
  const [open, setOpen] = useState<{ p: PairingCode; link: string } | null>(null);
  // a phone cannot reach 127.0.0.1: without a relay, say how to set one up
  // instead of showing a code nothing can use
  const [need, setNeed] = useState<"mobile" | "desktop" | null>(null);
  const [rechecking, setRechecking] = useState(false);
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
      if (d.status === "fulfilled") setDevices(d.value.devices);
      else setErr(d.reason?.status === 404 ? t("dev.old") : d.reason?.message ?? String(d.reason));
      setRelay(r.status === "fulfilled" ? r.value : null);
    } catch (e: any) {
      setErr(e?.message ?? String(e));
    }
  };
  useEffect(() => {
    void load();
    const i = window.setInterval(() => void load(), 5000);
    return () => window.clearInterval(i);
  }, []);

  const local = location.hostname === "127.0.0.1" || location.hostname === "localhost";

  const start = async (tier: "mobile" | "desktop", rs = relay) => {
    if (local && !rs?.configured) {
      setNeed(tier);
      return;
    }
    setNeed(null);
    setBusy("pair");
    try {
      const p = await API.startPairing(tier, who);
      // through the relay when one is set up, else the address of this page
      const link = rs?.configured ? (await API.relayPairLink(p.code)).url : `${location.origin}/#/pair?code=${encodeURIComponent(p.code)}`;
      setOpen({ p, link });
    } catch (e: any) {
      toast(e?.message ?? String(e));
    } finally {
      setBusy("");
    }
  };

  const close = async () => {
    if (open) void API.cancelPairing(open.p.code).catch(() => {});
    setOpen(null);
    void load();
  };

  useEffect(() => {
    if (!need && !open) return;
    const onKey = (e: KeyboardEvent) => {
      if (e.defaultPrevented || isComposing(e)) return;
      if (e.key === "Escape") {
        e.preventDefault();
        if (open) void close();
        else setNeed(null);
      }
    };
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, [need, open]);

  // the dialog closes itself when the code is used or expires
  useEffect(() => {
    if (!open) return;
    if (new Date(open.p.expires).getTime() <= now) setOpen(null);
  }, [now, open]);
  const prevCount = useMemo(() => devices?.length ?? 0, [open]);
  useEffect(() => {
    if (open && devices && devices.length > prevCount) {
      toast(t("dev.pairedToast", { name: devices[0]?.name ?? "" }));
      setOpen(null);
    }
  }, [devices]);

  const revoke = async (d: DeviceView) => {
    if (!(await confirmDialog(t("dev.revokeConfirm", { name: d.name })))) return;
    try {
      await API.revokeDevice(d.id);
      toast(t("dev.revoked", { name: d.name }));
      void load();
    } catch (e: any) {
      toast(e?.message ?? String(e));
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
    } catch (e: any) {
      toast(e?.message ?? String(e));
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
              <span title={sys ? `${sys.os ?? ""} ${sys.arch ?? ""}`.trim() : undefined}>{osName(sys?.os)}</span> · {t("dev.zeroInbound")}
            </span>
          </span>
          <span className="pill ok">{t("dev.online")}</span>
        </div>

        <div className="vsec">{t("dev.relay")}</div>
        <div className="box relaybox">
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
                <b>{t(local ? "dev.noRelayLocal" : "dev.noRelay")}</b>
                <span className="small">{t(local ? "dev.noRelayLocalDesc" : "dev.noRelayDesc")}</span>
              </span>
            </div>
          )}
          <p className="small relaynote">
            <ShieldCheck size={13} /> {t("dev.e2eNote")}
          </p>
        </div>

        <div className="vsec devhead">
          <span>{t("dev.devices")}</span>
          <span className="sp" />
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
          <button className="btn sm" type="button" disabled={busy !== "" || !!err} hidden={!!who} onClick={() => void start("desktop")}>
            <Laptop size={13} /> {t("dev.pairComputer")}
          </button>
          <button className="btn sm" type="button" disabled={busy !== "" || !!err} onClick={() => void start("mobile")}>
            {busy === "pair" ? <Loader2 size={13} className="spin" /> : <Smartphone size={13} />} {t("dev.pairPhone")}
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
                    {[d.member ? members.find((m) => m.id === d.member)?.name : "", d.platform, d.tier === "desktop" ? t("dev.tierDesktop") : t("dev.tierMobile"), d.via === "relay" ? t("dev.viaRelay") : t("dev.viaLan"), d.lastSeen ? t("dev.seen", { t: ago(d.lastSeen) }) : ""]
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
          <div className="ovscrim show" onMouseDown={() => setNeed(null)} />
          <div className="modal pairdlg" role="dialog" aria-modal="true" aria-label={t("dev.pairTitle")}>
            <div className="mhd">
              <h3>{need === "desktop" ? t("dev.pairComputer") : t("dev.pairPhone")}</h3>
              <button className="ix" type="button" aria-label={t("common.close")} onClick={() => setNeed(null)}>
                <X size={14} />
              </button>
            </div>
            <div className="mbd pairneed">
              <p className="pnlead">
                <Cloud size={16} />
                <span>{t(need === "desktop" ? "dev.needRelayComputer" : "dev.needRelay")}</span>
              </p>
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
            </div>
            <div className="mft">
              <a className="btn sm" href={RELAY_DOCS} target="_blank" rel="noreferrer noopener">
                {t("dev.needDocs")}
              </a>
              <span className="sp" />
              <button
                className="btn sm"
                type="button"
                disabled={rechecking}
                onClick={async () => {
                  setRechecking(true);
                  try {
                    // no relay configured: the route is not there (404)
                    const rs = await API.relay().catch((e) => (e?.status === 404 ? null : Promise.reject(e)));
                    setRelay(rs);
                    if (rs?.configured) void start(need, rs);
                    else toast(t("dev.needStill"));
                  } catch (e: any) {
                    toast(e?.message ?? String(e));
                  } finally {
                    setRechecking(false);
                  }
                }}
              >
                {rechecking ? <Loader2 size={13} className="spin" /> : <RefreshCw size={13} />} {t("dev.needRecheck")}
              </button>
            </div>
          </div>
        </>
      )}

      {open && (
        <>
          <div className="ovscrim show" onMouseDown={() => void close()} />
          <div className="modal pairdlg" role="dialog" aria-modal="true" aria-label={t("dev.pairTitle")}>
            <div className="mhd">
              <h3>{open.p.tier === "desktop" ? t("dev.pairComputer") : t("dev.pairPhone")}</h3>
              <button className="ix" type="button" aria-label={t("common.close")} onClick={() => void close()}>
                <X size={14} />
              </button>
            </div>
            <div className="mbd pairbody">
              <QR text={open.link} />
              <div className="pairinfo">
                <p className="small">{relay?.configured ? t("dev.scanRelay") : t("dev.scanLan")}</p>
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
          </div>
        </>
      )}
    </>
  );
}

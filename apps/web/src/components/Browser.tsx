import { useCallback, useEffect, useEffectEvent, useRef, useState } from "react";
import { AppWindow, ArrowDown, ArrowUp, ChevronLeft, ChevronRight, CornerDownLeft, Film, Globe, Hand, MonitorSmartphone, MousePointerClick, Pause, Play, Trash2, Undo2 } from "lucide-react";
import { API, ApiError, type AgentView, type BrowserStepRecord } from "../api";
import { t } from "../i18n";
import { isComposing } from "../ime";
import { setState, toast, toastError, useStore } from "../store";
import { errMsg } from "../lib/errors";
export { takeoverReason } from "../lib/takeover";

const KEYS = ["Enter", "Tab", "Backspace", "Escape"] as const;

/** 浏览器接管卡 (docs/03 §6 4.4): take over → frame view → hand back. */
export function TakeoverCard({ agent, reason }: { agent: AgentView; reason: string }) {
  const st = useStore((s) => s.browser[agent.id]);
  const viewer = useStore((s) => s.tier === "viewer");
  const [busy, setBusy] = useState(false);
  const [other, setOther] = useState(false);
  // this client runs where a desktop window would open (local desktop only)
  const [here, setHere] = useState(false);
  const [chromeAvail, setChromeAvail] = useState(false);
  const [switching, setSwitching] = useState<"open" | "close" | "chrome" | null>(null);
  const [showTimeline, setShowTimeline] = useState(false);

  useEffect(() => {
    let live = true;
    API.browser(agent.id)
      .then((b) => {
        if (!live) return;
        setHere(!!b.windowHere);
        setChromeAvail(!!b.chromeAvailable);
        setState((s) => ({ browser: { ...s.browser, [agent.id]: b } }));
      })
      .catch(() => {});
    return () => {
      live = false;
    };
  }, [agent.id]);

  // The server says whether the takeover is ours (same caller identity).
  const held = !!st?.takenOverBy;
  const active = !viewer && held && (st?.mine ?? !other);

  const handleForbidden = useCallback(() => {
    setOther(true);
    setState((s) => {
      const prev = s.browser[agent.id];
      return prev ? { browser: { ...s.browser, [agent.id]: { ...prev, mine: false } } } : {};
    });
    API.browser(agent.id)
      .then((b) => setState((s) => ({ browser: { ...s.browser, [agent.id]: b } })))
      .catch(() => {});
  }, [agent.id]);

  const takeover = async () => {
    setBusy(true);
    try {
      const b = await API.takeover(agent.id);
      setState((s) => ({ browser: { ...s.browser, [agent.id]: { ...b, mine: true, windowHere: here || b.windowHere, chromeAvailable: chromeAvail || b.chromeAvailable } } }));
      setOther(false);
      // On local desktop using Chrome engine in headless frame mode, open the
      // real desktop Chrome window automatically in one click (native Google/OAuth support).
      if ((here || b.windowHere) && b.canWindow && b.view === "frames" && !b.window) {
        setSwitching("open");
        try {
          const wb = await API.browserWindow(agent.id, true);
          setState((s) => ({ browser: { ...s.browser, [agent.id]: { ...wb, mine: true, windowHere: true, chromeAvailable: chromeAvail || wb.chromeAvailable } } }));
        } catch {
          // Gracefully keep FrameView if launching desktop window fails.
        } finally {
          setSwitching(null);
        }
      }
    } catch (e) {
      if (e instanceof ApiError && e.status === 403) handleForbidden();
      toast(t("br.failed", { error: errMsg(e) }), "error");
    } finally {
      setBusy(false);
    }
  };
  const handoffChrome = async () => {
    setBusy(true);
    setSwitching("chrome");
    try {
      const b = await API.browserHandoffChrome(agent.id, st?.url);
      setHere(true);
      setChromeAvail(true);
      setOther(false);
      setState((s) => ({ browser: { ...s.browser, [agent.id]: { ...b, mine: true, windowHere: true, chromeAvailable: true } } }));
    } catch (e) {
      toast(t("brx.noWindow", { error: errMsg(e) }), "error");
    } finally {
      setBusy(false);
      setSwitching(null);
    }
  };
  // Frame view ⇄ real window: the same browser (profile, logins, tabs) is
  // relaunched in the other mode; the agent stays paused throughout.
  const setWindow = async (open: boolean) => {
    setBusy(true);
    setSwitching(open ? "open" : "close");
    try {
      const b = await API.browserWindow(agent.id, open);
      setState((s) => ({ browser: { ...s.browser, [agent.id]: b } }));
    } catch (e) {
      toast(open ? t("brx.noWindow", { error: errMsg(e) }) : t("br.failed", { error: errMsg(e) }), "error");
      API.browser(agent.id)
        .then((b) => setState((s) => ({ browser: { ...s.browser, [agent.id]: b } })))
        .catch(() => {});
    } finally {
      setBusy(false);
      setSwitching(null);
    }
  };
  const handback = async () => {
    setBusy(true);
    try {
      const b = await API.handback(agent.id);
      setState((s) => ({ browser: { ...s.browser, [agent.id]: b } }));
      toast(t("br.handedBack", { name: agent.name }));
    } catch (e) {
      toast(t("br.failed", { error: errMsg(e) }), "error");
    } finally {
      setBusy(false);
    }
  };

  return (
    <div className={"qcard brcard wait" + (active ? " live" : "")}>
      <h4>
        <Globe size={15} />
        {t("br.title", { name: agent.name })}
      </h4>
      <div className="qs">{t("br.reason", { reason, name: agent.name })}</div>
      {st?.url && !active && <code className="cmd">{st.url}</code>}
      {active ? (
        switching ? (
          <div className="screen brswitch">
            <div className="screenph">
              {switching === "chrome" ? t("brx.handoffChromeOpening") : switching === "open" ? t("brx.opening") : t("brx.closing")}
            </div>
          </div>
        ) : st?.window ? (
          <div className="brwin">
            <AppWindow size={18} className="muted" />
            <p className="small">
              {!here ? t("brx.elsewhere") : st.running ? t("brx.window", { name: agent.name }) : t("brx.windowClosed")}
            </p>
          </div>
        ) : st?.view === "window" ? (
          <p className="small" style={{ margin: "10px 0 0" }}>
            {t("br.window")}
          </p>
        ) : (
          <FrameView agentId={agent.id} onForbidden={handleForbidden} />
        )
      ) : (
        <p className="small" style={{ margin: "8px 0 0" }}>
          {viewer ? t("br.viewerNote") : other && held ? t("br.other") : t("br.privacy")}
        </p>
      )}
      <div className="acts">
        {active ? (
          <>
            {st?.window ? (
              <>
                {here && !st.running && (
                  <button className="btn ghost" type="button" disabled={busy} onClick={() => setWindow(true)}>
                    <AppWindow size={13} />
                    {t("brx.reopen")}
                  </button>
                )}
                <button className="btn ghost" type="button" disabled={busy} onClick={() => setWindow(false)} title={t("brx.backHint")}>
                  <MonitorSmartphone size={13} />
                  {t("brx.backToFrames")}
                </button>
              </>
            ) : (
              here &&
              st?.canWindow &&
              st.view === "frames" && (
                <button className="btn ghost" type="button" disabled={busy} onClick={() => setWindow(true)} title={t("brx.openHint")}>
                  <AppWindow size={13} />
                  {t("brx.openWindow")}
                </button>
              )
            )}
            {(chromeAvail || st?.chromeAvailable) && st?.engine === "builtin" && (
              <button className="btn ghost" type="button" disabled={busy} onClick={handoffChrome} title={t("brx.handoffChromeHint")}>
                <AppWindow size={13} />
                {t("brx.handoffChrome")}
              </button>
            )}
            <button className="btn pri" type="button" disabled={busy} onClick={handback}>
              <Undo2 size={13} />
              {t("br.handback")}
            </button>
            <button className="btn ghost" type="button" onClick={() => setShowTimeline((v) => !v)}>
              <Film size={13} />
              {t("br.timelineBtn")}
            </button>
          </>
        ) : (
          <>
            {!viewer && (
              <button className="btn pri" type="button" disabled={busy} onClick={takeover}>
                <Hand size={13} />
                {t("br.takeover")}
              </button>
            )}
            {!viewer && (chromeAvail || st?.chromeAvailable) && st?.engine === "builtin" && (
              <button className="btn ghost" type="button" disabled={busy} onClick={handoffChrome} title={t("brx.handoffChromeHint")}>
                <AppWindow size={13} />
                {t("brx.handoffChrome")}
              </button>
            )}
            <button className="btn ghost" type="button" onClick={() => setShowTimeline((v) => !v)}>
              <Film size={13} />
              {t("br.timelineBtn")}
            </button>
          </>
        )}
      </div>
      {showTimeline && <BrowserTimeline agentId={agent.id} />}
    </div>
  );
}

/** Interactive Step Timeline & Keyframe Replay Inspector. */
export function BrowserTimeline({ agentId }: { agentId: string }) {
  const viewer = useStore((s) => s.tier === "viewer");
  const [steps, setSteps] = useState<BrowserStepRecord[] | null>(null);
  const [idx, setIdx] = useState(0);
  const [playing, setPlaying] = useState(false);

  const load = useCallback(() => {
    API.browserTimeline(agentId)
      .then((r) => {
        const list = r.steps ?? [];
        setSteps(list);
        setIdx((cur) => (list.length ? Math.min(cur, list.length - 1) : 0));
      })
      .catch(() => setSteps([]));
  }, [agentId]);

  useEffect(() => {
    load();
  }, [load]);

  useEffect(() => {
    if (!playing || !steps || steps.length <= 1) return;
    const id = window.setInterval(() => {
      setIdx((i) => {
        if (i + 1 >= steps.length) {
          setPlaying(false);
          return i;
        }
        return i + 1;
      });
    }, 1100);
    return () => window.clearInterval(id);
  }, [playing, steps]);

  if (!steps) return <div className="brtl small muted">{t("common.loading")}</div>;
  if (!steps.length) return <div className="brtl small muted">{t("br.timelineEmpty")}</div>;
  const cur = steps[Math.min(idx, steps.length - 1)];

  return (
    <div className="brtl">
      <div className="brtl-bar">
        <button className="ix" type="button" aria-label={t(playing ? "br.pause" : "br.play")} onClick={() => setPlaying((p) => !p)}>
          {playing ? <Pause size={13} /> : <Play size={13} />}
        </button>
        <button className="ix" type="button" aria-label={t("br.prevStep")} title={t("br.prevStep")} disabled={idx <= 0} onClick={() => (setPlaying(false), setIdx((i) => Math.max(0, i - 1)))}>
          <ChevronLeft size={13} />
        </button>
        <span className="brtl-pos mono">
          {idx + 1} / {steps.length}
        </span>
        <button className="ix" type="button" aria-label={t("br.nextStep")} title={t("br.nextStep")} disabled={idx >= steps.length - 1} onClick={() => (setPlaying(false), setIdx((i) => Math.min(steps.length - 1, i + 1)))}>
          <ChevronRight size={13} />
        </button>
        <span className="brtl-sum">
          <b>{cur.summary || cur.action}</b>
          {cur.durationMs > 0 && <span className="muted"> · {cur.durationMs}ms</span>}
        </span>
        {!viewer && (
          <button
            className="ix"
            type="button"
            title={t("br.timelineClear")}
            onClick={() => void API.clearBrowserTimeline(agentId).then(() => (setSteps([]), setPlaying(false)), toastError)}
          >
            <Trash2 size={13} />
          </button>
        )}
      </div>
      {cur.hasFrame && (
        <div className="brtl-stage">
          <img src={API.browserTimelineFrameURL(agentId, cur.id)} alt={cur.summary} draggable={false} />
          {cur.x && cur.y ? <span className="clickdot" style={{ left: `${Math.min(98, Math.max(2, (cur.x / 1280) * 100))}%`, top: `${Math.min(98, Math.max(2, (cur.y / 800) * 100))}%` }} /> : null}
        </div>
      )}
      {cur.url && <div className="small muted mono brtl-url">{cur.url}</div>}
      {cur.errors && cur.errors.length > 0 && (
        <div className="brtl-errs">
          {cur.errors.map((e, i) => (
            <div key={i} className="small errt mono">
              {e}
            </div>
          ))}
        </div>
      )}
    </div>
  );
}

function FrameView({ agentId, onForbidden }: { agentId: string; onForbidden: () => void }) {
  const [shot, setShot] = useState<{ src: string; width: number; height: number; url: string; revoke: boolean } | null>(null);
  const [err, setErr] = useState<string | null>(null);
  const [url, setUrl] = useState("");
  const [text, setText] = useState("");
  const [dot, setDot] = useState<{ x: number; y: number } | null>(null);
  const [liveWS, setLiveWS] = useState(false);
  const editing = useRef(false);
  const img = useRef<HTMLImageElement>(null);
  const wheel = useRef(0);
  const live = useRef<string | null>(null); // object URL of the frame on screen
  const wsRef = useRef<WebSocket | null>(null);
  // the parent's latest callback, without reconnecting when it changes
  const forbidden = useEffectEvent(() => onForbidden());

  // Prefer real-time 15-30fps WebSocket Screencast; gracefully fall back to HTTP polling.
  useEffect(() => {
    let stop = false;
    let polling = false;
    let timer: number | undefined;
    let ws: WebSocket | null = null;

    const startPolling = () => {
      if (stop || polling) return;
      polling = true;
      const tick = async () => {
        try {
          const s = await API.screenshotFrame(agentId);
          if (stop) {
            if (s.revoke) URL.revokeObjectURL(s.src);
            return;
          }
          setShot((prev) => {
            if (prev?.revoke) URL.revokeObjectURL(prev.src);
            live.current = s.revoke ? s.src : null;
            return s;
          });
          setErr(null);
          if (!editing.current && s.url) setUrl(s.url);
        } catch (e) {
          if (stop) return;
          setErr(errMsg(e));
          if (e instanceof ApiError && e.status === 403) {
            forbidden();
            return;
          }
        }
        if (!stop) timer = window.setTimeout(tick, 350);
      };
      void tick();
    };

    try {
      ws = new WebSocket(API.browserStreamURL(agentId));
      wsRef.current = ws;
      ws.onopen = () => {
        if (!stop) setLiveWS(true);
      };
      ws.onmessage = (ev) => {
        if (stop) return;
        try {
          const msg = JSON.parse(String(ev.data)) as {
            type?: string;
            code?: string;
            message?: string;
            mime?: string;
            data?: string;
            width?: number;
            height?: number;
            url?: string;
          };
          if (msg.type === "frame" && msg.data) {
            const src = `data:${msg.mime || "image/jpeg"};base64,${msg.data}`;
            setShot((prev) => {
              if (prev?.revoke) URL.revokeObjectURL(prev.src);
              live.current = null;
              return { src, width: msg.width || 1280, height: msg.height || 800, url: msg.url || "", revoke: false };
            });
            setErr(null);
            if (!editing.current && msg.url) setUrl(msg.url);
          } else if (msg.type === "error") {
            const message = msg.message || t("br.failed", { error: msg.code || "error" });
            setErr(message);
            toast(message, "error");
            if (msg.code === "forbidden" || msg.code === "conflict") {
              forbidden();
            }
          }
        } catch {
          /* ignore malformed frame */
        }
      };
      ws.onerror = () => {
        if (!stop) {
          setLiveWS(false);
          if (wsRef.current === ws) wsRef.current = null;
          startPolling();
        }
      };
      ws.onclose = () => {
        if (!stop) {
          setLiveWS(false);
          if (wsRef.current === ws) wsRef.current = null;
          startPolling();
        }
      };
    } catch {
      startPolling();
    }

    return () => {
      stop = true;
      window.clearTimeout(timer);
      if (ws && (ws.readyState === WebSocket.OPEN || ws.readyState === WebSocket.CONNECTING)) {
        ws.close();
      }
      if (wsRef.current === ws) wsRef.current = null;
      if (live.current) URL.revokeObjectURL(live.current);
    };
  }, [agentId]);

  const send = async (b: Parameters<typeof API.browserInput>[1]) => {
    const ws = wsRef.current;
    if (ws && ws.readyState === WebSocket.OPEN) {
      ws.send(JSON.stringify(b));
      return;
    }
    try {
      await API.browserInput(agentId, b);
    } catch (e) {
      toast(t("br.failed", { error: errMsg(e) }), "error");
    }
  };

  const click = (e: React.MouseEvent<HTMLImageElement>) => {
    const el = img.current;
    if (!el || !shot) return;
    const r = el.getBoundingClientRect();
    const w = shot.width || el.naturalWidth;
    const h = shot.height || el.naturalHeight;
    const x = Math.round(((e.clientX - r.left) / r.width) * w);
    const y = Math.round(((e.clientY - r.top) / r.height) * h);
    setDot({ x: ((e.clientX - r.left) / r.width) * 100, y: ((e.clientY - r.top) / r.height) * 100 });
    window.setTimeout(() => setDot(null), 450);
    void send({ type: "click", x, y });
  };

  const onWheel = (e: React.WheelEvent) => {
    const now = Date.now();
    if (now - wheel.current < 250) return;
    wheel.current = now;
    void send({ type: "scroll", dy: Math.sign(e.deltaY) * 400 });
  };

  return (
    <div className="frame">
      <form
        className="urlbar"
        onKeyDown={(e) => {
          if (isComposing(e) && e.key === "Enter") e.preventDefault();
        }}
        onSubmit={(e) => {
          e.preventDefault();
          editing.current = false;
          const u = url.trim();
          if (u) void send({ type: "navigate", url: /^https?:\/\//.test(u) ? u : "https://" + u });
        }}
      >
        <Globe size={13} className="muted" />
        <input
          value={url}
          aria-label={t("br.url")}
          placeholder="https://"
          onFocus={() => (editing.current = true)}
          onBlur={() => (editing.current = false)}
          onChange={(e) => setUrl(e.target.value)}
        />
        <button className="btn ghost" type="submit">
          {t("br.go")}
        </button>
      </form>
      <div className="screen">
        {shot ? (
          <img
            ref={img}
            src={shot.src}
            alt={t("br.frameAlt")}
            draggable={false}
            onClick={click}
            onWheel={onWheel}
          />
        ) : (
          <div className="screenph">{err ?? t("common.loading")}</div>
        )}
        {dot && <span className="clickdot" style={{ left: dot.x + "%", top: dot.y + "%" }} />}
        <span className="livetag">
          <MousePointerClick size={12} />
          {t("br.youControl")}
          {liveWS && " · LIVE"}
        </span>
      </div>
      <div className="kbdrow">
        <form
          className="urlbar grow"
          onKeyDown={(e) => {
            if (isComposing(e) && e.key === "Enter") e.preventDefault();
          }}
          onSubmit={(e) => {
            e.preventDefault();
            if (!text) return;
            void send({ type: "key", text });
            setText("");
          }}
        >
          <input value={text} aria-label={t("br.type")} placeholder={t("br.typePh")} onChange={(e) => setText(e.target.value)} autoComplete="off" />
          <button className="btn ghost" type="submit" disabled={!text} aria-label={t("br.typeSend")} title={t("br.typeSend")}>
            <CornerDownLeft size={13} />
          </button>
        </form>
        {KEYS.map((k) => (
          <button key={k} className="btn ghost keyb" type="button" onClick={() => send({ type: "key", text: k })}>
            {k === "Escape" ? "Esc" : k === "Backspace" ? "⌫" : k}
          </button>
        ))}
        <button className="ix" type="button" aria-label={t("br.scrollUp")} title={t("br.scrollUp")} onClick={() => send({ type: "scroll", dy: -400 })}>
          <ArrowUp size={13} />
        </button>
        <button className="ix" type="button" aria-label={t("br.scrollDown")} title={t("br.scrollDown")} onClick={() => send({ type: "scroll", dy: 400 })}>
          <ArrowDown size={13} />
        </button>
      </div>
      {err && shot && <div className="small errt">{err}</div>}
    </div>
  );
}

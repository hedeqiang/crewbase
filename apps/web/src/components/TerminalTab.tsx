import "../styles/27-terminal-trace.css";
import type { FitAddon } from "@xterm/addon-fit";
import type { Terminal } from "@xterm/xterm";
import type { NativeStream, TerminalCommand } from "../api/types";
import { watchTerminalLayout } from "../lib/terminalLayout";
import { useEffect, useMemo, useRef, useState, useSyncExternalStore, type ReactNode } from "react";
import { AppWindow, Eraser, Play, RotateCw, Square, TerminalSquare } from "lucide-react";
import { API, desktop, type AgentView, type TerminalStatus } from "../api";
import { detachTerminal, subscribeTerminal, terminalDetached } from "../lib/terminalHandoff";
import { toastError } from "../store";
import { confirmDialog } from "./Confirm";
import { t } from "../i18n";

type SSHTerminal = { remote: string; session: string; terminal: string; path: string };

export interface TerminalControls {
  label: string;
  running: boolean;
  interrupt?: () => void;
  clear?: () => void;
  restart?: () => void;
  detach?: () => void;
}

export function TerminalTab({ agent, ssh, renderToolbar }: {
  agent: Pick<AgentView, "id" | "workspace">;
  ssh?: SSHTerminal;
  renderToolbar?: (controls: TerminalControls) => ReactNode;
}) {
  const observe = ssh?.terminal === "agent";
  const native = desktop()?.openTerminal;
  const [fallback, setFallback] = useState(false);
  const inline = !observe && !fallback ? desktop()?.panelTerminal : undefined;
  const panel = useRef<NativeStream<TerminalCommand> | null>(null);
  const [web, setWeb] = useState<typeof import("../lib/webTerminal") | null>(null);
  const sessionKey = JSON.stringify([agent.id, ssh?.remote, ssh?.session, ssh?.terminal]);
  const detached = useSyncExternalStore(subscribeTerminal, () => terminalDetached(sessionKey));
  const resumeKey = useRef("");
  const readyRef = useRef(false);
  const hostRef = useRef<HTMLDivElement>(null);
  const termRef = useRef<Terminal | null>(null);
  const fitRef = useRef<FitAddon | null>(null);
  const wsRef = useRef<WebSocket | null>(null);
  const [status, setStatus] = useState<TerminalStatus>({ running: false });
  const [connState, setConnState] = useState<"connecting" | "open" | "exited" | "error">("connecting");
  const [errMsg, setErrMsg] = useState("");
  const [bootNonce, setBootNonce] = useState(0);
  const restartNextRef = useRef(false);

  useEffect(() => {
    if (inline || web) return;
    let disposed = false;
    void import("../lib/webTerminal").then((module) => {
      if (!disposed) setWeb(module);
    }).catch((err) => {
      if (disposed) return;
      setConnState("error");
      toastError(err);
    });
    return () => { disposed = true; };
  }, [inline, web, bootNonce]);

  const cwdName = useMemo(() => {
    const p = status.cwd || agent.workspace || "";
    if (!p) return "";
    const parts = p.split(/[\\/]/).filter(Boolean);
    return parts[parts.length - 1] || p;
  }, [status.cwd, agent.workspace]);

  // Mount xterm.js once per agent, sync theme & ResizeObserver.
  useEffect(() => {
    if (inline || !web || detached) return;
    const el = hostRef.current;
    if (!el) return;

    const { term, fit } = web.createTerminal(observe);
    term.open(el);
    termRef.current = term;
    fitRef.current = fit;

    const sendResize = () => {
      if (!el.clientWidth || !el.clientHeight) return;
      const { cols, rows } = term;
      try {
        fit.fit();
      } catch {
        return;
      }
      if (term.cols === cols && term.rows === rows) return;
      const ws = wsRef.current;
      if (ws && ws.readyState === WebSocket.OPEN && term.cols > 0 && term.rows > 0) {
        ws.send(JSON.stringify({ type: "resize", cols: term.cols, rows: term.rows }));
      }
    };

    // Initial fit once layout settles
    const raf = requestAnimationFrame(() => {
      sendResize();
      if (!ssh && !observe) term.focus();
    });

    // Reflowing scrollback on each pixel of a drag stalls the shell.
    // Full-screen programs need their dimensions while the drag is live.
    let pendingFit: number | undefined;
    const ro = new ResizeObserver(() => {
      window.clearTimeout(pendingFit);
      if (term.buffer.active.type === "alternate") sendResize();
      else pendingFit = window.setTimeout(sendResize, 60);
    });
    ro.observe(el);

    // Sync light/dark theme live when user toggles theme in Settings
    const applyTheme = () => {
      web.applyTheme(term);
    };
    const mo = new MutationObserver(applyTheme);
    mo.observe(document.documentElement, { attributes: true, attributeFilter: ["data-theme"] });
    const mq = window.matchMedia?.("(prefers-color-scheme: dark)");
    mq?.addEventListener?.("change", applyTheme);

    // Forward all user input directly to PTY over WebSocket
    const encoder = new TextEncoder();
    const dataDisp = term.onData((data) => {
      const ws = wsRef.current;
      if (!observe && readyRef.current && ws && ws.readyState === WebSocket.OPEN) {
        // Same raw UTF-8 stream as the native terminal. Keep paste frames
        // below the gateway's message limit.
        const bytes = encoder.encode(data);
        for (let i = 0; i < bytes.length; i += 65536) ws.send(bytes.subarray(i, i + 65536));
      }
    });
    const binDisp = term.onBinary((data) => {
      const ws = wsRef.current;
      if (!observe && readyRef.current && ws && ws.readyState === WebSocket.OPEN) {
        const bytes = new Uint8Array(data.length);
        for (let i = 0; i < data.length; i++) bytes[i] = data.charCodeAt(i) & 0xff;
        ws.send(bytes);
      }
    });

    return () => {
      cancelAnimationFrame(raf);
      window.clearTimeout(pendingFit);
      ro.disconnect();
      mo.disconnect();
      mq?.removeEventListener?.("change", applyTheme);
      dataDisp.dispose();
      binDisp.dispose();
      term.dispose();
      termRef.current = null;
      fitRef.current = null;
    };
  }, [agent.id, observe, ssh, detached, inline, web]);

  // Connect WebSocket PTY stream (re-runs on agent change or manual Restart).
  useEffect(() => {
    if (detached) {
      resumeKey.current = sessionKey;
      return;
    }
    if (inline || !web) return;
    const resume = resumeKey.current === sessionKey;
    resumeKey.current = "";
    const term = termRef.current;
    const fit = fitRef.current;
    if (!term) return;

    const restart = restartNextRef.current;
    restartNextRef.current = false;
    if (restart) {
      term.reset();
    }

    try {
      fit?.fit();
    } catch {
      /* ignore before layout */
    }
    const cols = Math.max(20, term.cols || 80);
    const rows = Math.max(8, term.rows || 24);

    setConnState("connecting");
    setErrMsg("");

    let disposed = false;
    let retryTimer: number | undefined;
    let attempts = 0;
    let connected = false;

    const connect = () => {
      const ws = new WebSocket(API.terminalWSURL(agent.id, cols, rows, restart && !attempts, ssh, resume || connected));
      ws.binaryType = "arraybuffer";
      wsRef.current = ws;
      readyRef.current = false;
      let ended = false;
      let replayBytes = 0;
      ws.onmessage = (ev) => {
        if (disposed || wsRef.current !== ws) return;
        if (ev.data instanceof ArrayBuffer) {
          // Replaying old device queries (e.g. tmux's startup probes) can
          // cause xterm to send replies into the current shell's input.
          if (replayBytes > 0) {
            replayBytes -= ev.data.byteLength;
            term.write(new Uint8Array(ev.data), () => {
              if (!disposed && !ended && wsRef.current === ws && replayBytes === 0) readyRef.current = true;
            });
          } else term.write(new Uint8Array(ev.data));
          return;
        }
        try {
          const msg = JSON.parse(ev.data) as TerminalStatus & { type: string; error?: string; replayBytes?: number };
          if (msg.type === "status") {
            if (attempts) term.reset();
            connected = true;
            attempts = 0;
            replayBytes = msg.running ? msg.replayBytes ?? 0 : 0;
            readyRef.current = msg.running && !replayBytes;
            setStatus(msg);
            setConnState(msg.running ? "open" : "exited");
            setErrMsg("");
            // An SSH terminal can remain connected behind a different tab.
            // ResizeObserver will fit it when the workspace is visible again.
            if (hostRef.current?.clientWidth && hostRef.current.clientHeight) {
              fit?.fit();
              ws.send(JSON.stringify({ type: "resize", cols: term.cols, rows: term.rows }));
              if (!observe && (!ssh || document.activeElement === document.body || document.activeElement?.closest(".ssh-dock-head"))) term.focus();
            }
          } else if (msg.type === "exit" || msg.type === "error") {
            ended = true;
            readyRef.current = false;
            setStatus((s) => ({ ...s, running: false }));
            setConnState(msg.type === "error" ? "error" : "exited");
            if (ssh && msg.type === "exit" && msg.error === "exit status 255") {
              setErrMsg(t("term.sshLost"));
            } else if (ssh && /connection refused/i.test(msg.error || "")) {
              setErrMsg(t("term.sshRefused"));
            } else {
              setErrMsg(msg.error || "");
            }
          }
        } catch { /* Ignore unknown control frames. */ }
      };
      ws.onclose = () => {
        if (disposed || wsRef.current !== ws) return;
        wsRef.current = null;
        readyRef.current = false;
        if (ended) return;
        if (ssh && connected && attempts < 4) {
          setConnState("connecting");
          retryTimer = window.setTimeout(connect, 500 * 2 ** attempts++);
        } else {
          setStatus((s) => ({ ...s, running: false }));
          setConnState("error");
          setErrMsg(t("term.lost"));
        }
      };
    };
    connect();
    return () => {
      disposed = true;
      readyRef.current = false;
      window.clearTimeout(retryTimer);
      wsRef.current?.close();
      wsRef.current = null;
    };
  }, [agent.id, bootNonce, ssh, observe, detached, sessionKey, inline, web]);

  useEffect(() => {
    const el = hostRef.current;
    if (!inline || !el || detached) return;
    let mode: "start" | "restart" | "resume" = restartNextRef.current ? "restart" : resumeKey.current === sessionKey ? "resume" : "start";
    restartNextRef.current = false;
    resumeKey.current = "";
    let disposed = false;
    let retryTimer: number | undefined;
    let retries = 0;
    let connected = false;
    let unwatch: (() => void) | undefined;
    const start = () => {
      setConnState("connecting");
      setErrMsg("");
      const stream = inline({ agent: agent.id, ...ssh }, mode, (msg) => {
        if (disposed || panel.current !== stream) return;
        if (msg.type === "unavailable") { setFallback(true); return; }
        if (msg.type === "status") {
          setStatus(msg);
          setConnState("open");
          connected = true;
          retries = 0;
          mode = "resume";
          return;
        }
        setStatus({ running: false });
        setConnState(msg.type === "exit" ? "exited" : "error");
        setErrMsg(ssh && msg.error === "exit status 255" ? t("term.sshLost") : msg.error || "");
      });
      panel.current = stream;
      const focus = !ssh || document.activeElement === document.body || !!document.activeElement?.closest(".ssh-dock-head");
      unwatch = watchTerminalLayout(el, (cmd) => { void stream.send(cmd).catch(() => {}); }, focus);
      void stream.done.catch((error) => {
        if (disposed || panel.current !== stream) return;
        if (ssh && connected && retries < 4) {
          setConnState("connecting");
          retryTimer = window.setTimeout(start, 500 * 2 ** retries++);
        } else {
          setStatus({ running: false });
          setConnState("error");
          const message = String(error?.message || "");
          setErrMsg(ssh && /connection refused/i.test(message) ? t("term.sshRefused") : message || t("term.lost"));
        }
      }).finally(() => {
        if (panel.current === stream) {
          unwatch?.();
          panel.current = null;
        }
      });
    };
    start();
    return () => {
      disposed = true;
      window.clearTimeout(retryTimer);
      unwatch?.();
      panel.current?.close();
      panel.current = null;
    };
  }, [agent.id, bootNonce, detached, inline, sessionKey, ssh]);

  const sendCtrlC = () => {
    if (panel.current) { void panel.current.send({ op: "interrupt", focus: true }).catch(toastError); return; }
    const ws = wsRef.current;
    if (ws && ws.readyState === WebSocket.OPEN) {
      ws.send(JSON.stringify({ type: "input", data: "\x03" }));
      termRef.current?.focus();
    }
  };

  const clearTerm = () => {
    if (panel.current) { void panel.current.send({ op: "clear", focus: true }).catch(toastError); return; }
    termRef.current?.clear();
    termRef.current?.focus();
  };

  const restartTerm = async () => {
    if (ssh && status.running && !await confirmDialog(t("term.restartConfirm"))) return;
    restartNextRef.current = connState !== "error";
    setBootNonce((n) => n + 1);
  };

  if (detached) {
    return <div className="term-wrap">
      {renderToolbar?.({ label: status.shell || "shell", running: true })}
      <div className="term-stage"><div className="term-overlay" role="status">{t("term.detached")}</div></div>
    </div>;
  }
  const finished = connState === "exited" || connState === "error";
  const running = !!status.running && connState === "open";
  const detach = native && running && !observe ? () => {
    void detachTerminal(sessionKey, () => {
      readyRef.current = false;
      panel.current?.close();
      panel.current = null;
      wsRef.current?.close();
      wsRef.current = null;
      return native({ agent: agent.id, ...ssh });
    }).catch(toastError);
  } : undefined;
  const label = connState === "connecting" ? t("term.connecting") : observe ? t("term.observe") : status.shell || "shell";

  return (
    <div className="term-wrap">
      {renderToolbar ? renderToolbar({
        label,
        running,
        interrupt: !observe && running ? sendCtrlC : undefined,
        clear: clearTerm,
        detach,
        restart: !observe && connState !== "connecting" ? restartTerm : undefined,
      }) : <div className="term-bar">
        <div className="term-id">
          <span className={"term-dot" + (running ? " on" : "")} />
          <TerminalSquare size={14} />
          <b className="mono">{label}</b>
          {cwdName && (
            <span className="term-cwd mono" title={ssh ? t("term.initialDir", { path: status.cwd || agent.workspace }) : status.cwd || agent.workspace}>
              {cwdName}
            </span>
          )}
        </div>
        <div className="term-acts">
          {detach && <button type="button" className="term-btn" title={t("term.native")} aria-label={t("term.native")} onClick={detach}>
            <AppWindow size={14} />
          </button>}
          {!observe && running && (
            <button type="button" className="term-btn mono" title={t("term.ctrlC")} onClick={sendCtrlC}>
              <Square size={11} />
              <span>^C</span>
            </button>
          )}
          <button type="button" className="term-btn" title={t("term.clear")} onClick={clearTerm}>
            <Eraser size={13} />
          </button>
          {!observe && <button type="button" className="term-btn" title={t("term.restart")} disabled={connState === "connecting"} onClick={restartTerm}>
            <RotateCw size={13} />
          </button>}
        </div>
      </div>}

      <div className={inline && finished ? "term-stage native-finished" : "term-stage"} onClick={() => termRef.current?.focus()}>
        <div ref={hostRef} className="term-xterm" />
        {finished && (
          <div className="term-overlay" role="status" title={ssh ? agent.workspace : undefined}>
            <span className="small muted">{errMsg || t("term.exited")}</span>
            {!observe && <button type="button" className="btn pri sm" onClick={restartTerm}>
              <Play size={12} />
              {t("term.start")}
            </button>}
          </div>
        )}
      </div>
    </div>
  );
}

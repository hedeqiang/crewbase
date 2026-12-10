import "@xterm/xterm/css/xterm.css";
import "../styles/27-terminal-trace.css";
import { FitAddon } from "@xterm/addon-fit";
import { WebLinksAddon } from "@xterm/addon-web-links";
import { Terminal, type ITheme } from "@xterm/xterm";
import { useEffect, useMemo, useRef, useState } from "react";
import { Eraser, Play, RotateCw, Square, TerminalSquare } from "lucide-react";
import { API, type AgentView, type TerminalStatus } from "../api";
import { t } from "../i18n";

const DARK_THEME: ITheme = {
  background: "#14161a",
  foreground: "#e6edf3",
  cursor: "#5aacff",
  cursorAccent: "#14161a",
  selectionBackground: "rgba(31, 143, 255, 0.30)",
  black: "#484f58",
  red: "#ff7b72",
  green: "#3fb950",
  yellow: "#d29922",
  blue: "#58a6ff",
  magenta: "#bc8cff",
  cyan: "#39c5cf",
  white: "#b1bac4",
  brightBlack: "#6e7681",
  brightRed: "#ffa198",
  brightGreen: "#56d364",
  brightYellow: "#e3b341",
  brightBlue: "#79c0ff",
  brightMagenta: "#d2a8ff",
  brightCyan: "#56d4dd",
  brightWhite: "#f0f6fc",
};

const LIGHT_THEME: ITheme = {
  background: "#ffffff",
  foreground: "#1f2328",
  cursor: "#007cf7",
  cursorAccent: "#ffffff",
  selectionBackground: "rgba(0, 124, 247, 0.22)",
  black: "#24292f",
  red: "#cf222e",
  green: "#15803d",
  yellow: "#a16207",
  blue: "#0969da",
  magenta: "#7e22ce",
  cyan: "#0e7490",
  white: "#6e7781",
  brightBlack: "#57606a",
  brightRed: "#b91c1c",
  brightGreen: "#16a34a",
  brightYellow: "#ca8a04",
  brightBlue: "#0284c7",
  brightMagenta: "#9333ea",
  brightCyan: "#0891b2",
  brightWhite: "#8c959f",
};

function isDarkMode(): boolean {
  const attr = document.documentElement.getAttribute("data-theme");
  if (attr === "dark") return true;
  if (attr === "light") return false;
  return window.matchMedia?.("(prefers-color-scheme: dark)").matches ?? false;
}

export function TerminalTab({ agent }: { agent: AgentView }) {
  const hostRef = useRef<HTMLDivElement>(null);
  const termRef = useRef<Terminal | null>(null);
  const fitRef = useRef<FitAddon | null>(null);
  const wsRef = useRef<WebSocket | null>(null);
  const [status, setStatus] = useState<TerminalStatus>({ running: false });
  const [connState, setConnState] = useState<"connecting" | "open" | "exited" | "error">("connecting");
  const [errMsg, setErrMsg] = useState("");
  const [bootNonce, setBootNonce] = useState(0);
  const restartNextRef = useRef(false);

  const cwdName = useMemo(() => {
    const p = status.cwd || agent.workspace || "";
    if (!p) return "";
    const parts = p.split(/[\\/]/).filter(Boolean);
    return parts[parts.length - 1] || p;
  }, [status.cwd, agent.workspace]);

  // Mount xterm.js once per agent, sync theme & ResizeObserver.
  useEffect(() => {
    const el = hostRef.current;
    if (!el) return;

    const term = new Terminal({
      cursorBlink: true,
      cursorStyle: "bar",
      fontFamily: '"JetBrains Mono", "SF Mono", ui-monospace, SFMono-Regular, Menlo, Consolas, monospace',
      fontSize: 12.5,
      lineHeight: 1.4,
      scrollback: 5000,
      macOptionIsMeta: true,
      allowProposedApi: false,
      theme: isDarkMode() ? DARK_THEME : LIGHT_THEME,
    });
    const fit = new FitAddon();
    term.loadAddon(fit);
    term.loadAddon(new WebLinksAddon());
    term.open(el);
    termRef.current = term;
    fitRef.current = fit;

    const sendResize = () => {
      try {
        fit.fit();
      } catch {
        return;
      }
      const ws = wsRef.current;
      if (ws && ws.readyState === WebSocket.OPEN && term.cols > 0 && term.rows > 0) {
        ws.send(JSON.stringify({ type: "resize", cols: term.cols, rows: term.rows }));
      }
    };

    // Initial fit once layout settles
    const raf = requestAnimationFrame(() => {
      sendResize();
      term.focus();
    });

    const ro = new ResizeObserver(() => sendResize());
    ro.observe(el);

    // Sync light/dark theme live when user toggles theme in Settings
    const applyTheme = () => {
      term.options.theme = isDarkMode() ? DARK_THEME : LIGHT_THEME;
    };
    const mo = new MutationObserver(applyTheme);
    mo.observe(document.documentElement, { attributes: true, attributeFilter: ["data-theme"] });
    const mq = window.matchMedia?.("(prefers-color-scheme: dark)");
    mq?.addEventListener?.("change", applyTheme);

    // Forward all user input directly to PTY over WebSocket
    const dataDisp = term.onData((data) => {
      const ws = wsRef.current;
      if (ws && ws.readyState === WebSocket.OPEN) {
        ws.send(JSON.stringify({ type: "input", data }));
      }
    });
    const binDisp = term.onBinary((data) => {
      const ws = wsRef.current;
      if (ws && ws.readyState === WebSocket.OPEN) {
        const bytes = new Uint8Array(data.length);
        for (let i = 0; i < data.length; i++) bytes[i] = data.charCodeAt(i) & 0xff;
        ws.send(bytes);
      }
    });

    return () => {
      cancelAnimationFrame(raf);
      ro.disconnect();
      mo.disconnect();
      mq?.removeEventListener?.("change", applyTheme);
      dataDisp.dispose();
      binDisp.dispose();
      term.dispose();
      termRef.current = null;
      fitRef.current = null;
    };
  }, [agent.id]);

  // Connect WebSocket PTY stream (re-runs on agent change or manual Restart).
  useEffect(() => {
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

    const ws = new WebSocket(API.terminalWSURL(agent.id, cols, rows, restart));
    ws.binaryType = "arraybuffer";
    wsRef.current = ws;

    ws.onopen = () => {
      setConnState("open");
      try {
        fit?.fit();
        if (term.cols > 0 && term.rows > 0) {
          ws.send(JSON.stringify({ type: "resize", cols: term.cols, rows: term.rows }));
        }
      } catch {
        /* ignore */
      }
      term.focus();
    };

    ws.onmessage = (ev) => {
      if (ev.data instanceof ArrayBuffer) {
        term.write(new Uint8Array(ev.data));
        return;
      }
      if (typeof ev.data === "string") {
        try {
          const msg = JSON.parse(ev.data) as {
            type: string;
            running?: boolean;
            pid?: number;
            cwd?: string;
            shell?: string;
            error?: string;
          };
          if (msg.type === "status") {
            setStatus({
              running: !!msg.running,
              pid: msg.pid,
              cwd: msg.cwd,
              shell: msg.shell,
            });
            setConnState(msg.running ? "open" : "exited");
          } else if (msg.type === "exit") {
            setStatus((s) => ({ ...s, running: false }));
            setConnState("exited");
          } else if (msg.type === "error") {
            setErrMsg(msg.error || "terminal error");
            setConnState("error");
          }
        } catch {
          term.write(ev.data);
        }
      }
    };

    ws.onerror = () => {
      setConnState("error");
    };

    ws.onclose = () => {
      if (wsRef.current === ws) {
        wsRef.current = null;
      }
    };

    return () => {
      if (wsRef.current === ws) {
        wsRef.current = null;
      }
      ws.close();
    };
  }, [agent.id, bootNonce]);

  const sendCtrlC = () => {
    const ws = wsRef.current;
    if (ws && ws.readyState === WebSocket.OPEN) {
      ws.send(JSON.stringify({ type: "input", data: "\x03" }));
      termRef.current?.focus();
    }
  };

  const clearTerm = () => {
    termRef.current?.clear();
    termRef.current?.focus();
  };

  const restartTerm = () => {
    restartNextRef.current = true;
    setBootNonce((n) => n + 1);
  };

  return (
    <div className="term-wrap">
      <div className="term-bar">
        <div className="term-id">
          <span className={"term-dot" + (status.running && connState === "open" ? " on" : "")} />
          <TerminalSquare size={14} />
          <b className="mono">{status.shell || "shell"}</b>
          {cwdName && (
            <span className="term-cwd mono" title={status.cwd || agent.workspace}>
              {cwdName}
            </span>
          )}
        </div>
        <div className="term-acts">
          {status.running && (
            <button type="button" className="term-btn mono" title={t("term.ctrlC")} onClick={sendCtrlC}>
              <Square size={11} />
              <span>^C</span>
            </button>
          )}
          <button type="button" className="term-btn" title={t("term.clear")} onClick={clearTerm}>
            <Eraser size={13} />
          </button>
          <button type="button" className="term-btn" title={t("term.restart")} onClick={restartTerm}>
            <RotateCw size={13} />
          </button>
        </div>
      </div>

      <div className="term-stage" onClick={() => termRef.current?.focus()}>
        <div ref={hostRef} className="term-xterm" />
        {(connState === "exited" || connState === "error") && (
          <div className="term-overlay">
            <span className="small muted">{errMsg || t("term.readyHint")}</span>
            <button type="button" className="btn pri sm" onClick={restartTerm}>
              <Play size={12} />
              {t("term.start")}
            </button>
          </div>
        )}
      </div>
    </div>
  );
}

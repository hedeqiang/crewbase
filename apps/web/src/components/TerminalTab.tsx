import "../styles/27-terminal-trace.css";
import { useEffect, useMemo, useRef, useState } from "react";
import { Copy, Eraser, Play, RotateCw, Square, TerminalSquare } from "lucide-react";
import { API, type AgentView, type TerminalStatus } from "../api";
import { copyText } from "../clipboard";
import { t } from "../i18n";
import { isComposing } from "../ime";
import { toast } from "../store";

const MAX_DISPLAY_CHARS = 80_000;
const QUICK_CMDS = ["pwd", "ls -la", "git status"];

interface AnsiSeg {
  text: string;
  fg?: string;
  bold?: boolean;
  dim?: boolean;
  underline?: boolean;
}

const ANSI_COLORS: Record<number, string> = {
  30: "#6b7280",
  31: "#f87171",
  32: "#34d399",
  33: "#fbbf24",
  34: "#60a5fa",
  35: "#c084fc",
  36: "#22d3ee",
  37: "#e5e7eb",
  90: "#9ca3af",
  91: "#fca5a5",
  92: "#6ee7b7",
  93: "#fde68a",
  94: "#93c5fd",
  95: "#d8b4fe",
  96: "#67e8f9",
  97: "#ffffff",
};

/** Clean terminal control noise (OSC titles, non-SGR CSI cursor/mode codes, CR)
 *  and parse SGR color/style escapes into lightweight spans. */
function parseAnsi(raw: string): AnsiSeg[] {
  // Strip DCS (ESC P ... ST), APC (ESC _ ... ST), and OSC (ESC ] ... BEL/ST) sequences
  let s = raw
    .replace(/\x1bP[\s\S]*?(?:\x1b\\|\x07)/g, "")
    .replace(/\x1b_[\s\S]*?(?:\x1b\\|\x07)/g, "")
    .replace(/\x1b\][^\x07\x1b]*(?:\x07|\x1b\\)/g, "");
  // Normalize CRLF -> LF, drop standalone CR progress overwrites cleanly
  s = s.replace(/\r\n/g, "\n").replace(/\r/g, "");
  // Strip private/extended CSI sequences (e.g. ESC[>4;1m, ESC[?2004h, ESC[>0q) and non-SGR CSI
  s = s
    .replace(/\x1b\[[?>=!][0-9;]*[A-Za-z]/g, "")
    .replace(/\x1b\[[0-9;]*[A-LN-Za-ln-z]/g, "");
  // Strip single-char ESC sequences like ESC=, ESC>, ESC(B
  s = s.replace(/\x1b[()][A-Za-z0-9]|\x1b[=>\\]/g, "");
  // Strip BEL
  s = s.replace(/\x07/g, "");

  const out: AnsiSeg[] = [];
  const re = /\x1b\[([0-9;]*)m/g;
  let last = 0;
  let fg: string | undefined;
  let bold = false;
  let dim = false;
  let underline = false;

  let m: RegExpExecArray | null;
  while ((m = re.exec(s)) !== null) {
    if (m.index > last) {
      out.push({ text: s.slice(last, m.index), fg, bold, dim, underline });
    }
    const codes = (m[1] || "0").split(";").map((c) => Number(c || 0));
    for (let i = 0; i < codes.length; i++) {
      const code = codes[i];
      if (code === 0) {
        fg = undefined;
        bold = dim = underline = false;
      } else if (code === 1) {
        bold = true;
      } else if (code === 2) {
        dim = true;
      } else if (code === 4) {
        underline = true;
      } else if (code === 22) {
        bold = dim = false;
      } else if (code === 24) {
        underline = false;
      } else if (code === 39) {
        fg = undefined;
      } else if (ANSI_COLORS[code]) {
        fg = ANSI_COLORS[code];
      }
    }
    last = re.lastIndex;
  }
  if (last < s.length) {
    out.push({ text: s.slice(last), fg, bold, dim, underline });
  }
  return out;
}

function stripAnsi(raw: string): string {
  return parseAnsi(raw).map((s) => s.text).join("");
}

export function TerminalTab({ agent }: { agent: AgentView }) {
  const [status, setStatus] = useState<TerminalStatus | null>(null);
  const [output, setOutput] = useState("");
  const [starting, setStarting] = useState(false);
  const [cmd, setCmd] = useState("");
  const [hist, setHist] = useState<string[]>([]);
  const [histIdx, setHistIdx] = useState(-1);
  const screenRef = useRef<HTMLDivElement>(null);
  const cmdRef = useRef<HTMLInputElement>(null);

  const appendOut = (chunk: string) => {
    setOutput((prev) => {
      const next = prev + chunk;
      return next.length > MAX_DISPLAY_CHARS ? next.slice(next.length - MAX_DISPLAY_CHARS) : next;
    });
  };

  const boot = async (restart = false) => {
    setStarting(true);
    try {
      const st = await API.terminalStart(agent.id, { cols: 96, rows: 28, restart });
      setStatus(st);
      if (restart) {
        setOutput("");
      } else if (st.buffer) {
        setOutput(st.buffer.length > MAX_DISPLAY_CHARS ? st.buffer.slice(-MAX_DISPLAY_CHARS) : st.buffer);
      }
    } catch (e: any) {
      toast(e?.message ?? String(e));
    } finally {
      setStarting(false);
    }
  };

  useEffect(() => {
    let closed = false;
    const es = new EventSource(API.terminalStreamURL(agent.id));
    es.onmessage = (e) => {
      if (closed) return;
      try {
        const ev = JSON.parse(e.data) as { kind: string; data?: string };
        if (ev.kind === "chunk" && ev.data) {
          appendOut(ev.data);
        } else if (ev.kind === "exit") {
          setStatus((s) => (s ? { ...s, running: false } : { running: false }));
        }
      } catch {
        /* ignore malformed event */
      }
    };
    void boot(false);
    return () => {
      closed = true;
      es.close();
    };
  }, [agent.id]);

  // Auto-scroll to bottom as live PTY chunks arrive.
  useEffect(() => {
    const el = screenRef.current;
    if (el) {
      el.scrollTop = el.scrollHeight;
    }
  }, [output]);

  const sendRaw = async (data: string) => {
    try {
      await API.terminalInput(agent.id, data);
    } catch (e: any) {
      toast(e?.message ?? String(e));
    }
  };

  const runCommand = async (line: string) => {
    const trimmed = line.trim();
    if (!status?.running) {
      await boot(false);
    }
    await sendRaw(line + "\n");
    if (trimmed) {
      setHist((h) => [trimmed, ...h.filter((x) => x !== trimmed)].slice(0, 50));
    }
    setHistIdx(-1);
    setCmd("");
    cmdRef.current?.focus();
  };

  const segments = useMemo(() => parseAnsi(output), [output]);
  const cwdName = useMemo(() => {
    const p = status?.cwd || agent.workspace || "";
    if (!p) return "";
    const parts = p.split(/[\\/]/).filter(Boolean);
    return parts[parts.length - 1] || p;
  }, [status?.cwd, agent.workspace]);

  const onScreenKeyDown = (e: React.KeyboardEvent<HTMLDivElement>) => {
    if (isComposing(e) || !status?.running) return;
    if ((e.metaKey || e.ctrlKey) && e.key.toLowerCase() === "c") {
      // Allow copying when user has selected text; otherwise send SIGINT (\x03)
      if (window.getSelection()?.toString()) return;
      e.preventDefault();
      void sendRaw("\x03");
      return;
    }
    if (e.ctrlKey && e.key.toLowerCase() === "d") {
      e.preventDefault();
      void sendRaw("\x04");
      return;
    }
    if (e.ctrlKey && e.key.toLowerCase() === "l") {
      e.preventDefault();
      setOutput("");
      void sendRaw("\x0c");
      return;
    }
    if (e.metaKey) return;
    if (e.key === "Enter") {
      e.preventDefault();
      void sendRaw("\r");
    } else if (e.key === "Backspace") {
      e.preventDefault();
      void sendRaw("\x7f");
    } else if (e.key === "Tab") {
      e.preventDefault();
      void sendRaw("\t");
    } else if (e.key === "ArrowUp") {
      e.preventDefault();
      void sendRaw("\x1b[A");
    } else if (e.key === "ArrowDown") {
      e.preventDefault();
      void sendRaw("\x1b[B");
    } else if (e.key === "ArrowRight") {
      e.preventDefault();
      void sendRaw("\x1b[C");
    } else if (e.key === "ArrowLeft") {
      e.preventDefault();
      void sendRaw("\x1b[D");
    } else if (e.key.length === 1) {
      e.preventDefault();
      void sendRaw(e.key);
    }
  };

  return (
    <div className="term-wrap">
      <div className="term-bar">
        <div className="term-id">
          <span className={"term-dot" + (status?.running ? " on" : "")} />
          <TerminalSquare size={14} />
          <b className="mono">{status?.shell || "shell"}</b>
          {cwdName && (
            <span className="term-cwd mono" title={status?.cwd || agent.workspace}>
              {cwdName}
            </span>
          )}
        </div>
        <div className="term-acts">
          {status?.running && (
            <button type="button" className="term-btn mono" title={t("term.ctrlC")} onClick={() => void sendRaw("\x03")}>
              <Square size={11} />
              <span>^C</span>
            </button>
          )}
          <button
            type="button"
            className="term-btn"
            title={t("term.clear")}
            onClick={() => setOutput("")}
          >
            <Eraser size={12} />
          </button>
          <button
            type="button"
            className="term-btn"
            title={t("term.copy")}
            onClick={() =>
              void copyText(stripAnsi(output)).then((ok) => toast(ok ? t("msg.copied") : t("msg.copyFailed")))
            }
          >
            <Copy size={12} />
          </button>
          <button
            type="button"
            className="term-btn"
            disabled={starting}
            title={t("term.restart")}
            onClick={() => void boot(true)}
          >
            <RotateCw size={12} className={starting ? "spin-ico" : ""} />
          </button>
        </div>
      </div>

      <div
        ref={screenRef}
        className="term-screen mono"
        tabIndex={0}
        role="textbox"
        aria-label={t("panel.terminal")}
        onKeyDown={onScreenKeyDown}
      >
        {segments.length === 0 ? (
          <span className="term-placeholder">
            {starting ? t("term.starting") : t("term.readyHint")}
          </span>
        ) : (
          segments.map((seg, i) => (
            <span
              key={i}
              style={{
                color: seg.fg,
                fontWeight: seg.bold ? 600 : undefined,
                opacity: seg.dim ? 0.65 : undefined,
                textDecoration: seg.underline ? "underline" : undefined,
              }}
            >
              {seg.text}
            </span>
          ))
        )}
      </div>

      <div className="term-quick">
        {QUICK_CMDS.map((q) => (
          <button key={q} type="button" className="term-chip mono" onClick={() => void runCommand(q)}>
            {q}
          </button>
        ))}
        {!status?.running && (
          <button type="button" className="term-chip start" onClick={() => void boot(true)}>
            <Play size={11} />
            {t("term.start")}
          </button>
        )}
      </div>

      <form
        className="term-input-row"
        onSubmit={(e) => {
          e.preventDefault();
          void runCommand(cmd);
        }}
      >
        <span className="term-prompt mono">$</span>
        <input
          ref={cmdRef}
          className="term-in mono"
          value={cmd}
          onChange={(e) => setCmd(e.target.value)}
          placeholder={t("term.inputPh")}
          autoComplete="off"
          spellCheck={false}
          onKeyDown={(e) => {
            if (isComposing(e)) return;
            if (e.key === "ArrowUp" && hist.length > 0) {
              e.preventDefault();
              const next = Math.min(histIdx + 1, hist.length - 1);
              setHistIdx(next);
              setCmd(hist[next]);
            } else if (e.key === "ArrowDown" && histIdx >= 0) {
              e.preventDefault();
              const next = histIdx - 1;
              setHistIdx(next);
              setCmd(next < 0 ? "" : hist[next]);
            }
          }}
        />
        <button type="submit" className="btn pri sm">
          {t("term.run")}
        </button>
      </form>
    </div>
  );
}

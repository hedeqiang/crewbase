import { useEffect, useRef, useState } from "react";
import { t } from "../i18n";
import { isComposing } from "../ime";

/** A confirmation asked with the app's own dialog (theme, language, Esc),
 *  instead of the browser's window.confirm. Resolves true on OK. */
export interface ConfirmOptions {
  /** the question; a first line becomes the title, the rest the body */
  text: string;
  /** label of the confirming button (default: OK in the UI's language) */
  ok?: string;
  /** a destructive action: the button is red */
  danger?: boolean;
}

type Pending = ConfirmOptions & { done: (v: boolean) => void };

let show: ((p: Pending) => void) | null = null;

/** The button for a question that starts with its verb ("删除 X？",
 *  "Disconnect X?"): that verb, which says what will happen; else OK. */
const VERBS_ZH = ["确定删除", "删除", "移除", "断开", "放弃", "退出登录", "撤销", "归档", "解散", "停止"];
function verbOf(text: string): string | null {
  const s = text.trim();
  for (const v of VERBS_ZH) if (s.startsWith(v)) return v.replace(/^确定/, "");
  const m = /^(Delete|Remove|Disconnect|Discard|Sign out|Revoke|Archive|Dissolve|Stop)\b/i.exec(s);
  return m ? m[1][0].toUpperCase() + m[1].slice(1) : null;
}

export function splitQuestion(s: string): [string, string] {
  let i = s.indexOf("？");
  if (i < 0) {
    const m = /\?(?=\s+[A-Z\u4e00-\u9fff]|\s*$)/.exec(s);
    i = m ? m.index : -1;
  }
  if (i < 0) {
    const [first, ...rest] = s.split("\n");
    return [first, rest.join("\n").trim()];
  }
  return [s.slice(0, i + 1).trim(), s.slice(i + 1).trim()];
}

/** Asks; falls back to window.confirm before the host is mounted. */
export function confirmDialog(o: ConfirmOptions | string): Promise<boolean> {
  const opts = typeof o === "string" ? { text: o, danger: true } : o;
  if (!show) return Promise.resolve(window.confirm(opts.text));
  return new Promise((done) => show!({ ...opts, done }));
}

/** Mounted once (App), renders queued confirmations one at a time. */
export function ConfirmHost() {
  const [queue, setQueue] = useState<Pending[]>([]);
  const p = queue[0] ?? null;
  const okRef = useRef<HTMLButtonElement>(null);
  const cancelRef = useRef<HTMLButtonElement>(null);
  const prevFocus = useRef<HTMLElement | null>(null);
  const queueRef = useRef<Pending[]>(queue);
  const settledRef = useRef<WeakSet<Pending>>(new WeakSet());
  queueRef.current = queue;
  const settle = (item: Pending, v: boolean) => {
    if (settledRef.current.has(item)) return;
    settledRef.current.add(item);
    setQueue((q) => (q[0] === item ? q.slice(1) : q.filter((x) => x !== item)));
    item.done(v);
  };
  useEffect(() => {
    const settled = settledRef.current; // created once, never replaced
    show = (x) =>
      setQueue((q) => {
        if (q.length === 0 && document.activeElement instanceof HTMLElement) {
          prevFocus.current = document.activeElement;
        }
        return [...q, x];
      });
    return () => {
      show = null;
      for (const item of queueRef.current) {
        if (!settled.has(item)) {
          settled.add(item);
          item.done(false);
        }
      }
    };
  }, []);
  useEffect(() => {
    if (!p) return;
    const onKey = (e: KeyboardEvent) => {
      if (e.key === "Escape" && !isComposing(e)) {
        e.preventDefault();
        e.stopImmediatePropagation();
        settle(p, false);
      } else if (e.key === "Tab") {
        // it is the top dialog wherever it sits in the DOM: Tab stays on its two buttons
        e.preventDefault();
        (document.activeElement === cancelRef.current ? okRef : cancelRef).current?.focus();
      } else if (e.key === "Enter" && e.repeat) {
        // the Enter still held from the form that asked is not an answer
        e.preventDefault();
      }
    };
    window.addEventListener("keydown", onKey, true);
    return () => window.removeEventListener("keydown", onKey, true);
  }, [p]);
  useEffect(() => {
    if (p) {
      // asked from a menu item: that item is gone, and its menu has handed
      // focus back to the button that opened it
      const now = document.activeElement;
      if (!prevFocus.current?.isConnected && now instanceof HTMLElement && now !== document.body && !now.closest(".cfm")) prevFocus.current = now;
      // a destructive answer is never one stray Enter away
      (p.danger ? cancelRef : okRef).current?.focus();
    } else if (prevFocus.current) {
      const el = prevFocus.current;
      prevFocus.current = null;
      if (el.isConnected) el.focus();
    }
  }, [p]);
  if (!p) return null;
  const answer = (v: boolean) => settle(p, v);
  // "删除 X？工作区会保留。" → title "删除 X？", body the rest. zh asks
  // with a full-width ？ (names typed with an ASCII "?" stay whole); en with
  // a "?" ending the text or followed by a new sentence.
  const [title, body] = splitQuestion(p.text);
  return (
    <>
      <div className="scrim cfmscrim" onClick={() => answer(false)} />
      <div
        className="modal sm cfm"
        role="alertdialog"
        aria-modal="true"
        aria-label={title}
        onKeyDown={(e) => {
          if (isComposing(e)) return;
          if (e.key === "Escape") {
            e.preventDefault();
            e.stopPropagation();
            answer(false);
          }
        }}
      >
        <div className="mhd">
          <b>{title}</b>
        </div>
        {body && (
          <div className="mbd">
            <p className="small" style={{ margin: 0, whiteSpace: "pre-line" }}>
              {body}
            </p>
          </div>
        )}
        <div className="mft">
          <button ref={cancelRef} className="btn ghost" type="button" onClick={() => answer(false)}>
            {t("common.cancel")}
          </button>
          <button ref={okRef} className={"btn " + (p.danger ? "dngfill" : "pri")} type="button" onClick={() => answer(true)}>
            {p.ok ?? verbOf(p.text) ?? t("common.ok")}
          </button>
        </div>
      </div>
    </>
  );
}

import { excerpt } from "../MsgExtras";
import { useEffect, useState, type ReactNode } from "react";
import { Check, ChevronDown, ChevronRight, CircleX, CircleMinus, Hand, ShieldCheck, ShieldX, ChevronUp } from "lucide-react";
import { useRawURL } from "../../api";
import { extractDsResult, queryCard } from "../../lib/dataResults";
import { catalogStep } from "../../lib/catalogStep";
import { ChatQueryResults } from "./ChatQueryResults";
import { t, type Key } from "../../i18n";
import { isComposing } from "../../ime";
import { argsFull, argsPreview, type ComputerAction, type Decision, type Step, type TurnPart } from "../../projection";
import { openSubRun } from "../../store";

/** How a finished step went: a declined approval or a command's non-zero
 *  exit (grep finding nothing, cat of a missing file) is not a failure of
 *  the tool, and is not shown as one. */
export type Outcome = "ok" | "declined" | "exit" | "error" | "unconfirmed";

function unconfirmed(c: ComputerAction) {
  // Observations and screenshots also omit done, but have no action note.
  return c.ok && !c.done && !!c.note;
}

export function outcome(s: Step): Outcome {
  const r = s.result;
  if (!r?.isError) return s.computer?.some(unconfirmed) ? "unconfirmed" : "ok";
  if (/^not approved \(/.test(r.content)) return "declined";
  if (/^Exit code: [1-9]\d*\n/.test(r.content)) return "exit";
  return "error";
}

/** What an agent said about the pictures it made: one line, the rest a
 *  click away (the pictures are the answer). */
export function FoldedWords({ text, children }: { text: string; children: ReactNode }) {
  const [open, setOpen] = useState(false);
  if (open)
    return (
      <div className="foldw on">
        {children}
        <button type="button" className="foldbtn" onClick={() => setOpen(false)}>
          <ChevronUp size={13} />
          {t("media.lessWords")}
        </button>
      </div>
    );
  return (
    <button type="button" className="foldw" onClick={() => setOpen(true)} title={t("media.moreWords")} aria-expanded={false}>
      <span className="foldl">{excerpt(text, 120)}</span>
      <ChevronDown size={13} className="foldc" />
    </button>
  );
}

/** The image calls whose pictures are shown in the turn need no step line
 *  of their own (a failed one keeps its line: it says why). */
export function withoutMediaSteps(parts: TurnPart[]): TurnPart[] {
  const shown = new Set(parts.flatMap((p) => (p.k === "media" ? [...(p.m.calls ?? []), ...(p.m.call ? [p.m.call] : [])] : [])));
  if (!shown.size) return parts;
  return parts.flatMap((p): TurnPart[] => {
    if (p.k !== "steps") return [p];
    const steps = p.steps.filter((st) => !(shown.has(st.call.id) && st.result && !st.result.isError));
    return steps.length ? [{ ...p, steps }] : [];
  });
}

/** What a run of steps did, in words: 写了 3 个文件 · 跑了 2 条命令 · 搜了 1 次
 *  (the kinds that happened, most first; the step count when nothing fits). */
const WORK_KINDS: { key: Key; tools: string[] }[] = [
  { key: "work.wrote", tools: ["write_file", "edit_file", "library_save", "memory_add"] },
  { key: "work.ran", tools: ["bash", "computer_script", "computer_shortcut"] },
  { key: "work.read", tools: ["read_file", "list_dir", "library_read", "note_read"] },
  { key: "work.searched", tools: ["web_search", "library_search", "search_tools", "grep_search", "glob_files"] },
  { key: "work.queried", tools: ["ds_list", "ds_list_targets", "ds_search_schema", "ds_describe", "ds_query", "ds_save_verified", "ds_send_lark"] },
  { key: "work.opened", tools: ["web_fetch", "browser_open", "browser_navigate"] },
  { key: "work.made", tools: ["show_page", "image_generate", "video_generate", "preview_open"] },
  { key: "work.handed", tools: ["delegate"] },
];
export function workSummary(steps: Step[]): string | null {
  const counts: { key: Key; n: number }[] = [];
  let other = 0;
  for (const st of steps) {
    const k = WORK_KINDS.find((w) => w.tools.includes(st.call.name) || (w.key === "work.opened" && st.call.name.startsWith("browser_")) || (w.key === "work.ran" && st.call.name.startsWith("computer_")));
    if (!k) {
      other++;
      continue;
    }
    const c = counts.find((x) => x.key === k.key);
    if (c) c.n++;
    else counts.push({ key: k.key, n: 1 });
  }
  if (!counts.length) return steps.length ? t("chat.steps", { n: steps.length }) : null;
  counts.sort((a, b) => b.n - a.n);
  const parts = counts.slice(0, 3).map((c) => t(c.key, { n: c.n }));
  if (counts.length > 3 || other > 0) parts.push(t("work.more", { n: steps.length }));
  return parts.join(" · ");
}

/** Rerenders every second while on (a running step's clock). */
export function useTick(on: boolean) {
  const [, set] = useState(0);
  useEffect(() => {
    if (!on) return;
    const id = setInterval(() => set((n) => n + 1), 1000);
    return () => clearInterval(id);
  }, [on]);
}

/** 3 秒 / 1 分 10 秒; nothing under a second. */
export function durLabel(ms: number | undefined): string {
  if (ms === undefined || !(ms >= 1000)) return "";
  const s = Math.round(ms / 1000);
  return s < 60 ? t("dur.s", { n: s }) : t("dur.ms", { m: Math.floor(s / 60), s: s % 60 });
}

function failureMessage(s: Step): string {
  const failed = s.computer?.find((c) => !c.ok && c.error);
  if (failed?.step && failed.error) {
    return t("tool.cu.stepFailed", { n: failed.step, error: firstLine(failed.error) });
  }
  return firstLine(failed?.error || s.result?.content || "");
}

/** The first line that says something (for a one-line excerpt). */
function firstLine(s: string): string {
  return (
    s
      .split("\n")
      .map((l) => l.trim())
      .find((l) => l && !/^<\/?\w+>$/.test(l) && !/^Exit code:/.test(l)) ?? ""
  );
}

/** Summary rows for an answered ask_user step. */
function askUserRows(s: Step): { id: string; label: string; sel: string[]; custom: string }[] {
  const qs = s.elicit?.questions ?? [];
  const answers = (s.decision?.values?.answers ?? {}) as Record<string, { selected?: string[]; custom?: string }>;
  const rows: { id: string; label: string; sel: string[]; custom: string }[] = [];
  for (const q of qs) {
    const a = answers[q.id];
    const sel = Array.isArray(a?.selected) ? a.selected.filter(Boolean) : [];
    const custom = typeof a?.custom === "string" ? a.custom.trim() : "";
    if (!sel.length && !custom) continue;
    rows.push({ id: q.id, label: q.header || q.question, sel, custom });
  }
  return rows;
}

/** One-line preview for ask_user in the timeline (question while waiting, chosen answers once submitted). */
function askUserPreview(s: Step): string {
  if (s.elicit?.mode === "question" && s.decision) {
    if (s.decision.outcome !== "allowed-once") return t("el.qDoneSkipped");
    const rows = askUserRows(s);
    if (rows.length) {
      return rows
        .map((r) => {
          const picked = r.sel.join("、");
          if (picked && r.custom) return `${picked}（${r.custom}）`;
          return picked || r.custom;
        })
        .join(" · ");
    }
    return "";
  }
  const a = parsedArgs(s.call.args);
  const qs: unknown[] = Array.isArray(a.questions) ? a.questions : [];
  const first = qs[0] as { question?: unknown } | null | undefined;
  if (first && typeof first.question === "string") {
    return qs.length > 1 ? `${first.question} (+${qs.length - 1})` : first.question;
  }
  return "";
}

/** Normalized checklist entries from a task_plan tool call. */
function taskPlanRows(s: Step): { title: string; status: string; note: string }[] {
  const a = parsedArgs(s.call.args);
  if (!Array.isArray(a.tasks)) return [];
  const rows: { title: string; status: string; note: string }[] = [];
  for (const raw of a.tasks) {
    if (!raw || typeof raw !== "object") continue;
    const title = typeof raw.title === "string" ? raw.title.trim() : "";
    if (!title) continue;
    const stRaw = typeof raw.status === "string" ? raw.status.trim().toLowerCase() : "todo";
    const status =
      stRaw === "done" || stRaw === "completed" || stRaw === "complete"
        ? "done"
        : stRaw === "doing" || stRaw === "in_progress" || stRaw === "in-progress" || stRaw === "active"
          ? "doing"
          : stRaw === "blocked"
            ? "blocked"
            : "todo";
    const note = typeof raw.note === "string" ? raw.note.trim() : "";
    rows.push({ title, status, note });
  }
  return rows;
}

/** One-line preview for task_plan in the timeline (e.g. "1/4 · Build UI"). */
function taskPlanPreview(s: Step): string {
  const rows = taskPlanRows(s);
  if (!rows.length) return "";
  const done = rows.filter((r) => r.status === "done").length;
  const active = rows.find((r) => r.status === "doing") ?? rows.find((r) => r.status === "blocked");
  if (done === rows.length) return `${done}/${rows.length} · ${t("todo.allDone")}`;
  if (active) return `${done}/${rows.length} · ${active.title}`;
  return done > 0 ? `${done}/${rows.length}` : t("todo.total", { n: rows.length });
}

/** One-line preview for plan_propose in the timeline. */
function planProposePreview(s: Step): string {
  const plan = s.elicit?.plan;
  const a = parsedArgs(s.call.args);
  const title = plan?.title || (typeof a.title === "string" ? a.title.trim() : "");
  const count = plan?.steps?.length ?? (Array.isArray(a.steps) ? a.steps.length : 0);
  if (s.elicit?.mode === "plan" && s.decision) {
    const tag =
      s.decision.outcome === "allowed-once"
        ? t("el.planDoneApproved", { n: count })
        : s.decision.outcome === "rejected"
          ? t("el.planDoneRevised")
          : t("el.planDoneCancelled");
    return title ? `${title} · ${tag}` : tag;
  }
  return count > 0 && title ? `${title} (${count})` : title;
}

/** One-line preview for grep_search / glob_files in the timeline. */
function codeSearchPreview(s: Step): string {
  const a = parsedArgs(s.call.args);
  const pat = typeof a.pattern === "string" ? a.pattern.trim() : "";
  const glob = typeof a.glob === "string" ? a.glob.trim() : "";
  const dir = typeof a.path === "string" ? a.path.trim() : "";
  const parts = [pat];
  if (glob) parts.push(glob);
  if (dir && dir !== ".") parts.push(dir);
  return parts.filter(Boolean).join(" · ");
}

/** One tool call as one line: how it went, what it is, its main argument,
 *  how long it took (a clock while it runs). Its arguments and result open
 *  in place below it. live: the turn is still going (a step with no result
 *  is running; in a finished turn it was cut off). */
export function StepRow({ s, agent, live = true, suppressDsCard = false }: { s: Step; agent?: string; live?: boolean; suppressDsCard?: boolean }) {
  const [open, setOpen] = useState(false);
  const running = !s.result && !s.awaiting && live;
  useTick(running);
  const cu = computerLabel(s);
  const catalog = s.call.name.startsWith("ds_") ? catalogStep(s.call.name, parsedArgs(s.call.args), s.result?.content) : undefined;
  const label = catalog ? t(catalog.key) : toolLabel(s.call.name);
  const isAsk = s.call.name === "ask_user";
  const isPlan = s.call.name === "task_plan";
  const isPlanPropose = s.call.name === "plan_propose";
  const isSearch = s.call.name === "grep_search" || s.call.name === "glob_files";
  // a command that starts by going to the agent's own folder: that part says nothing
  const pv = catalog ? catalog.preview : cu
    ? ""
    : isAsk
      ? askUserPreview(s)
      : isPlan
        ? taskPlanPreview(s)
        : isPlanPropose
          ? planProposePreview(s)
          : isSearch
            ? codeSearchPreview(s)
            : argsPreview(s.call.args).replace(/^cd\s+\S*\/workspaces\/[^/\s]+\/?\s*&&\s*/, "");
  const shots = (s.computer ?? []).filter((c) => c.screenshot).map((c) => c.screenshot!);
  const dsResult = suppressDsCard ? null : extractDsResult(s);
  const oc = s.result ? outcome(s) : null;
  const exit = oc === "exit" ? /^Exit code: (\d+)/.exec(s.result!.content)?.[1] : undefined;
  const t0 = Date.parse(s.time);
  const took = running ? Date.now() - t0 : s.doneAt ? Date.parse(s.doneAt) - t0 : undefined;
  const parked = !!s.result?.content.startsWith(PARKED);
  return (
    <div className={"tlitem step" + (running ? " run" : "") + (oc === "error" ? " bad" : "")}>
      <button className="tlrow stephead" type="button" aria-expanded={open} onClick={() => setOpen(!open)}>
        <span className="tlic">
          {s.awaiting ? (
            <Hand size={13} className="waitc" />
          ) : running ? (
            <span className="spin sm" />
          ) : !s.result ? (
            <CircleMinus size={13} className="muted" />
          ) : oc === "error" ? (
            <CircleX size={13} className="errc" />
          ) : oc === "ok" ? (
            <Check size={13} className="okc" />
          ) : (
            <CircleMinus size={13} className="muted" />
          )}
        </span>
        {cu ? <b className="cul">{cu}</b> : label ? <b>{label}</b> : <b className="mono">{s.call.name}</b>}
        {cu && (s.computer ?? []).some((c) => c.foreground) && <span className="pill sm">{t("tool.cu.fg")}</span>}
        <span className={"pv" + (PROSE_ARGS.has(s.call.name) ? "" : " mono")}>{pv}</span>
        {running && s.progress && (
          <span className="stepexit prog" title={s.progress}>
            {t("step.progress", { text: s.progress })}
          </span>
        )}
        {s.awaiting && <span className="pill sm amber">{t(s.asking ? "el.waiting" : "appr.waiting")}</span>}
        {oc === "unconfirmed" && <span className="pill sm amber">{t("tool.cu.unconfirmed")}</span>}
        {exit && <span className="stepexit">{t("step.exit", { n: exit })}</span>}
        {!s.result && !s.awaiting && !live && <span className="stepexit">{t("step.unfinished")}</span>}
        {s.decision && !isAsk && !isPlanPropose && <DecisionTag d={s.decision} />}
        {s.sub && (
          <span
            className="steplink"
            role="link"
            tabIndex={0}
            onClick={(e) => {
              e.stopPropagation();
              openSubRun(s.sub!);
            }}
            onKeyDown={(e) => {
              if (isComposing(e)) return;
              if (e.key === "Enter") {
                e.stopPropagation();
                openSubRun(s.sub!);
              }
            }}
          >
            {t("sub.view")}
          </span>
        )}
        <ChevronRight size={13} className="ch" />
        <span className="tlmeta">{durLabel(took)}</span>
      </button>
      {/* a failure says why without a click */}
      {oc === "error" && !open && <div className="steperr">{failureMessage(s)}</div>}
      {shots.length > 0 && agent && (
        <div className="cushots">
          {shots.map((p) => (
            <CuShot key={p} agent={agent} path={p} />
          ))}
        </div>
      )}
      {dsResult && <ChatQueryResults cards={[queryCard(s, dsResult)]} />}
      {open && (
        <div className="stepbody">
          {isAsk && s.elicit?.mode === "question" && s.decision ? (
            s.decision.outcome === "allowed-once" ? (
              <div className="elq-done-rows elq-step-qa">
                {askUserRows(s).map((r) => (
                  <div className="elq-done-row" key={r.id}>
                    <span className="elq-done-k">{r.label}:</span>
                    {r.sel.length > 0 && <span className="elq-done-v">{r.sel.join("、")}</span>}
                    {r.custom && (
                      <span className="elq-done-c">
                        {r.sel.length > 0 ? `（${t("el.qCustomTag")}：${r.custom}）` : r.custom}
                      </span>
                    )}
                  </div>
                ))}
              </div>
            ) : (
              <p className="small muted">{t("el.qDoneSkipped")}</p>
            )
          ) : isPlanPropose && s.elicit?.mode === "plan" && s.elicit.plan ? (
            <div className="elp-step-view">
              <div className="elp-title">{s.elicit.plan.title}</div>
              {s.elicit.plan.summary && <p className="elp-sum">{s.elicit.plan.summary}</p>}
              {s.elicit.plan.files && s.elicit.plan.files.length > 0 && (
                <div className="elp-files">
                  {s.elicit.plan.files.map((f) => (
                    <span key={f} className="elp-file mono">
                      {f}
                    </span>
                  ))}
                </div>
              )}
              <ol className="elp-steps">
                {s.elicit.plan.steps.map((st, i) => (
                  <li key={i} className="elp-step">
                    <span className="elp-num">{i + 1}</span>
                    <span className="elp-step-txt">{st}</span>
                  </li>
                ))}
              </ol>
              {s.decision?.message && (
                <p className="small stepnote">
                  {t("el.planReviseNote")}: {s.decision.message}
                </p>
              )}
            </div>
          ) : isPlan && taskPlanRows(s).length > 0 ? (
            <ul className="tplan-list">
              {taskPlanRows(s).map((r, i) => (
                <li key={i} className={`tplan-row s-${r.status}`}>
                  <span className="tplan-dot" aria-hidden />
                  <span className="tplan-t">{r.title}</span>
                  {r.note && <span className="tplan-note">· {r.note}</span>}
                </li>
              ))}
            </ul>
          ) : (
            <>
              {s.call.name === "computer_act_batch" && (s.computer?.length ?? 0) > 0 && (
                <ol className="custeps small">
                  {s.computer!.map((c, i) => (
                    <li key={i} className={c.ok ? "" : "errc"}>
                      {cuActionLabel(c.action, { target: c.elementName || (c.element ? `[${c.element}]` : ""), text: c.text ?? "", keys: c.keys ?? "", path: (c.menu ?? []).join(" › "), app: c.appName || c.app })}
                      {unconfirmed(c) && <span className="pill sm amber" title={c.note}>{t("tool.cu.unconfirmed")}</span>}
                      {c.error ? " · " + c.error : ""}
                    </li>
                  ))}
                </ol>
              )}
              {s.decision?.message && (
                <p className="small stepnote">
                  {t("appr.noteFrom", { by: decidedBy(s.decision) })}「{s.decision.message}」
                </p>
              )}
              <ArgsView args={s.call.args} />
              {s.result &&
                (parked ? (
                  <p className="small muted">{t("appr.parked")}</p>
                ) : (
                  <OutputView content={s.result.content} error={oc === "error"} />
                ))}
            </>
          )}
        </div>
      )}
    </div>
  );
}

/** A call's arguments, one per line: short values inline, long or
 *  multi-line text (a file's content, a script) as a block of its own. */
function ArgsView({ args }: { args: unknown }) {
  const a = parsedArgs(args);
  const entries = Object.entries(a);
  if (!entries.length) {
    const raw = argsFull(args);
    return raw && raw !== "{}" ? <pre className="codeblk tlpre">{clip(raw)}</pre> : null;
  }
  return (
    <dl className="targs">
      {entries.map(([k, v]) => {
        const str = typeof v === "string" ? v : JSON.stringify(v, null, typeof v === "object" && v !== null ? 2 : 0);
        const block = str.includes("\n") || str.length > 90;
        return (
          <div key={k} className={block ? "blk" : ""}>
            <dt>{k}</dt>
            <dd>{block ? <pre className="codeblk tlpre">{clip(str)}</pre> : <code>{str}</code>}</dd>
          </div>
        );
      })}
    </dl>
  );
}

const tagged = (s: string, name: string) => new RegExp(`<${name}>\\n?([\\s\\S]*?)\\n?</${name}>`).exec(s)?.[1] ?? null;

/** A result as it reads best: a command's output and its errors apart
 *  (from its <stdout>/<stderr>), anything else as it came. */
function OutputView({ content, error }: { content: string; error: boolean }) {
  const m = /^Exit code: \d+\n([\s\S]*)$/.exec(content);
  if (m) {
    const out = tagged(m[1], "stdout");
    const err = tagged(m[1], "stderr");
    if (out !== null || err !== null)
      return (
        <>
          {out ? (
            <>
              <div className="steplbl">{t("step.result")}</div>
              <pre className="codeblk tlpre">{clip(out)}</pre>
            </>
          ) : null}
          {err ? (
            <>
              <div className="steplbl">{t("step.stderr")}</div>
              <pre className="codeblk tlpre errblk">{clip(err)}</pre>
            </>
          ) : null}
          {!out && !err && <p className="small muted steplbl">{t("step.noOutput")}</p>}
        </>
      );
  }
  if (!content.trim()) return <p className="small muted steplbl">{t("step.noOutput")}</p>;
  return (
    <>
      <div className="steplbl">{t("step.result")}</div>
      <pre className={"codeblk tlpre" + (error ? " errblk" : "")}>{clip(content)}</pre>
    </>
  );
}
const decidedBy = (d: Decision) => (d.by && d.by !== "desktop" ? d.by : t("common.you"));

/** How an approval was answered, as a small tag on its tool step. */
function DecisionTag({ d }: { d: Decision }) {
  const ok = d.outcome === "allowed-once";
  const label = ok
    ? t(d.remember ? "appr.tagAlways" : "appr.tagApproved")
    : t(d.outcome === "rejected" ? "appr.tagRejected" : d.outcome === "cancelled" ? "appr.tagCancelled" : "appr.tagUnavailable");
  const who = decidedBy(d);
  return (
    <span className={"dtag" + (ok ? " ok" : " no")} title={t(ok ? "appr.tagByOk" : "appr.tagByNo", { by: who }) + (d.message ? ` · 「${d.message}」` : "")}>
      {ok ? <ShieldCheck size={11} /> : <ShieldX size={11} />}
      {label}
    </span>
  );
}

/** A saved screenshot of a computer_* step: a thumbnail that opens full size. */
function CuShot({ agent, path }: { agent: string; path: string }) {
  const src = useRawURL(agent, path);
  const name = path.split("/").pop() ?? path;
  return (
    <a href={src} target="_blank" rel="noreferrer" title={t("att.open", { name })}>
      {src ? <img src={src} alt={name} loading="lazy" /> : <span className="thumbph" />}
    </a>
  );
}

function parsedArgs(args: unknown): Record<string, unknown> {
  if (typeof args === "string") {
    try {
      const v: unknown = JSON.parse(args);
      return v && typeof v === "object" ? (v as Record<string, unknown>) : {};
    } catch {
      return {};
    }
  }
  return args && typeof args === "object" ? (args as Record<string, unknown>) : {};
}

type CuVars = { target: string; text: string; keys: string; path: string; app: string };

/** One computer action in words: "点击 新建备忘录", "按 cmd+n". */
function cuActionLabel(action: string, v: CuVars): string {
  switch (action) {
    case "press":
    case "click":
    case "double_click":
    case "right_click":
      return t(v.target ? "tool.cu.click" : "tool.cu.clickApp", v);
    case "set_value":
      return t("tool.cu.set", v);
    case "focus":
      return t("tool.cu.focus", v);
    case "type":
      return t("tool.cu.type", { ...v, text: v.text.length > 40 ? v.text.slice(0, 40) + "…" : v.text });
    case "key":
      return t("tool.cu.key", v);
    case "menu":
      return t("tool.cu.menu", v);
    case "scroll":
      return t("tool.cu.scroll", v);
    case "drag":
      return t("tool.cu.drag", v);
    case "observe":
      return t("tool.cu.observe", v);
    case "open":
      return t("tool.cu.open", v);
  }
  return t("tool.cu.act", v);
}

/** computer_* steps in words ("查看 备忘录", "点击 新建备忘录"); null for other tools. */
function computerLabel(s: Step): string | null {
  const n = s.call.name;
  if (!n.startsWith("computer_")) return null;
  const a = parsedArgs(s.call.args);
  const logs = s.computer ?? [];
  const app = String(logs[0]?.appName || a.app || "");
  switch (n) {
    case "computer_apps":
      return t("tool.cu.apps");
    case "computer_observe":
      return t("tool.cu.observe", { app });
    case "computer_open":
      return t("tool.cu.open", { app });
    case "computer_act_batch":
      return t("tool.cu.batch", { app, n: logs[0]?.steps ?? (Array.isArray(a.actions) ? a.actions.length : logs.length) });
    case "computer_script":
      return app ? t("tool.cu.scriptApp", { app }) : t("tool.cu.script");
    case "computer_shortcut":
      return t("tool.cu.shortcut", { name: String(a.name ?? "") });
    case "computer_shortcuts":
      return t("tool.cu.shortcuts");
  }
  const l = logs[logs.length - 1];
  const at = a.x != null && a.y != null ? `(${Math.round(Number(a.x))}, ${Math.round(Number(a.y))})` : "";
  return cuActionLabel(String(a.action ?? ""), {
    target: l?.elementName || (a.element ? `[${a.element}]` : at),
    text: String(a.text ?? ""),
    keys: String(a.keys ?? ""),
    path: Array.isArray(a.menu) ? a.menu.join(" › ") : "",
    app,
  });
}

/** Readable names of common tools (others show their tool name). */
const TOOL_LABELS: Record<string, Key> = {
  delegate: "tool.delegate",
  bash: "tool.bash",
  request_secret: "tool.requestSecret",
  ask_user: "tool.askUser",
  plan_propose: "tool.planPropose",
  preview_open: "tool.previewOpen",
  delete_file: "tool.delete",
  show_page: "tool.page",
  library_save: "tool.libSave",
  library_search: "tool.libSearch",
  library_read: "tool.libRead",
  react: "tool.react",
  search_tools: "tool.findTools",
  read_file: "tool.read",
  write_file: "tool.write",
  edit_file: "tool.edit",
  list_dir: "tool.list",
  grep_search: "tool.grepSearch",
  glob_files: "tool.globFiles",
  diagnostics: "tool.diagnostics",
  web_fetch: "tool.fetch",
  web_search: "tool.search",
  browser_open: "tool.browse",
  browser_click: "tool.brClick",
  browser_type: "tool.brType",
  browser_navigate: "tool.brNav",
  browser_read: "tool.brRead",
  browser_screenshot: "tool.brShot",
  browser_scroll: "tool.brScroll",
  browser_hover: "tool.brHover",
  browser_select: "tool.brSelect",
  browser_press_key: "tool.brKey",
  browser_tabs: "tool.brTabs",
  browser_act_batch: "tool.brBatch",
  browser_vault_fill: "tool.brVaultFill",
  browser_task: "tool.brTask",
  image_generate: "tool.image",
  video_generate: "tool.video",
  memory_add: "tool.remember",
  followup_set: "tool.followup",
  routine_create: "tool.routineCreate",
  routine_update: "tool.routineUpdate",
  task_plan: "tool.taskPlan",
  task_add: "tool.taskAdd",
  task_update: "tool.taskUpdate",
  task_list: "tool.taskList",
  task_progress: "tool.progress",
  note_read: "tool.note",
  computer_apps: "tool.cuApps",
  computer_observe: "tool.cuObserve",
  computer_act: "tool.cuAct",
  computer_act_batch: "tool.cuBatch",
  computer_open: "tool.cuOpen",
  computer_script: "tool.cuScript",
  computer_shortcut: "tool.cuShortcut",
  computer_shortcuts: "tool.cuShortcuts",
  lark_cli: "tool.larkCli",
  lark_skill: "tool.larkSkill",
  ds_list: "ds.tool.list",
  ds_list_targets: "ds.tool.catalog",
  ds_search_schema: "ds.tool.search",
  ds_describe: "ds.tool.describe",
  ds_query: "ds.tool.query",
  ds_save_verified: "ds.tool.saveVerified",
  ds_send_lark: "ds.tool.sendLark",
};
export const toolLabel = (name: string) => (TOOL_LABELS[name] ? t(TOOL_LABELS[name]) : "");
/** tools whose main argument is prose (a task, a prompt), not code */
const PROSE_ARGS = new Set(["delegate", "ask_user", "plan_propose", "task_plan", "task_add", "image_generate", "video_generate", "memory_add", "followup_set", "web_search"]);

/** Start of tools.ParkedResult: the call stopped waiting for its approval. */
const PARKED = "Waiting for the user's approval";

function clip(s: string, n = 6000) {
  return s.length > n ? s.slice(0, n) + `\n… (${s.length - n} more)` : s;
}

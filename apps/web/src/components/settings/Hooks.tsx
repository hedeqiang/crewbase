import { useEffect, useMemo, useRef, useState } from "react";
import { Check, Pencil, Play, Plus, ShieldAlert, Sparkles, Terminal, Trash2, X, Zap } from "lucide-react";
import { API, type HookEvent, type HookRunResult, type LifecycleHook, type LifecycleHookInput } from "../../api";
import { ago } from "../../format";
import { t, type Key } from "../../i18n";
import { toast, toastError, useStore } from "../../store";
import { confirmDialog } from "../Confirm";
import { Skeleton } from "../Skeleton";
import { errMsg } from "../../lib/errors";
import { leaveEditor } from "../../lib/editorGuard";
import { useUnsavedSettings } from "./unsaved";
import { Head } from "./Head";

const EVENTS: HookEvent[] = ["PreToolUse", "PostToolUse", "Stop"];
const MATCHER_CHIPS = ["edit_file, write_file", "bash", "grep_search, glob_files", "*"];
const ENV_VARS = [
  "$CREWBASE_TOOL_NAME",
  "$CREWBASE_FILE_PATH",
  "$CREWBASE_WORKSPACE",
  "$CREWBASE_AGENT",
  "$CREWBASE_HOOK_EVENT",
];

interface PresetDef {
  id: string;
  nameKey: Key;
  descKey: Key;
  event: HookEvent;
  matcher: string;
  command: string;
  timeoutSec: number;
}

const PRESETS: PresetDef[] = [
  {
    id: "gofmt",
    nameKey: "hk.preset.gofmt.name",
    descKey: "hk.preset.gofmt.desc",
    event: "PostToolUse",
    matcher: "edit_file, write_file",
    command: `case "$CREWBASE_FILE_PATH" in *.go) command -v gofmt >/dev/null 2>&1 && gofmt -w "$CREWBASE_FILE_PATH";; esac`,
    timeoutSec: 15,
  },
  {
    id: "guardEnv",
    nameKey: "hk.preset.guardEnv.name",
    descKey: "hk.preset.guardEnv.desc",
    event: "PreToolUse",
    matcher: "write_file, edit_file",
    command: `case "$CREWBASE_FILE_PATH" in *.env|*.env.*|*.pem|*.key) echo "Blocked write to sensitive file: $CREWBASE_FILE_PATH" >&2; exit 2;; esac`,
    timeoutSec: 10,
  },
  {
    id: "stopLog",
    nameKey: "hk.preset.stopLog.name",
    descKey: "hk.preset.stopLog.desc",
    event: "Stop",
    matcher: "",
    command: `printf '[%s] turn finished (%s)\\n' "$CREWBASE_AGENT" "$CREWBASE_SESSION"`,
    timeoutSec: 10,
  },
];

interface Draft {
  id?: string;
  name: string;
  description: string;
  event: HookEvent;
  matcher: string;
  agent: string;
  command: string;
  timeoutSec: number;
  enabled: boolean;
}

const EMPTY_DRAFT: Draft = {
  name: "",
  description: "",
  event: "PostToolUse",
  matcher: "edit_file, write_file",
  agent: "",
  command: "",
  timeoutSec: 15,
  enabled: true,
};

const eventTone = (ev: HookEvent) => (ev === "PreToolUse" ? "pre" : ev === "PostToolUse" ? "post" : "stop");

export function HooksPage() {
  const agentsMap = useStore((s) => s.agents);
  const agents = useMemo(() => Object.values(agentsMap), [agentsMap]);
  const [hooks, setHooks] = useState<LifecycleHook[] | null>(null);
  const [filter, setFilter] = useState<"all" | HookEvent>("all");
  const [draft, setDraft] = useState<Draft | null>(null);
  const [original, setOriginal] = useState<Draft | null>(null);
  const [loadError, setLoadError] = useState("");
  useUnsavedSettings(!!draft && JSON.stringify(original) !== JSON.stringify(draft));
  const invalidTimeout = !!draft && (!Number.isInteger(draft.timeoutSec) || draft.timeoutSec < 1 || draft.timeoutSec > 120);
  const [saving, setSaving] = useState(false);
  const [testingId, setTestingId] = useState<string | null>(null);
  const [testResults, setTestResults] = useState<Record<string, HookRunResult>>({});
  const cmdRef = useRef<HTMLTextAreaElement>(null);

  const load = async () => {
    try {
      const r = await API.lifecycleHooks();
      setHooks(r.hooks ?? []);
      setLoadError("");
    } catch (e) {
      setLoadError(errMsg(e));
    }
  };

  useEffect(() => {
    void load();
  }, []);

  const enabledCount = useMemo(() => (hooks ?? []).filter((h) => h.enabled).length, [hooks]);
  const visible = useMemo(() => {
    const list = hooks ?? [];
    if (filter === "all") return list;
    return list.filter((h) => h.event === filter);
  }, [hooks, filter]);

  const agentName = (id?: string) => {
    if (!id) return t("hk.allAgents");
    return agents.find((a) => a.id === id)?.name || id;
  };

  const openDraft = (next: Draft | null) => leaveEditor(() => {
    setOriginal(next);
    setDraft(next);
  });
  const openCreate = () => openDraft({ ...EMPTY_DRAFT });
  const openEdit = (h: LifecycleHook) =>
    openDraft({
      id: h.id,
      name: h.name,
      description: h.description ?? "",
      event: h.event,
      matcher: h.matcher ?? "",
      agent: h.agent ?? "",
      command: h.command,
      timeoutSec: h.timeoutSec || 15,
      enabled: h.enabled,
    });

  const saveDraft = async () => {
    if (!draft || invalidTimeout || saving) return;
    setSaving(true);
    try {
      const body: LifecycleHookInput = {
        name: draft.name.trim(),
        description: draft.description.trim(),
        event: draft.event,
        matcher: draft.event === "Stop" ? "" : draft.matcher.trim(),
        agent: draft.agent,
        command: draft.command.trim(),
        timeoutSec: draft.timeoutSec,
        enabled: draft.enabled,
      };
      if (draft.id) {
        await API.updateLifecycleHook(draft.id, body);
      } else {
        await API.createLifecycleHook(body);
      }
      toast(t("hk.saved"));
      setDraft(null);
      await load();
    } catch (e) {
      toastError(e);
    } finally {
      setSaving(false);
    }
  };

  const addPreset = async (p: PresetDef) => {
    try {
      await API.createLifecycleHook({
        name: t(p.nameKey),
        description: t(p.descKey),
        event: p.event,
        matcher: p.matcher,
        command: p.command,
        timeoutSec: p.timeoutSec,
        enabled: true,
      });
      toast(t("hk.saved"));
      await load();
    } catch (e) {
      toastError(e);
    }
  };

  const toggleEnabled = async (h: LifecycleHook) => {
    try {
      const r = await API.updateLifecycleHook(h.id, { enabled: !h.enabled });
      setHooks((prev) => (prev ?? []).map((x) => (x.id === h.id ? r.hook : x)));
    } catch (e) {
      toastError(e);
    }
  };

  const removeHook = async (h: LifecycleHook) => {
    const ok = await confirmDialog({
      text: t("hk.deleteAsk", { name: h.name }),
      ok: t("hk.delete"),
      danger: true,
    });
    if (!ok) return;
    try {
      await API.deleteLifecycleHook(h.id);
      toast(t("hk.deleted"));
      setTestResults((prev) => {
        const next = { ...prev };
        delete next[h.id];
        return next;
      });
      await load();
    } catch (e) {
      toastError(e);
    }
  };

  const runTest = async (h: LifecycleHook) => {
    setTestingId(h.id);
    try {
      const res = await API.testLifecycleHook(h.id, {
        agent: h.agent || agents[0]?.id || "",
        tool: h.event === "Stop" ? "" : "edit_file",
      });
      setTestResults((prev) => ({ ...prev, [h.id]: res }));
      await load();
    } catch (e) {
      toastError(e);
    } finally {
      setTestingId(null);
    }
  };

  const insertVar = (v: string) => {
    if (!draft) return;
    const el = cmdRef.current;
    if (el && typeof el.selectionStart === "number") {
      const s = el.selectionStart;
      const e = el.selectionEnd ?? s;
      const next = draft.command.slice(0, s) + v + draft.command.slice(e);
      setDraft({ ...draft, command: next });
      requestAnimationFrame(() => {
        el.focus();
        el.setSelectionRange(s + v.length, s + v.length);
      });
    } else {
      setDraft({ ...draft, command: draft.command ? `${draft.command} ${v}` : v });
    }
  };

  return (
    <>
      <Head
        title={t("set.hooks")}
        sub={t("hk.sub")}
        right={
          <button type="button" className="btn pri" disabled={saving} onClick={openCreate}>
            <Plus size={14} />
            {t("hk.new")}
          </button>
        }
      />

      <div className="vb hk-wrap">
        {draft && (
          <div className="hk-editor" inert={saving}>
            <div className="hk-ed-head">
              <b>{draft.id ? t("hk.form.edit") : t("hk.form.create")}</b>
              <button type="button" className="ix" onClick={() => openDraft(null)} aria-label={t("hk.form.cancel")}>
                <X size={15} />
              </button>
            </div>

            <div className="hk-grid">
              <label className="hk-field">
                <span>{t("hk.form.name")}</span>
                <input
                  value={draft.name}
                  onChange={(e) => setDraft({ ...draft, name: e.target.value })}
                  placeholder={t("hk.form.namePh")}
                  autoFocus
                />
              </label>
              <label className="hk-field">
                <span>{t("hk.form.desc")}</span>
                <input
                  value={draft.description}
                  onChange={(e) => setDraft({ ...draft, description: e.target.value })}
                  placeholder={t("hk.form.descPh")}
                />
              </label>
            </div>

            <div className="hk-field">
              <span>{t("hk.form.event")}</span>
              <div className="hk-ev-seg" role="group" aria-label={t("hk.form.event")}>
                {EVENTS.map((ev) => (
                  <button
                    key={ev}
                    type="button"
                    aria-pressed={draft.event === ev}
                    className={"hk-ev-opt" + (draft.event === ev ? " on" : "")}
                    data-tone={eventTone(ev)}
                    onClick={() => setDraft({ ...draft, event: ev })}
                  >
                    <span className="hk-ev-title">{t(`hk.ev.${ev}` as Key)}</span>
                    <span className="hk-ev-sub">{t(`hk.evDesc.${ev}` as Key)}</span>
                  </button>
                ))}
              </div>
            </div>

            <div className="hk-grid">
              {draft.event !== "Stop" && (
                <div className="hk-field">
                  <span>{t("hk.form.matcher")}</span>
                  <input
                    className="mono"
                    aria-label={t("hk.form.matcher")}
                    value={draft.matcher}
                    onChange={(e) => setDraft({ ...draft, matcher: e.target.value })}
                    placeholder={t("hk.form.matcherPh")}
                  />
                  <div className="hk-chips">
                    {MATCHER_CHIPS.map((m) => (
                      <button key={m} type="button" className="hk-chip" onClick={() => setDraft({ ...draft, matcher: m })}>
                        {m === "*" ? t("hk.allTools") : m}
                      </button>
                    ))}
                  </div>
                </div>
              )}

              <div className="hk-grid-sub">
                <label className="hk-field">
                  <span>{t("hk.form.agent")}</span>
                  <select value={draft.agent} onChange={(e) => setDraft({ ...draft, agent: e.target.value })}>
                    <option value="">{t("hk.form.agentAll")}</option>
                    {agents.map((a) => (
                      <option key={a.id} value={a.id}>
                        {a.name}
                      </option>
                    ))}
                  </select>
                </label>

                <label className="hk-field hk-timeout">
                  <span>{t("hk.form.timeout")}</span>
                  <input
                    type="number"
                    min={1}
                    max={120}
                    required
                    aria-invalid={invalidTimeout}
                    value={Number.isNaN(draft.timeoutSec) ? "" : draft.timeoutSec}
                    onChange={(e) => setDraft({ ...draft, timeoutSec: e.target.valueAsNumber })}
                  />
                  {invalidTimeout && <span role="alert" className="small errt">{t("common.integerRange", { min: 1, max: 120 })}</span>}
                </label>
              </div>
            </div>

            <div className="hk-field">
              <span>{t("hk.form.cmd")}</span>
              <textarea
                ref={cmdRef}
                className="mono hk-cmd"
                aria-label={t("hk.form.cmd")}
                rows={3}
                value={draft.command}
                onChange={(e) => setDraft({ ...draft, command: e.target.value })}
                placeholder={t("hk.form.cmdPh")}
              />
              <div className="hk-env-row">
                <span className="small muted">{t("hk.form.envHint")}:</span>
                <div className="hk-chips">
                  {ENV_VARS.map((v) => (
                    <button key={v} type="button" className="hk-chip mono" onClick={() => insertVar(v)}>
                      {v}
                    </button>
                  ))}
                </div>
              </div>
              <p className="small muted hk-hint">{t("hk.form.exitHint")}</p>
            </div>

            <div className="hk-ed-foot">
              <button type="button" className="btn" onClick={() => openDraft(null)}>
                {t("hk.form.cancel")}
              </button>
              <button
                type="button"
                className="btn pri"
                disabled={saving || invalidTimeout || !draft.name.trim() || !draft.command.trim()}
                onClick={saveDraft}
              >
                <Check size={14} />
                {t("hk.form.save")}
              </button>
            </div>
          </div>
        )}

        {loadError && <p role="alert" className="small errt">{loadError} <button type="button" className="btn sm" onClick={() => void load()}>{t("common.retry")}</button></p>}
        {hooks === null ? !loadError && (
          <Skeleton kind="rows" n={3} />
        ) : (
          <>
            {hooks.length > 0 && (
              <div className="hk-bar">
                <div className="hk-tabs">
                  {(["all", ...EVENTS] as const).map((ev) => {
                    const count = ev === "all" ? hooks.length : hooks.filter((h) => h.event === ev).length;
                    return (
                      <button
                        key={ev}
                        type="button"
                        className={"hk-tab" + (filter === ev ? " on" : "")}
                        onClick={() => setFilter(ev)}
                      >
                        {ev === "all" ? t("hk.filterAll") : t(`hk.ev.${ev}` as Key)}
                        <span className="hk-tab-n">{count}</span>
                      </button>
                    );
                  })}
                </div>
                <span className="small muted">{t("hk.enabledCount", { n: enabledCount, total: hooks.length })}</span>
              </div>
            )}

            {hooks.length === 0 && !draft ? (
              <div className="hk-empty">
                <div className="hk-empty-ico">
                  <Zap size={20} />
                </div>
                <b>{t("hk.empty")}</b>
                <p className="small muted">{t("hk.emptyHint")}</p>
              </div>
            ) : (
              <div className="hk-list">
                {visible.map((h) => {
                  const tr = testResults[h.id];
                  const running = testingId === h.id;
                  return (
                    <div key={h.id} className={"hk-card" + (h.enabled ? "" : " off")}>
                      <div className="hk-card-top">
                        <div className="hk-card-main">
                          <div className="hk-card-head">
                            <span className="hk-badge" data-tone={eventTone(h.event)}>
                              {t(`hk.ev.${h.event}` as Key)}
                            </span>
                            <b className="hk-title">{h.name}</b>
                          </div>
                          <div className="hk-meta-row">
                            {h.event !== "Stop" && (
                              <span className="hk-meta mono">{h.matcher || t("hk.allTools")}</span>
                            )}
                            <span className="hk-meta">{agentName(h.agent)}</span>
                            <span className="hk-meta">{h.timeoutSec}s</span>
                          </div>
                          {h.description && <p className="hk-desc">{h.description}</p>}
                          <pre className="hk-code mono">
                            <Terminal size={12} />
                            <span>{h.command}</span>
                          </pre>
                        </div>

                        <div className="hk-actions">
                          <button
                            type="button"
                            className="btn sm"
                            disabled={running}
                            onClick={() => void runTest(h)}
                            title={t("hk.test")}
                          >
                            <Play size={13} />
                            {running ? t("hk.testing") : t("hk.test")}
                          </button>
                          <button type="button" className="ix" disabled={saving} onClick={() => openEdit(h)} title={t("hk.edit")} aria-label={t("hk.edit")}>
                            <Pencil size={14} />
                          </button>
                          <button type="button" className="ix" onClick={() => void removeHook(h)} title={t("hk.delete")} aria-label={t("hk.delete")}>
                            <Trash2 size={14} />
                          </button>
                          <button
                            type="button"
                            role="switch"
                            aria-checked={h.enabled}
                            className={"tg" + (h.enabled ? " on" : "")}
                            onClick={() => void toggleEnabled(h)}
                          />
                        </div>
                      </div>

                      {h.lastRun && !tr && (
                        <div className="hk-last">
                          <span className="muted">{t("hk.lastRun")}:</span>
                          <span
                            className="hk-status"
                            data-tone={h.lastRun.blocked ? "warn" : h.lastRun.exitCode === 0 ? "ok" : "bad"}
                          >
                            {h.lastRun.blocked ? t("hk.blocked") : t("hk.exit", { code: h.lastRun.exitCode })}
                          </span>
                          <span className="muted">{t("hk.ms", { ms: h.lastRun.durationMs })}</span>
                          {h.lastRun.tool && <span className="mono muted">{h.lastRun.tool}</span>}
                          <span className="muted">{ago(h.lastRun.at)}</span>
                        </div>
                      )}

                      {tr && (
                        <div className="hk-result">
                          <div className="hk-result-head">
                            <span className="hk-status" data-tone={tr.blocked ? "warn" : tr.exitCode === 0 ? "ok" : "bad"}>
                              {tr.blocked && <ShieldAlert size={12} />}
                              {tr.blocked ? t("hk.blocked") : t("hk.exit", { code: tr.exitCode })}
                            </span>
                            <span className="small muted">{t("hk.ms", { ms: tr.durationMs })}</span>
                            <button
                              type="button"
                              className="ix hk-result-close"
                              aria-label={t("common.close")}
                              title={t("common.close")}
                              onClick={() =>
                                setTestResults((prev) => {
                                  const next = { ...prev };
                                  delete next[h.id];
                                  return next;
                                })
                              }
                            >
                              <X size={13} />
                            </button>
                          </div>
                          <pre className="hk-result-out mono">
                            {tr.error || tr.stderr || tr.stdout ? [tr.error, tr.stderr, tr.stdout].filter(Boolean).join("\n") : t("hk.noOutput")}
                          </pre>
                        </div>
                      )}
                    </div>
                  );
                })}
              </div>
            )}

            <div className="hk-presets">
              <div className="hk-presets-head">
                <Sparkles size={14} />
                <span>{t("hk.presets")}</span>
              </div>
              <div className="hk-preset-grid">
                {PRESETS.map((p) => (
                  <div key={p.id} className="hk-preset-card">
                    <div className="hk-preset-top">
                      <span className="hk-badge" data-tone={eventTone(p.event)}>
                        {t(`hk.ev.${p.event}` as Key)}
                      </span>
                      <button type="button" className="btn sm" onClick={() => void addPreset(p)}>
                        <Plus size={13} />
                        {t("hk.presetAdd")}
                      </button>
                    </div>
                    <b className="hk-preset-name">{t(p.nameKey)}</b>
                    <span className="small muted">{t(p.descKey)}</span>
                  </div>
                ))}
              </div>
            </div>
          </>
        )}
      </div>
    </>
  );
}

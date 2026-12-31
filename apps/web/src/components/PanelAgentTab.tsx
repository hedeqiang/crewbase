import "../styles/25-autonomy.css";
import { Suspense, useEffect, useState } from "react";
import { lazyRetry } from "../lib/chunks";
import { ArrowDown, ArrowUp, BookOpen, Brain, Check, ClipboardList, FileText, Folder, GitBranch, Globe, GripVertical, HeartPulse, Layers, Link2, Pencil, Plus, Search, ShieldCheck, Tag, Trash2, Wrench, X } from "lucide-react";
import { PanelLabel } from "./PanelLabel";
import { ModeIcon } from "./conversation/composerParts";
import { API, refString, type AgentView, type HeartbeatSnapshot, type ModelRef } from "../api";
import { t, type Key } from "../i18n";
import { isComposing } from "../ime";
import { activeModel, ago, allModels, effortLabel, quotaWarning, kfmt, localAgentLabel, modeLabel, modelLabel, modelMeta, modelOff, sameRef } from "../format";
import { PanelContext } from "./PanelContext";
import { chatTitle, forgetAgent, isChat, openSettings, refreshAgents, refreshSessions, setState, toast, toastError, useStore } from "../store";
import { Avatar } from "./Avatar";
import { LookPicker } from "./AvatarEditor";
import { Popover, useMenu } from "./Popover";
import { ProviderMark } from "./ProviderMark";
import { confirmDialog } from "./Confirm";
import { BadgeMarks, ProfileSection } from "./Profile";
import { AgentConnectors } from "./AgentConnectors";
import { WorkNotes } from "./Working";
import { openAutomation } from "./scheduleUtil";

const AgentMemories = lazyRetry(() => import("./Memory").then((m) => ({ default: m.AgentMemories })));

/** Models that can use provider-hosted web search / URL reading. */
export function supportsNative(r: ModelRef | null | undefined): boolean {
  if (!r) return false;
  return r.provider === "deepseek" || (r.provider === "magpie" && r.model.startsWith("deepseek/"));
}

export function AgentTab({ agent, sessionId, ssh }: { agent: AgentView; sessionId: string; ssh: boolean }) {
  const models = useStore((s) => s.models);
  const localAgents = useStore((s) => s.localAgents);
  const desktopTier = useStore((s) => s.tier === "desktop");
  const isOwner = useStore((s) => !s.me || s.me.role === "owner");
  const availLocal = !agent.primary && desktopTier && isOwner ? localAgents.filter((la) => la.installed && la.enabled) : [];
  const [deleting, setDeleting] = useState(false);
  const [role, setRole] = useState(agent.role ?? "");
  const [order, setOrder] = useState<ModelRef[]>(agent.models ?? []);
  const [drag, setDrag] = useState<number | null>(null);
  const add = useMenu();
  useEffect(() => setRole(agent.role ?? ""), [agent.role]);
  useEffect(() => setOrder(agent.models ?? []), [agent.models]);
  const active = activeModel(models, agent);
  const native = new Set(agent.nativeTools ?? []);
  const nativeOk = !agent.localAgent && order.some((r) => supportsNative(r));
  const setLocalAgent = async (id: string) => {
    if ((agent.localAgent || "") === id) return;
    try {
      await API.patchAgent(agent.id, { localAgent: id });
      await refreshAgents();
      toast(t("panel.saved"));
    } catch (e) {
      toastError(e);
    }
  };
  const setNative = async (tool: string, on: boolean) => {
    const next = new Set(native);
    if (on) next.add(tool);
    else next.delete(tool);
    try {
      await API.patchAgent(agent.id, { nativeTools: [...next] });
      toast(t("panel.saved"));
    } catch (e) {
      toastError(e);
    }
  };
  const saveOrder = async (next: ModelRef[], clearLocal = false) => {
    setOrder(next);
    try {
      await API.patchAgent(agent.id, { modelRefs: next.map((r) => refString(r)), ...(clearLocal ? { localAgent: "" } : {}) });
      if (clearLocal) await refreshAgents();
      toast(t("panel.modelsSaved", { name: agent.name }));
    } catch (e) {
      toastError(e);
      setOrder(agent.models ?? []);
    }
  };
  const move = (i: number, j: number) => {
    if (j < 0 || j >= order.length || i === j) return;
    const next = [...order];
    const [x] = next.splice(i, 1);
    next.splice(j, 0, x);
    void saveOrder(next);
  };
  const saveRole = async () => {
    if (role === (agent.role ?? "")) return;
    try {
      await API.patchAgent(agent.id, { role });
      toast(t("panel.saved"));
    } catch (e) {
      toastError(e);
    }
  };
  const setMode = async (m: string) => {
    if (m === "host") {
      setState({ hostConfirm: agent.id });
      return;
    }
    try {
      await API.patchAgent(agent.id, { mode: m });
      toast(t("comp.modeSet", { name: agent.name, mode: modeLabel(m) }));
    } catch (e) {
      toastError(e);
    }
  };
  const del = async () => {
    if (deleting) return;
    if (!(await confirmDialog(t("panel.deleteConfirm", { name: agent.name })))) return;
    setDeleting(true);
    try {
      await API.deleteAgent(agent.id);
      forgetAgent(agent.id);
      void refreshSessions();
      toast(t("panel.deleted", { name: agent.name }));
    } catch (e) {
      toastError(e);
    } finally {
      setDeleting(false);
    }
  };
  const candidates = allModels(models).filter((m) => !order.some((r) => sameRef(r, m.ref)));
  const lookM = useMenu();

  return (
    <>
      <div className="aghead">
        {agent.kind === "chat" ? (
          <Avatar agent={agent} size={34} status />
        ) : (
          <button type="button" className="aglook" ref={lookM.ref} onClick={lookM.toggle} title={t("panel.changeLook")} aria-label={t("panel.changeLook")} aria-haspopup="menu" aria-expanded={lookM.open}>
            <Avatar agent={agent} size={34} status />
          </button>
        )}
        <Popover anchor={lookM.anchor} open={lookM.open} onClose={lookM.close} width={360} className="na-lookpop">
          <LookPicker agent={agent} onChange={(p) => void API.patchAgent(agent.id, p).catch((e) => toastError(e))} />
        </Popover>
        <div className="pn-agname">
          <b>
            {isChat(agent) ? chatTitle(agent) : agent.name}
            <BadgeMarks agent={agent} />
          </b>
          <div className="small mono pn-agid">
            {agent.id}
          </div>
        </div>
        {desktopTier && !ssh && !agent.primary && !agent.ephemeral && !isChat(agent) && (
          <button type="button" className="btn sm" onClick={() => openSettings("im", "agent/" + agent.id)}>
            <Link2 size={14} />{t("imx.manageAgentGroups")}
          </button>
        )}
      </div>
      {agent.kind === "chat" && !agent.localAgent && <p className="small">{t("chat.blankNote")}</p>}
      {!ssh && agent.kind !== "chat" && <div className="psec"><PanelLabel icon={ClipboardList}>{t("panel.role")}</PanelLabel></div>}
      {!ssh && agent.kind !== "chat" && <Brief agent={agent} />}
      <div className="psec" hidden={agent.kind === "chat"}>
        <PanelLabel icon={Tag}>{t("panel.roleTag")}</PanelLabel> <span className="pn-sech">{t("panel.roleTagHint")}</span>
      </div>
      <input hidden={agent.kind === "chat"} className="fi sm" value={role} placeholder={t("panel.rolePh")} onChange={(e) => setRole(e.target.value)} onBlur={saveRole} onKeyDown={(e) => !isComposing(e) && e.key === "Enter" && (e.target as HTMLInputElement).blur()} />
      {agent.kind !== "chat" && <ProfileSection agent={agent} />}

      <div className="psec">
        <PanelLabel icon={Layers}>{t("panel.modelOrder")}</PanelLabel> {!agent.localAgent && <span className="pn-sech">{t("panel.modelOrderHint")}</span>}
      </div>
      <div className="route">
        {agent.localAgent ? (
          <div className="rt">
            <ProviderMark provider="local" model={agent.localAgent} />
            <span className="rtn">{localAgentLabel(agent.localAgent)}</span>
            <span className="r">
              <span className="pill ok">{t("panel.modelCurrent")}</span>
            </span>
            {order.length + candidates.length > 0 && (
              <span className="rtacts">
                <button className="ix" type="button" aria-label={t("panel.remove")} title={t("panel.remove")} onClick={() => void setLocalAgent("")}>
                  <X size={16} />
                </button>
              </span>
            )}
          </div>
        ) : (
          order.map((r, i) => {
            const warning = quotaWarning(models, r);
            const off = modelOff(models, r);
            return (
              <div
                key={refString(r) + i}
                className={"rt" + (drag === i ? " dragging" : "") + (off ? " off" : "")}
                draggable
                onDragStart={(e) => {
                  setDrag(i);
                  e.dataTransfer.effectAllowed = "move";
                }}
                onDragOver={(e) => e.preventDefault()}
                onDrop={(e) => {
                  e.preventDefault();
                  if (drag !== null) move(drag, i);
                  setDrag(null);
                }}
                onDragEnd={() => setDrag(null)}
              >
                <GripVertical size={16} className="grip" />
                <span className="n">{i + 1}</span>
                <ProviderMark provider={r.provider} model={r.model} />
                <span className="rtn">
                  {modelLabel(models, r)}
                  {r.effort && <span className="small"> · {effortLabel(r.effort)}</span>}
                </span>
                <span className="r">
                  {off ? (
                    <span className="pill" title={t("set.modelOffHint")}>{t("set.modelOffSkipped")}</span>
                  ) : warning ? (
                    <span className="pill red" title={warning.title}>
                      {warning.label}
                    </span>
                  ) : sameRef(active, r) ? (
                    <span className="pill ok">{t("panel.modelCurrent")}</span>
                  ) : (
                    <span className="pill">{t("comp.modelBackup")}</span>
                  )}
                </span>
                <span className="rtacts">
                  {order.length > 1 && <>
                    <button className="ix" type="button" aria-label={t("panel.up")} title={t("panel.up")} disabled={i === 0} onClick={() => move(i, i - 1)}>
                      <ArrowUp size={16} />
                    </button>
                    <button className="ix" type="button" aria-label={t("panel.down")} title={t("panel.down")} disabled={i === order.length - 1} onClick={() => move(i, i + 1)}>
                      <ArrowDown size={16} />
                    </button>
                  </>}
                  <button className="ix dng" type="button" aria-label={t("panel.remove")} title={t("panel.remove")} onClick={() => saveOrder(order.filter((_, j) => j !== i))}>
                    <X size={16} />
                  </button>
                </span>
              </div>
            );
          })
        )}
        <button className="btn ghost addm" type="button" ref={add.ref} onClick={add.toggle} disabled={candidates.length === 0 && availLocal.length === 0}>
          <Plus size={16} />
          {t("panel.addModel")}
        </button>
      </div>
      {agent.localAgent && agent.worktreeBranch && (
        <div className="small muted pn-mt6" style={{ display: "flex", alignItems: "center", gap: 6 }}>
          <GitBranch size={15} />
          <span className="mono">{agent.worktreeBranch}</span>
        </div>
      )}
      <Popover anchor={add.anchor} open={add.open} onClose={add.close} width={280}>
        {availLocal.length > 0 && (
          <>
            <div className="mlbl">{t("la.group")}</div>
            {availLocal.map((la) => (
              <button
                key={`local/${la.id}`}
                className="mi"
                type="button"
                onClick={() => {
                  add.close();
                  void setLocalAgent(la.id);
                }}
              >
                <ProviderMark provider="local" model={la.id} size={16} />
                <span className="g">
                  {la.name}
                  <span className="mono">{la.binary}</span>
                </span>
                <span className="ck">{agent.localAgent === la.id && <Check size={14} />}</span>
              </button>
            ))}
          </>
        )}
        {candidates.length > 0 && availLocal.length > 0 && <div className="mlbl">{t("set.models")}</div>}
        {candidates.map((m) => (
          <button
            key={refString(m.ref)}
            className="mi"
            type="button"
            onClick={() => {
              add.close();
              void saveOrder([...order, m.ref], !!agent.localAgent);
            }}
          >
            <ProviderMark provider={m.ref.provider} model={m.ref.model} size={16} />
            <span className="g">
              {m.info.name || m.info.id}
              <span>
                {m.provider.id} · {t(`kind.${m.provider.kind}` as Key)}
                {modelMeta(m.info) ? ` · ${modelMeta(m.info)}` : ""}
              </span>
            </span>
          </button>
        ))}
      </Popover>

      {(agent.kind !== "chat" || !!agent.localAgent) && (
        <>
          <div className="psec"><PanelLabel icon={ShieldCheck}>{t("na.mode")}</PanelLabel></div>
          <div className="modes">
            {(["ask", "sandbox", "host"] as const).map((m) => (
              <button key={m} className={"mode" + (m === "host" ? " c" : "")} type="button" aria-pressed={agent.effectiveMode === m || (agent.effectiveMode === "read-only" && m === "ask")} onClick={() => setMode(m)}>
                <b>
                  <ModeIcon mode={m} size={16} />{modeLabel(m)}
                  {m === "sandbox" && <span className="pill blue">{t("mode.recommended")}</span>}
                </b>
                <span>{t(`mode.${m}.desc` as Key)}</span>
              </button>
            ))}
          </div>
        </>
      )}

      {agent.kind !== "chat" && (
        <>
          {nativeOk && (
            <>
              <div className="psec"><PanelLabel icon={Globe}>{t("panel.native")}</PanelLabel></div>
              <div className="tglist">
                {(["web_search", "read_url"] as const).map((k) => (
                  <div className="tgrow" key={k}>
                    {k === "web_search" ? <Search size={16} className="muted" /> : <Link2 size={16} className="muted" />}
                    <span className="g">
                      <b>{t(`panel.native.${k}` as Key)}</b>
                      <span>{t(`panel.native.${k}.desc` as Key)}</span>
                    </span>
                    <button className="tg" type="button" role="switch" aria-checked={native.has(k)} aria-label={t(`panel.native.${k}` as Key)} onClick={() => setNative(k, !native.has(k))} />
                  </div>
                ))}
              </div>
              <div className="small pn-mt6">
                {t("panel.nativeNote")}
              </div>
            </>
          )}

          <AgentConnectors agent={agent} />

          <ToolLoading agent={agent} />

        </>
      )}
      {agent.kind !== "chat" && !agent.localAgent && <AgentHeartbeat agent={agent} />}

      {!agent.localAgent && <PanelContext key={sessionId} agent={agent} sessionId={sessionId} />}

      {!ssh && agent.kind !== "chat" && desktopTier && (
        <>
          <div className="psec"><PanelLabel icon={BookOpen}>{t("panel.instrMem")}</PanelLabel></div>
          <div className="tree">
            {(["INSTRUCTIONS.md", "MEMORY.md"] as const).map((f) => (
              <button
                key={f}
                className="tn"
                type="button"
                onClick={() => setState({ panelTab: "files", fileOpen: f })}
              >
                {f === "MEMORY.md" ? <Brain size={16} /> : <FileText size={16} />}
                <span className="g">{f}</span>
                <span className="small">{t(f === "MEMORY.md" ? "panel.files.memory" : "panel.files.instructions")}</span>
              </button>
            ))}
            {(agent.projectInstructions ?? []).map((f) => {
              const inWs = !f.startsWith("../");
              return (
                <button
                  key={f}
                  className="tn"
                  type="button"
                  disabled={!inWs}
                  title={f}
                  onClick={() => inWs && setState({ panelTab: "files", fileOpen: f })}
                >
                  <Folder size={16} />
                  <span className="g">{f}</span>
                  <span className="small">{t("panel.files.project")}</span>
                </button>
              );
            })}
          </div>
        </>
      )}
      <Suspense fallback={null}>
        <AgentMemories agent={agent} />
      </Suspense>
      <WorkNotes agent={agent} />
      {!agent.primary && <div className="pn-del">
        <button className="btn dng" type="button" disabled={deleting} onClick={del}>
          <Trash2 size={15} />
          {agent.kind === "chat" ? t("chat.delete") : t("panel.deleteAgent")}
        </button>
      </div>}
    </>
  );
}

/** The instructions the agent works from: written from its name by a model
 *  right after creation, so while INSTRUCTIONS.md is still the placeholder
 *  the panel says so and checks again every few seconds. */
function Brief({ agent }: { agent: AgentView }) {
  const desktopTier = useStore((s) => s.tier === "desktop");
  const [text, setText] = useState<string | null>(null);
  const [pending, setPending] = useState(false);
  const [open, setOpen] = useState(false);
  const placeholder = "# " + agent.name + "\n\n" + (agent.role ?? "") + "\n";
  useEffect(() => {
    let live = true;
    let timer = 0;
    let tries = 0;
    const load = () =>
      API.file(agent.id, "INSTRUCTIONS.md")
        .then((f) => {
          if (!live) return;
          const c = f.content ?? "";
          setText(c);
          // Some installations disable brief generation. Never leave the
          // placeholder spinning indefinitely. Older agents can still receive
          // a late brief after a daemon restart, so check those less often.
          const recent = Date.now() - Date.parse(agent.created) < 180_000;
          const retry = c === placeholder && tries++ < (recent ? 60 : 6);
          setPending(retry && recent);
          if (retry) timer = window.setTimeout(load, recent ? 3000 : 30_000);
        })
        .catch(() => {
          if (live) { setText(""); setPending(false); }
        });
    void load();
    return () => {
      live = false;
      clearTimeout(timer);
    };
  }, [agent.id, agent.created, placeholder]);
  if (text === null) return null;
  const body = text.replace(/^# .*\n+/, "").trim();
  return (
    <div className="pbrief">
      {pending ? (
        <div className="small pbrief-wait">
          <span className="spin sm" /> {t("panel.briefWriting")}
        </div>
      ) : body ? (
        <div
          className={"pbrief-body" + (open ? " open" : "")}
          role="button"
          tabIndex={0}
          aria-expanded={open}
          onClick={() => setOpen(!open)}
          onKeyDown={(e) => (e.key === "Enter" || e.key === " ") && e.target === e.currentTarget && (e.preventDefault(), setOpen(!open))}
          title={open ? undefined : t("panel.briefMore")}
        >
          {body}
        </div>
      ) : (
        <div className="small">{t("panel.briefEmpty")}</div>
      )}
      {desktopTier && (
        <button className="linkbtn" type="button" onClick={() => setState({ panelTab: "files", fileOpen: "INSTRUCTIONS.md" })}>
          <Pencil size={14} />{t("panel.briefEdit")}
        </button>
      )}
    </div>
  );
}

/** 工具加载: whether the agent's on-demand tools (MCP servers, connectors,
 *  heavy built-ins) go out with every request or are searched for, and
 *  which groups stay loaded from the start. */
function ToolLoading({ agent }: { agent: AgentView }) {
  const [groups, setGroups] = useState<{ name: string; count: number; summary: string }[] | null>(null);
  const [tokens, setTokens] = useState(0);
  useEffect(() => {
    let live = true;
    API.agentToolGroups(agent.id).then(
      (r) => {
        if (!live) return;
        setGroups((r.groups ?? []).filter((g) => g.deferred));
        setTokens(r.deferredTokens ?? 0);
      },
      () => live && setGroups([]),
    );
    return () => {
      live = false;
    };
  }, [agent.id]);
  if (!groups || groups.length === 0) return null; // nothing is ever held back
  const mode = agent.toolSearch || "auto";
  const always = new Set(agent.alwaysLoad ?? []);
  const patch = async (p: { toolSearch?: string; alwaysLoad?: string[] }) => {
    try {
      await API.patchAgent(agent.id, p);
      toast(t("panel.saved"));
    } catch (e) {
      toastError(e);
    }
  };
  return (
    <>
      <div className="psec"><PanelLabel icon={Wrench}>{t("tl.title")}</PanelLabel></div>
      <div className="seg tlseg" role="radiogroup" aria-label={t("tl.title")}>
        {(["auto", "never", "always"] as const).map((m) => (
          <button key={m} type="button" role="radio" aria-checked={mode === m} onClick={() => void patch({ toolSearch: m })}>
            {t(`tl.mode.${m}` as Key)}
          </button>
        ))}
      </div>
      <div className="small pn-mt6">
        {t(`tl.desc.${mode}` as Key, { n: groups.reduce((a, g) => a + g.count, 0), k: kfmt(tokens) })}
      </div>
      {mode !== "never" && (
        <>
          <div className="small muted pn-tlh">
            {t("tl.always")}
          </div>
          <div className="tglist tlgroups">
            {groups.map((g) => (
              <div className="tgrow" key={g.name}>
                <span className="g">
                  <b>
                    {groupLabel(g).name} <span className="muted">· {t("tl.count", { n: g.count })}</span>
                  </b>
                  <span>{groupLabel(g).desc}</span>
                </span>
                <button
                  className="tg"
                  type="button"
                  role="switch"
                  aria-checked={always.has(g.name)}
                  aria-label={g.name}
                  onClick={() => {
                    const next = new Set(always);
                    if (next.has(g.name)) next.delete(g.name);
                    else next.add(g.name);
                    void patch({ alwaysLoad: [...next] });
                  }}
                />
              </div>
            ))}
          </div>
        </>
      )}
    </>
  );
}

/** A tool group's name and line in the interface language (built-in groups
 *  are translated; an MCP server keeps its name). */
function groupLabel(g: { name: string; summary: string }): { name: string; desc: string } {
  const k = `tg.${g.name}` as Key;
  const v = t(k);
  if (v !== k) {
    const [name, desc] = v.split("|");
    return { name, desc: desc ?? g.summary };
  }
  const mcp = /^MCP server tools, e\.g\. (.*)$/.exec(g.summary);
  return { name: g.name, desc: mcp ? t("tg.mcp", { names: mcp[1] }) : g.summary };
}

/** Compact proactive heartbeat summary & controls inside the Agent settings panel. */
function AgentHeartbeat({ agent }: { agent: AgentView }) {
  const heartbeatTick = useStore((s) => s.heartbeatTick);
  const desktopTier = useStore((s) => s.tier === "desktop");
  const [snap, setSnap] = useState<HeartbeatSnapshot | null>(null);
  const [busy, setBusy] = useState<"" | "toggle" | "pulse">("");

  useEffect(() => {
    let live = true;
    API.heartbeat()
      .then((r) => live && setSnap(r))
      .catch(() => live && setSnap(null));
    return () => {
      live = false;
    };
  }, [agent.id, heartbeatTick]);

  const st = snap?.agents?.find((x) => x.agent === agent.id);
  if (!snap || !st) return null;

  const outcomeKey = (st.lastOutcome ? `hb.out.${st.lastOutcome}` : "hb.out.never") as Key;
  const outcomeText = t(outcomeKey) === outcomeKey ? st.lastOutcome || "" : t(outcomeKey);

  const toggle = async () => {
    if (busy || !desktopTier) return;
    setBusy("toggle");
    try {
      const nextAgents = { ...(snap.config.agents ?? {}) };
      nextAgents[agent.id] = { ...(nextAgents[agent.id] ?? {}), enabled: !st.enabled };
      await API.setHeartbeat({ ...snap.config, agents: nextAgents });
      toast(t("panel.saved"));
    } catch (e) {
      toastError(e);
    } finally {
      setBusy("");
    }
  };

  const pulse = async () => {
    if (busy || !desktopTier) return;
    setBusy("pulse");
    try {
      const r = await API.pulseHeartbeat(agent.id);
      const rk = `hb.out.${r.outcome}` as Key;
      toast(t("hb.pulsedToast", { outcome: t(rk) === rk ? r.outcome : t(rk) }));
    } catch (e) {
      toastError(e);
    } finally {
      setBusy("");
    }
  };

  return (
    <>
      <div className="psec apf-sech">
        <PanelLabel icon={HeartPulse}>{t("hb.panelTitle")}</PanelLabel>
        <button className="linkbtn" type="button" onClick={() => openAutomation("heartbeat", agent.id)}>
          {t("hb.manageAll")}
        </button>
      </div>
      <div className="hb-panel">
        <div className="hb-panel-top">
          <span className="small">
            {t("hb.everyMin", { m: st.intervalMin })} · {outcomeText}
            {st.lastPulse ? ` · ${ago(st.lastPulse)}` : ""}
          </span>
          {desktopTier && (
            <button
              className="tg"
              type="button"
              role="switch"
              aria-checked={st.enabled}
              disabled={!!busy}
              aria-label={t("hb.agentToggle", { name: agent.name })}
              onClick={() => void toggle()}
            />
          )}
        </div>
        {st.checklist && <div className="hb-panel-cl">{st.checklist}</div>}
        {desktopTier && (
          <div className="acts sm">
            <button className="btn" type="button" disabled={!!busy} onClick={() => void pulse()}>
              {busy === "pulse" ? <span className="spin sm" /> : <HeartPulse size={15} />}
              {t("hb.pulseNow")}
            </button>
          </div>
        )}
      </div>
    </>
  );
}

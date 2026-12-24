import { Segments } from "../Segments";
// 设置 › 模型: providers, local CLI runtimes, routing and the model catalog.

import { ComfyUIDetail, comfyLabel, useComfyUI } from "./ComfyUI";
import { comfyID, connected, settingsProviders } from "../../lib/comfyUI";
import { Switch } from "./Switch";
import "../../styles/26-provider-detail.css";
import { AddProviderDialog } from "./AddProvider";
import { MagpieModelsDialog, ModelCatalog } from "./ModelSources";
import { useEffect, useMemo, useState } from "react";
import { FilterSearch } from "../FilterSearch";
import { useModelList } from "./ModelList";
import { Bot, Copy, KeyRound, Plus, RefreshCw, RotateCcw, Terminal } from "lucide-react";
import { Head } from "./Head";
import { API, type AgentView, type LocalAgentInfo, type ModelInfo, type ProviderView, type UserProvider } from "../../api";
import { copyText } from "../../clipboard";
import { t, type Key } from "../../i18n";
import { isComposing } from "../../ime";
import { providerName, userProvider } from "../../format";
import { openSession, refreshLocalAgents, refreshModels, resync, setState, toast, toastError, useStore } from "../../store";
import { Routing } from "./Routing";
import { ProviderMark } from "../ProviderMark";
import { Avatar } from "../Avatar";
import { confirmDialog } from "../Confirm";
import { ProviderDetail } from "./ProviderDetail";
import { usePolling } from "../../lib/usePolling";
import { errMsg } from "../../lib/errors";

const LA_PREFIX = "la:";

export function Models() {
  const models = useStore((s) => s.models);
  const localAgents = useStore((s) => s.localAgents);
  const isOwner = useStore((s) => !s.me || s.me.role === "owner");
  const agents = useStore((s) => s.agents);
  const [sel, setSel] = useState<string | null>(null);
  const tab = useStore((s) => s.modelsTab);
  const setTab = (v: "providers" | "routing" | "catalog") => setState({ modelsTab: v });
  const [q, setQ] = useState("");
  const [adding, setAdding] = useState(false);
  const [editing, setEditing] = useState<UserProvider | null>(null);
  const [choosingMagpie, setChoosingMagpie] = useState(false);

  usePolling(refreshModels, 60_000);

  const comfy = useComfyUI(isOwner, tab === "providers" && !adding && !editing, sel === comfyID);
  const { rows: providers, managed } = useMemo(
    () => settingsProviders(models?.providers ?? [], comfy.status),
    [models, comfy.status],
  );
  const isEx = (p: ProviderView) => !!p.quota?.known && p.quota.remaining <= 0;

  const groups = useMemo(() => {
    const ql = q.trim().toLowerCase();
    const out: [string, ProviderView[]][] = [];
    for (const kind of ["api", "local"]) {
      const ps = providers.filter(
        (p) =>
          (p.kind === "local" ? "local" : "api") === kind &&
          (!ql || p.id.toLowerCase().includes(ql) || providerName(p.id).toLowerCase().includes(ql)),
      );
      if (ps.length) out.push([kind, ps]);
    }
    return out;
  }, [providers, q]);

  const filteredLocal = useMemo(() => {
    if (!isOwner) return [];
    const ql = q.trim().toLowerCase();
    const score = (la: LocalAgentInfo) => (la.installed && la.enabled ? 0 : la.installed ? 1 : 2);
    return [...localAgents]
      .filter((la) => !ql || [la.id, la.name, la.binary].some((x) => x.toLowerCase().includes(ql)))
      .sort((a, b) => score(a) - score(b));
  }, [localAgents, isOwner, q]);

  const selectedLocalId = sel?.startsWith(LA_PREFIX) ? sel.slice(LA_PREFIX.length) : null;
  const firstProvider = groups[0]?.[1][0];
  const firstLocal = filteredLocal[0];

  const curLocal =
    (selectedLocalId ? localAgents.find((x) => x.id === selectedLocalId) : undefined) ??
    (!firstProvider ? firstLocal : undefined);
  const cur = curLocal ? undefined : providers.find((p) => p.id === sel) ?? firstProvider;

  const [sw, setSw] = useState<{ provider: string; models: ModelInfo[] } | null>(null);
  const [swBusy, setSwBusy] = useState<string | null>(null);
  const [editingList, setEditingList] = useState(false);
  const curId = cur?.id;
  const curModels = cur?.models;
  useEffect(() => setEditingList(false), [curId]);
  useEffect(() => {
    if (!curId || !editingList) return;
    let live = true;
    API.modelSwitches(curId).then(
      (r) => live && setSw({ provider: curId, models: r.models ?? [] }),
      () => live && setSw(null),
    );
    return () => {
      live = false;
    };
  }, [curId, curModels, editingList]);

  const listed = cur
    ? editingList && sw?.provider === cur.id && sw.models.length
      ? sw.models
      : cur.models.filter((m) => m.enabled !== false)
    : [];

  // Keep the current provider's filters while the add/edit page is open.
  const modelList = useModelList(listed);
  const clearList = modelList.clear;
  useEffect(clearList, [curId, clearList]);

  const flip = async (m: ModelInfo) => {
    if (!cur) return;
    setSwBusy(m.id);
    try {
      const r = await API.setModelSwitch(cur.id, m.id, m.enabled === false);
      setSw({ provider: cur.id, models: r.models ?? [] });
      toast(t(m.enabled === false ? "set.modelOnToast" : "set.modelOffToast", { name: m.name || m.id }));
      void refreshModels();
    } catch (e) {
      toastError(e);
    } finally {
      setSwBusy(null);
    }
  };

  const removeUser = async (up: UserProvider) => {
    if (!(await confirmDialog(t("ap.removeQ", { name: up.name || up.id })))) return;
    try {
      await API.removeProvider(up.id);
      toast(t("ap.removed", { name: up.name || up.id }));
      await resync();
    } catch (e) {
      toast(t("ap.failed", { error: errMsg(e) }), "error");
    }
  };

  const users = cur ? Object.values(agents).filter((a) => !a.localAgent && (a.models ?? []).some((r) => r.provider === cur.id)) : [];
  const localUsers = curLocal ? Object.values(agents).filter((a) => a.localAgent === curLocal.id) : [];

  if (adding || editing) {
    return (
      <AddProviderDialog
        page
        existing={providers.map((p) => p.id)}
        edit={editing ?? undefined}
        onClose={(savedId) => {
          const prevEdit = editing?.id;
          setAdding(false);
          setEditing(null);
          if (savedId) setSel(savedId);
          else if (prevEdit) setSel(prevEdit);
        }}
      />
    );
  }

  const hasAny = providers.length > 0 || (isOwner && localAgents.length > 0);

  return (
    <>
      <Head
        title={t("set.models")}
        sub={t("sub.models")}
        right={
          <>
            <Segments>
              <button type="button" aria-pressed={tab === "providers"} onClick={() => setTab("providers")}>
                {t("set.providers")}
              </button>
              <button type="button" aria-pressed={tab === "routing"} onClick={() => setTab("routing")}>
                {t("set.routing")}
              </button>
              <button type="button" aria-pressed={tab === "catalog"} onClick={() => setTab("catalog")}>
                {t("mcat.tab")}
              </button>
            </Segments>
            <button className="btn" type="button" onClick={() => setAdding(true)}>
              <Plus size={14} />
              {t("set.addProvider")}
            </button>
          </>
        }
      />
      {choosingMagpie && <MagpieModelsDialog onClose={() => setChoosingMagpie(false)} />}
      {tab === "routing" ? (
        <Routing />
      ) : tab === "catalog" ? (
        <ModelCatalog />
      ) : !hasAny ? (
        <div className="vb">
          <div className="empty">{models ? t("set.noProviders") : t("common.loading")}</div>
        </div>
      ) : (
        <div className="pvwrap">
          <div className="pvlist">
            <FilterSearch
              className="search"
              value={q}
              onChange={setQ}
              label={t("set.searchProviders")}
              onSubmit={() => {
                if (firstProvider) setSel(firstProvider.id);
                else if (firstLocal) setSel(LA_PREFIX + firstLocal.id);
              }}
            />
            {q.trim() && !groups.length && !filteredLocal.length && (
              <p className="small muted" role="status">
                {t("pal.empty")}
              </p>
            )}
            {groups.map(([kind, ps]) => (
              <div key={kind}>
                <div className="pvg">{kind === "local" ? t("ap.g.local") : t(`kind.${kind}` as Key)}</div>
                {ps.map((p) => {
                  const engine = p.id === comfyID ? managed : undefined;
                  const exhausted = isEx(p);
                  const online = !engine || connected(engine.phase);
                  const problem = engine ? engine.phase === "busy" || (engine.phase === "idle" && engine.failed) : p.error || exhausted;
                  const state = engine ? comfyLabel(engine)
                    : p.error ? t("set.errorState") : exhausted ? t("set.exhaustedState") : t("set.connectedState");
                  const enabledCount = p.models.filter((m) => m.enabled !== false).length;
                  return (
                    <button key={p.id} type="button" className="pvi" aria-current={cur?.id === p.id} onClick={() => setSel(p.id)}>
                      <ProviderMark provider={p.id} size={22} />
                      <span className="g">
                        <b>{providerName(p.id)}</b>
                        <span>{state}</span>
                      </span>
                      {online && (!engine || p.models.length > 0) && <span className="pv-cnt">{enabledCount}</span>}
                      <span className={"sdot" + (problem ? " err" : online ? " ok" : "")} />
                    </button>
                  );
                })}
              </div>
            ))}
            {filteredLocal.length > 0 && (
              <div>
                <div className="pvg">{t("la.group")}</div>
                {filteredLocal.map((la) => {
                  const ready = la.installed && la.enabled;
                  return (
                    <button
                      key={LA_PREFIX + la.id}
                      type="button"
                      className="pvi"
                      aria-current={curLocal?.id === la.id}
                      onClick={() => setSel(LA_PREFIX + la.id)}
                    >
                      <ProviderMark provider="local" model={la.id} size={22} />
                      <span className="g">
                        <b>{la.name}</b>
                        <span>{ready ? t("la.ready") : !la.installed ? t("la.missing") : t("la.disabled")}</span>
                      </span>
                      <span className={"sdot" + (ready ? " ok" : "")} />
                    </button>
                  );
                })}
              </div>
            )}
          </div>
          {curLocal ? (
            <LocalAgentDetail key={curLocal.id} item={curLocal} agents={localUsers} />
          ) : cur?.id === comfyID && managed ? (
            <ComfyUIDetail provider={cur} manager={comfy} status={managed} swBusy={swBusy} onFlip={flip} />
          ) : (
            cur && (
              <ProviderDetail
                provider={cur}
                displayName={providerName(cur.id)}
                userProvider={userProvider(cur.id)}
                agents={users}
                isExhausted={isEx(cur)}
                listed={listed}
                modelList={modelList}
                editingList={editingList}
                swBusy={swBusy}
                onToggleEditList={() => setEditingList((v) => !v)}
                onFlipModel={(m) => void flip(m)}
                onChooseMagpie={() => setChoosingMagpie(true)}
                onEditUser={(u) => setEditing(u)}
                onRemoveUser={(u) => void removeUser(u)}
              />
            )
          )}
        </div>
      )}
    </>
  );
}

function LocalAgentDetail({ item: la, agents }: { item: LocalAgentInfo; agents: AgentView[] }) {
  const [busy, setBusy] = useState(false);
  const [refreshing, setRefreshing] = useState(false);
  const [edit, setEdit] = useState<string | null>(null);

  useEffect(() => {
    setEdit(null);
  }, [la.id]);

  const ready = la.installed && la.enabled;

  const reload = async () => {
    if (refreshing) return;
    setRefreshing(true);
    try {
      await refreshLocalAgents();
    } finally {
      setRefreshing(false);
    }
  };

  const patch = async (body: { enabled?: boolean; customPath?: string }) => {
    setBusy(true);
    try {
      const res = await API.patchLocalAgent(la.id, body);
      setState({ localAgents: res.agents });
      setEdit(null);
      toast(t("la.saved", { name: la.name }));
    } catch (e) {
      toastError(e);
    } finally {
      setBusy(false);
    }
  };

  return (
    <div className="pvd">
      <div className="pvd-shell">
        <section className="pvd-hero">
          <div className="pvd-hero-top">
            <ProviderMark provider="local" model={la.id} size={44} />
            <div className="pvd-hero-id">
              <div className="pvd-hero-title">
                <h3>{la.name}</h3>
                <span className={"pill sm " + (ready ? "ok" : !la.installed ? "" : "amber")}>
                  {ready ? t("la.ready") : !la.installed ? t("la.missing") : t("la.disabled")}
                </span>
              </div>
              <div className="pvd-hero-sub">
                <span className="mono">{la.binary}</span>
                <span>·</span>
                <span>{t("la.badge")}</span>
              </div>
            </div>
            <div className="pvd-hero-acts">
              <button className="btn sm" type="button" disabled={refreshing} onClick={() => void reload()}>
                <RefreshCw size={13} className={refreshing ? "pvd-spin" : ""} />
                {t("pvd.refresh")}
              </button>
              <Switch
                checked={la.enabled}
                aria-label={la.name}
                disabled={busy}
                onToggle={() => patch({ enabled: !la.enabled })}
              />
            </div>
          </div>

          <p className="small muted">{t("la.notice")}</p>
          {la.id === "claude-code" && <p className="small muted">{t("la.claudeNotice")}</p>}

          {(la.loginHint || agents.length > 0) && (
            <div className="pvd-conn">
              {la.loginHint && (
                <button
                  type="button"
                  className="pvd-chip copyable"
                  title={la.loginHint}
                  onClick={() => void copyText(la.loginHint!).then((ok) => toast(ok ? t("la.copied", { cmd: la.loginHint! }) : t("msg.copyFailed")))}
                >
                  <KeyRound size={13} />
                  <code>{la.loginHint}</code>
                  <Copy size={11} />
                </button>
              )}
              {agents.length > 0 && (
                <button
                  type="button"
                  className="pvd-chip copyable"
                  title={agents.map((a) => a.name).join(" · ")}
                  onClick={() => openSession(agents[0].session)}
                >
                  <Bot size={13} />
                  <span>
                    {t("pvd.kpiAgents")} · {agents.length}
                  </span>
                </button>
              )}
            </div>
          )}
        </section>

        <div className="sbox">
          <div className="srow wsrow">
            <div className="g">
              <b>{t("la.path")}</b>
              {edit === null ? (
                <code className="wspath" title={la.path || undefined}>
                  <Terminal size={13} />
                  <span>{la.path || t("la.pathNone", { bin: la.binary })}</span>
                  {la.path && !la.customPath && <span className="pill sm">{t("la.resetPath")}</span>}
                </code>
              ) : (
                <form
                  className="wsedit"
                  onSubmit={(e) => {
                    e.preventDefault();
                    if (!busy) void patch({ customPath: edit.trim() });
                  }}
                >
                  <input
                    className="fi sm mono"
                    autoFocus
                    value={edit}
                    spellCheck={false}
                    autoComplete="off"
                    placeholder={la.path || `/opt/homebrew/bin/${la.binary}`}
                    aria-label={t("la.path")}
                    onChange={(e) => setEdit(e.target.value)}
                    onKeyDown={(e) => {
                      if (isComposing(e)) {
                        if (e.key === "Enter") e.preventDefault();
                        return;
                      }
                      if (e.key === "Escape") {
                        e.preventDefault();
                        setEdit(null);
                      }
                    }}
                  />
                  <button type="submit" className="btn sm pri" disabled={busy || edit.trim() === (la.customPath ?? "")}>
                    {t("common.save")}
                  </button>
                  <button type="button" className="btn sm ghost" disabled={busy} onClick={() => setEdit(null)}>
                    {t("common.cancel")}
                  </button>
                </form>
              )}
            </div>
            {edit === null && (
              <div className="c">
                {!!la.customPath && (
                  <button
                    type="button"
                    className="btn sm ghost"
                    disabled={busy}
                    onClick={() => void patch({ customPath: "" })}
                  >
                    <RotateCcw size={13} />
                    {t("set.wsResetBtn")}
                  </button>
                )}
                {la.path && (
                  <button
                    type="button"
                    className="btn sm ghost"
                    title={la.path}
                    onClick={() => void copyText(la.path!).then((ok) => toast(ok ? t("la.pathCopied") : t("msg.copyFailed")))}
                  >
                    <Copy size={13} />
                  </button>
                )}
                <button
                  type="button"
                  className="btn sm"
                  disabled={busy}
                  onClick={() => setEdit(la.customPath || la.path || "")}
                >
                  {t("set.wsChange")}
                </button>
              </div>
            )}
          </div>
        </div>

        {agents.length > 0 && (
          <div>
            <div className="psec2">{t("set.inUse")}</div>
            <div style={{ display: "flex", flexWrap: "wrap", gap: 6 }}>
              {agents.map((a) => (
                <button key={a.id} type="button" className="uchip" onClick={() => openSession(a.session)}>
                  <Avatar agent={a} size={18} />
                  <span>{a.name}</span>
                </button>
              ))}
            </div>
          </div>
        )}
      </div>
    </div>
  );
}

import { useState } from "react";
import {
  Activity,
  Bot,
  Check,
  CheckCircle2,
  Copy,
  Globe,
  KeyRound,
  Layers,
  ListChecks,
  Loader2,
  Pencil,
  RefreshCw,
  Trash2,
  XCircle,
  Zap,
} from "lucide-react";
import {
  API,
  type AgentView,
  type ModelInfo,
  type ModelState,
  type ProviderCheckResult,
  type ProviderView,
  type UserProvider,
} from "../../api";
import { copyText } from "../../clipboard";
import { modelKind, priceLong, priceShort, until } from "../../format";
import { t, type Key } from "../../i18n";
import { FilterSearch } from "../FilterSearch";
import { openSession, refreshModels, toast } from "../../store";
import { ProviderMark } from "../ProviderMark";
import { QuotaAccounts } from "./QuotaAccounts";
import { errMsg } from "../../lib/errors";

import { ModelBadges, type useModelList, type ModelGroup } from "./ModelList";

const shortErr = (msg: string) => (msg.length > 72 ? msg.slice(0, 72) + "…" : msg);

export interface ProviderDetailProps {
  provider: ProviderView;
  displayName: string;
  userProvider?: UserProvider;
  agents: AgentView[];
  exhausted: ModelState[];
  isExhausted: boolean;
  listed: ModelInfo[];
  modelList: ReturnType<typeof useModelList<ModelInfo>>;
  editingList: boolean;
  swBusy: string | null;
  onToggleEditList: () => void;
  onFlipModel: (m: ModelInfo) => void;
  onChooseMagpie: () => void;
  onEditUser: (u: UserProvider) => void;
  onRemoveUser: (u: UserProvider) => void;
}

export function ProviderDetail({
  provider,
  displayName,
  userProvider,
  agents,
  exhausted,
  isExhausted,
  listed,
  modelList,
  editingList,
  swBusy,
  onToggleEditList,
  onFlipModel,
  onChooseMagpie,
  onEditUser,
  onRemoveUser,
}: ProviderDetailProps) {
  const { q: modelQ, setQ: setModelQ, clear, groups, pills } = modelList;
  const [refreshing, setRefreshing] = useState(false);
  const [checks, setChecks] = useState<Record<string, ProviderCheckResult>>({});
  const [pending, setPending] = useState<Set<string>>(new Set());
  const [expandedErr, setExpandedErr] = useState<Record<string, boolean>>({});
  const checkRes = checks[provider.id];
  const isChecking = pending.has(provider.id);

  const runCheck = async (model?: ModelInfo) => {
    const key = model ? `${provider.id}:${model.id}` : provider.id;
    if (pending.has(key)) return;
    setPending((prev) => new Set(prev).add(key));
    let result: ProviderCheckResult;
    try {
      result = await API.checkProvider(provider.id, model
        ? { model: model.id, probe: modelKind(model) === "embedding" ? "embed" : "chat" }
        : { probe: "auto" });
    } catch (e) {
      result = { ok: false, provider: provider.id, listOk: false, modelCount: provider.models.length,
        probeModel: model?.id, latencyMs: 0, error: errMsg(e), checkedAt: new Date().toISOString() };
    } finally {
      setPending((prev) => {
        const next = new Set(prev);
        next.delete(key);
        return next;
      });
    }
    const modelKey = result.probeModel ? `${provider.id}:${result.probeModel}` : undefined;
    setChecks((prev) => ({ ...prev, [key]: result, ...(!model && modelKey && { [modelKey]: result }) }));
    if (modelKey) setExpandedErr((prev) => ({ ...prev, [modelKey]: !result.ok }));
    const name = model?.name || model?.id || result.probeModel || displayName;
    if (!result.ok) {
      toast(t("pvd.pingToastFail", { model: name, error: shortErr(result.error || t(model ? "pvd.pingFail" : "pvd.diagFail")) }));
      return;
    }
    toast(result.probeOk ? t("pvd.pingToastOk", { model: name, ms: result.ttftMs || result.latencyMs }) : t("pvd.diagOkList"));
    if (!model) void refreshModels();
  };

  const handleRefresh = async () => {
    setRefreshing(true);
    try {
      await refreshModels();
    } finally {
      setRefreshing(false);
    }
  };

  const filteredCount = groups.reduce((sum, group) => sum + group.list.length, 0);
  const disabledCount = listed.filter((m) => m.enabled === false).length;
  const endpoint = provider.endpoint || userProvider?.baseURL || "";
  const statusKind = isChecking
    ? "checking"
    : provider.error || isExhausted || (checkRes && !checkRes.ok)
      ? "err"
      : "ok";

  return (
    <div className="pvd">
      <div className="pvd-shell">
        {/* ---- Hero Card ---- */}
        <section className="pvd-hero">
          <div className="pvd-hero-top">
            <ProviderMark provider={provider.id} size={44} />
            <div className="pvd-hero-id">
              <div className="pvd-hero-title">
                <h3>{displayName}</h3>
                <span className={"pill sm " + (statusKind === "err" ? "red" : "ok")}>
                  {isChecking
                    ? t("pvd.checking")
                    : provider.error
                      ? t("set.errorState")
                      : isExhausted
                        ? t("set.exhaustedState")
                        : checkRes && !checkRes.ok
                          ? t("pvd.diagFail")
                          : t("set.connectedState")}
                </span>
                {provider.version && <span className="pvd-ver">v{provider.version}</span>}
              </div>
              <div className="pvd-hero-sub">
                <span className="mono">{provider.id}</span>
                <span>·</span>
                <span>{t(`kind.${provider.kind}` as Key)}</span>
                {userProvider?.api && (
                  <>
                    <span>·</span>
                    <span>{userProvider.api.toUpperCase()}</span>
                  </>
                )}
              </div>
            </div>
            <div className="pvd-hero-acts">
              <button
                className="btn sm pri"
                type="button"
                disabled={isChecking}
                onClick={() => void runCheck()}
              >
                {isChecking ? <Loader2 size={13} className="pvd-spin" /> : <Activity size={13} />}
                {isChecking ? t("pvd.checking") : t("pvd.check")}
              </button>
              <button
                className="btn sm"
                type="button"
                disabled={refreshing}
                title={t("pvd.refresh")}
                onClick={() => void handleRefresh()}
              >
                <RefreshCw size={13} className={refreshing ? "pvd-spin" : ""} />
                {t("pvd.refresh")}
              </button>
              {userProvider && (
                <>
                  <button className="btn sm" type="button" onClick={() => onEditUser(userProvider)}>
                    <Pencil size={13} />
                    {t("ap.editBtn")}
                  </button>
                  <button
                    className="btn sm ghost ib-dng"
                    type="button"
                    aria-label={t("ap.remove")}
                    title={t("ap.remove")}
                    onClick={() => onRemoveUser(userProvider)}
                  >
                    <Trash2 size={14} />
                  </button>
                </>
              )}
            </div>
          </div>

          <div className="pvd-conn">
            {endpoint && (
              <button
                type="button"
                className="pvd-chip copyable"
                title={endpoint}
                onClick={() =>
                  void copyText(endpoint).then((ok) => toast(ok ? t("pvd.endpointCopied") : t("msg.copyFailed")))
                }
              >
                <Globe size={13} />
                <code>{endpoint}</code>
                <Copy size={11} />
              </button>
            )}
            <span className="pvd-chip">
              <KeyRound size={13} />
              <code>
                {userProvider
                  ? userProvider.masked || "••••"
                  : provider.kind === "local" || provider.kind === "gateway"
                    ? t("pvd.keyLocal")
                    : t("pvd.keyEnv")}
              </code>
            </span>
            {provider.supportsEmbed && (
              <span className="pvd-chip ok">
                <Layers size={13} />
                <span>{t("pvd.embedSupported")}</span>
              </span>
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
        </section>

        {/* ---- Live Connectivity Diagnostic Banner ---- */}
        {checkRes && (
          <section className={"pvd-diag " + (checkRes.ok ? "ok" : "err")} aria-live="polite">
            <div className="pvd-diag-top">
              <span className="pvd-diag-icon">
                {checkRes.ok ? <CheckCircle2 size={16} /> : <XCircle size={16} />}
              </span>
              <span className="pvd-diag-title">
                {checkRes.ok
                  ? checkRes.probeOk
                    ? t("pvd.diagOkProbe")
                    : t("pvd.diagOkList")
                  : t("pvd.diagFail")}
              </span>
              <div className="pvd-diag-metrics">
                {checkRes.listOk && checkRes.listMs !== undefined && (
                  <span className="pvd-metric">{t("pvd.diagListMs", { ms: checkRes.listMs })}</span>
                )}
                {checkRes.probeOk && checkRes.ttftMs ? (
                  <span className="pvd-metric">{t("pvd.diagTtft", { ms: checkRes.ttftMs })}</span>
                ) : null}
                {checkRes.probeOk && (
                  <span className="pvd-metric">{t("pvd.diagTotal", { ms: checkRes.latencyMs })}</span>
                )}
                {checkRes.embedDim ? (
                  <span className="pvd-metric">{t("pvd.diagDim", { dim: checkRes.embedDim })}</span>
                ) : null}
                <button
                  className="btn sm"
                  type="button"
                  disabled={isChecking}
                  onClick={() => void runCheck()}
                >
                  {t("pvd.recheck")}
                </button>
              </div>
            </div>
            {checkRes.probeModel && (
              <div className="pvd-diag-sub">
                <span>{t("pvd.diagModel")}:</span>
                <span className="pvd-metric mono">{checkRes.probeModel}</span>
                {checkRes.reply && <span>“{checkRes.reply}”</span>}
              </div>
            )}
            {checkRes.error && <div className="pvd-diag-err">{checkRes.error}</div>}
          </section>
        )}

        {/* ---- Error & Quota Bars ---- */}
        {provider.error && <div className="confirmbar errbar">{provider.error}</div>}
        {exhausted.map((x) => (
          <div key={x.model} className="confirmbar errbar">
            {t("set.exhaustedUntil", { model: x.model, time: until(x.until) })}
          </div>
        ))}

        {provider.kind !== "gateway" && (provider.quota?.accounts?.length || provider.quota?.known) && (
          <div>
            <div className="psec2">{t("set.quota")}</div>
            <div
              className={
                "box" +
                (provider.quota.accounts?.length &&
                !(provider.quota.accounts.length === 1 && provider.quota.accounts[0].balance)
                  ? " qabox"
                  : "")
              }
            >
              {provider.quota.accounts?.length ? (
                <QuotaAccounts accounts={provider.quota.accounts} solo />
              ) : provider.quota.windows?.length ? (
                provider.quota.windows.map((w) => (
                  <QuotaRow key={w.label} label={w.label} remaining={w.remaining} resetsAt={w.resetsAt} />
                ))
              ) : (
                <QuotaRow remaining={provider.quota.remaining} resetsAt={provider.quota.resetsAt} />
              )}
            </div>
          </div>
        )}

        {/* ---- Model Directory Header & Filters ---- */}
        <div className="pvd-mhead">
          <span className="pvd-mhead-title">
            {t("set.availableModels", { n: filteredCount })}
            {disabledCount > 0 && (
              <span className="small">
                · {t("set.modelsOff", { n: disabledCount })}
              </span>
            )}
          </span>
          {pills}
          <div className="pvd-mtools">
            {listed.length > 5 && (
              <FilterSearch className="pvd-search" value={modelQ} onChange={setModelQ} label={t("pvd.searchModels")} />
            )}
            {provider.id === "magpie" ? (
              <button className="btn sm" type="button" onClick={onChooseMagpie}>
                <ListChecks size={13} />
                {t("mp.choose")}
              </button>
            ) : userProvider ? (
              <button className="btn sm" type="button" onClick={() => onEditUser(userProvider)}>
                <ListChecks size={13} />
                {t("ap.editModels")}
              </button>
            ) : (
              <button className="btn sm" type="button" aria-pressed={editingList} onClick={onToggleEditList}>
                <ListChecks size={13} />
                {editingList ? t("set.doneEditing") : t("ap.editModels")}
              </button>
            )}
          </div>
        </div>

        {editingList && listed.length > 0 && <p className="small mswnote">{t("set.modelSwitchNote")}</p>}

        {listed.length === 0 ? (
          <div className="empty">{t("set.noModels")}</div>
        ) : filteredCount === 0 ? (
          <div className="empty">
            {t("pvd.noFilterMatch")}{" "}
            <button
              type="button"
              className="pvd-kpi-link"
              onClick={clear}
            >
              {t("pvd.clearFilter")}
            </button>
          </div>
        ) : (
          <ModelDirectory
            provider={provider}
            groups={groups}
            busy={swBusy}
            onFlip={onFlipModel}
            switches={editingList}
            pings={checks}
            pending={pending}
            expandedErr={expandedErr}
            onPing={(m) => void runCheck(m)}
            onToggleErr={(k) => setExpandedErr((prev) => ({ ...prev, [k]: !prev[k] }))}
          />
        )}
      </div>
    </div>
  );
}

function ModelDirectory({
  provider,
  groups,
  busy,
  onFlip,
  switches,
  pings,
  pending,
  expandedErr,
  onPing,
  onToggleErr,
}: {
  provider: ProviderView;
  groups: ModelGroup<ModelInfo>[];
  busy: string | null;
  onFlip: (m: ModelInfo) => void;
  switches: boolean;
  pings: Record<string, ProviderCheckResult>;
  pending: Set<string>;
  expandedErr: Record<string, boolean>;
  onPing: (m: ModelInfo) => void;
  onToggleErr: (key: string) => void;
}) {
  return (
    <>
      {groups.map(({ kind, list }) => {
        return (
          <div key={kind} className="mkgroup">
            {groups.length > 1 && (
              <div className="mkh">
                <span className={"mkind k-" + kind}>{t(`set.kind.${kind}` as Key)}</span>
                <span className="small">
                  {t(`set.kindDesc.${kind}` as Key)} · {list.length}
                </span>
              </div>
            )}
            <div className="mtable">
              {list.map((m) => {
                const on = m.enabled !== false;
                const key = `${provider.id}:${m.id}`;
                const ping = pings[key];
                const pinging = pending.has(key);
                const canPing = kind === "chat" || kind === "embedding";
                const showErr = !!ping && !ping.ok && !!ping.error && !!expandedErr[key];
                const price = priceShort(m.pricing);
                return (
                  <div className="pvd-mrow-wrap" key={m.id}>
                    <div className={"pvd-mrow" + (on ? "" : " off") + (switches ? " has-switch" : "")}>
                      <span className="g">
                        <b>{m.name || m.id}</b>
                        <span className="mono">{m.id}</span>
                      </span>

                      <ModelBadges model={m} kind={kind} showKind />
                      <span className="pvd-price" title={priceLong(m.pricing) || t("mc.noPrice")}>
                        {kind === "chat" ? price || "—" : ""}
                      </span>

                      <span className="pvd-ping-col">
                        {canPing && (
                          <button
                            type="button"
                            className={
                              "pvd-ping" +
                              (pinging ? " busy" : ping ? (ping.ok ? " ok" : " err") : "")
                            }
                            disabled={pinging}
                            title={
                              ping?.error
                                ? ping.error
                                : ping?.ok
                                  ? `${ping.ttftMs ? `TTFT ${ping.ttftMs}ms · ` : ""}${ping.latencyMs}ms${ping.embedDim ? ` · ${ping.embedDim}d` : ""}${ping.reply ? ` · "${ping.reply}"` : ""}`
                                  : t("pvd.pingTitle", { model: m.name || m.id })
                            }
                            onClick={() => {
                              if (ping && !ping.ok && !showErr) {
                                onToggleErr(key);
                              } else {
                                onPing(m);
                              }
                            }}
                          >
                            {pinging ? (
                              <>
                                <Loader2 size={11} className="pvd-spin" />
                                {t("pvd.pinging")}
                              </>
                            ) : ping ? (
                              ping.ok ? (
                                <>
                                  <Check size={11} />
                                  {ping.embedDim
                                    ? `${ping.embedDim}d · ${ping.latencyMs}ms`
                                    : `${ping.ttftMs || ping.latencyMs}ms`}
                                </>
                              ) : (
                                <>
                                  <XCircle size={11} />
                                  {t("pvd.pingFail")}
                                </>
                              )
                            ) : (
                              <>
                                <Zap size={11} />
                                {t("pvd.ping")}
                              </>
                            )}
                          </button>
                        )}
                      </span>

                      {switches && (
                        <button
                          className="tg"
                          type="button"
                          role="switch"
                          aria-checked={on}
                          aria-disabled={busy === m.id}
                          aria-label={t("set.modelSwitch", { name: m.name || m.id })}
                          title={on ? t("set.modelOnTitle") : t("set.modelOffTitle")}
                          onClick={() => busy !== m.id && onFlip(m)}
                        />
                      )}
                    </div>
                    {showErr && <div className="pvd-row-err">{ping.error}</div>}
                  </div>
                );
              })}
            </div>
          </div>
        );
      })}
    </>
  );
}

function QuotaRow({ label, remaining, resetsAt }: { label?: string; remaining: number; resetsAt?: string }) {
  const pct = Math.round(Math.max(0, Math.min(1, remaining)) * 100);
  const out = pct <= 0;
  return (
    <div className={"qrow" + (label ? "" : " nolabel")}>
      {label && <span>{label}</span>}
      <div className="meter">
        <i className={out ? "red" : pct <= 10 ? "amber" : ""} style={{ width: Math.max(out ? 100 : pct, 2) + "%" }} />
      </div>
      <span className={out ? "errt" : ""}>
        {out ? t("set.exhaustedState") : t("set.quotaLeft", { pct })}
        {resetsAt && !resetsAt.startsWith("0001") ? ` · ${t("set.quotaResets", { time: until(resetsAt) })}` : ""}
      </span>
    </div>
  );
}

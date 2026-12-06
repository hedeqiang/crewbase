// Redesigned Model Provider Detail pane with live Connectivity Check
// (provider-level + per-model TTFT/embedding probes), KPI summary, and model search/filtering.

import { useEffect, useMemo, useState } from "react";
import {
  Activity,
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
  Search,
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
import { kfmt, modelKind, priceLong, priceShort, until } from "../../format";
import { t, type Key } from "../../i18n";
import { isComposing } from "../../ime";
import { openSession, refreshModels, toast } from "../../store";
import { Avatar } from "../Avatar";
import { ProviderMark } from "../ProviderMark";
import { QuotaAccounts } from "./QuotaAccounts";

const capName = (c: string) => (t(`set.cap.${c}` as Key) === `set.cap.${c}` ? c : t(`set.cap.${c}` as Key));
const shortErr = (msg: string) => (msg.length > 72 ? msg.slice(0, 72) + "…" : msg);

/** capabilities at least 80% of the models share */
function commonCaps(list: ModelInfo[]): string[] {
  const n: Record<string, number> = {};
  for (const m of list) for (const c of m.capabilities ?? []) n[c] = (n[c] ?? 0) + 1;
  return Object.keys(n).filter((c) => n[c] >= Math.ceil(list.length * 0.8));
}

export interface ProviderDetailProps {
  provider: ProviderView;
  displayName: string;
  userProvider?: UserProvider;
  agents: AgentView[];
  exhausted: ModelState[];
  isExhausted: boolean;
  listed: ModelInfo[];
  editingList: boolean;
  swBusy: string | null;
  onToggleEditList: () => void;
  onFlipModel: (m: ModelInfo) => void;
  onChooseMagpie: () => void;
  onEditUser: (u: UserProvider) => void;
  onRemoveUser: (u: UserProvider) => void;
  onReloadUser: () => void;
}

export function ProviderDetail({
  provider,
  displayName,
  userProvider,
  agents,
  exhausted,
  isExhausted,
  listed,
  editingList,
  swBusy,
  onToggleEditList,
  onFlipModel,
  onChooseMagpie,
  onEditUser,
  onRemoveUser,
  onReloadUser,
}: ProviderDetailProps) {
  const [modelQ, setModelQ] = useState("");
  const [kindFilter, setKindFilter] = useState<"all" | "chat" | "image" | "video" | "embedding">("all");
  const [refreshing, setRefreshing] = useState(false);

  // Provider-level connectivity check cache keyed by provider ID
  const [checks, setChecks] = useState<Record<string, ProviderCheckResult>>({});
  const [checkingId, setCheckingId] = useState<string | null>(null);

  // Per-model quick ping cache keyed by `${provider.id}:${model.id}`
  const [pings, setPings] = useState<Record<string, ProviderCheckResult>>({});
  const [pingingKey, setPingingKey] = useState<string | null>(null);
  const [expandedErr, setExpandedErr] = useState<Record<string, boolean>>({});

  // Reset local filters when switching provider
  useEffect(() => {
    setModelQ("");
    setKindFilter("all");
  }, [provider.id]);

  const checkRes = checks[provider.id];
  const isChecking = checkingId === provider.id;

  const runProviderCheck = async () => {
    setCheckingId(provider.id);
    try {
      const r = await API.checkProvider(provider.id, { probe: "auto" });
      setChecks((prev) => ({ ...prev, [provider.id]: r }));
      if (r.ok) {
        if (r.probeModel) {
          setPings((prev) => ({ ...prev, [`${provider.id}:${r.probeModel}`]: r }));
        }
        toast(
          r.probeModel
            ? t("pvd.pingToastOk", { model: r.probeModel, ms: r.ttftMs || r.latencyMs })
            : t("pvd.diagOkList"),
        );
        void refreshModels();
      } else {
        toast(t("pvd.pingToastFail", { model: r.probeModel || displayName, error: shortErr(r.error || t("pvd.diagFail")) }));
      }
    } catch (e: any) {
      const msg = e?.message ?? String(e);
      setChecks((prev) => ({
        ...prev,
        [provider.id]: {
          ok: false,
          provider: provider.id,
          listOk: false,
          modelCount: provider.models.length,
          latencyMs: 0,
          error: msg,
          checkedAt: new Date().toISOString(),
        },
      }));
      toast(t("pvd.pingToastFail", { model: displayName, error: shortErr(msg) }));
    } finally {
      setCheckingId((cur) => (cur === provider.id ? null : cur));
    }
  };

  const runModelPing = async (m: ModelInfo) => {
    const key = `${provider.id}:${m.id}`;
    setPingingKey(key);
    try {
      const kind = modelKind(m);
      const r = await API.checkProvider(provider.id, {
        model: m.id,
        probe: kind === "embedding" ? "embed" : "chat",
      });
      setPings((prev) => ({ ...prev, [key]: r }));
      if (r.ok) {
        setExpandedErr((prev) => ({ ...prev, [key]: false }));
        toast(t("pvd.pingToastOk", { model: m.name || m.id, ms: r.ttftMs || r.latencyMs }));
      } else {
        setExpandedErr((prev) => ({ ...prev, [key]: true }));
        toast(t("pvd.pingToastFail", { model: m.name || m.id, error: shortErr(r.error || t("pvd.pingFail")) }));
      }
    } catch (e: any) {
      const msg = e?.message ?? String(e);
      setPings((prev) => ({
        ...prev,
        [key]: {
          ok: false,
          provider: provider.id,
          listOk: true,
          modelCount: provider.models.length,
          probeModel: m.id,
          latencyMs: 0,
          error: msg,
          checkedAt: new Date().toISOString(),
        },
      }));
      setExpandedErr((prev) => ({ ...prev, [key]: true }));
      toast(t("pvd.pingToastFail", { model: m.name || m.id, error: shortErr(msg) }));
    } finally {
      setPingingKey((cur) => (cur === key ? null : cur));
    }
  };

  const handleRefresh = async () => {
    setRefreshing(true);
    try {
      await refreshModels();
      onReloadUser();
    } finally {
      setRefreshing(false);
    }
  };

  // Counts by model kind across the currently displayed list
  const kindCounts = useMemo(() => {
    const c: Record<"chat" | "image" | "video" | "embedding", number> = {
      chat: 0,
      image: 0,
      video: 0,
      embedding: 0,
    };
    for (const m of listed) {
      const k = modelKind(m);
      c[k] = (c[k] ?? 0) + 1;
    }
    return c;
  }, [listed]);

  const presentKinds = useMemo(
    () => (["chat", "image", "video", "embedding"] as const).filter((k) => kindCounts[k] > 0),
    [kindCounts],
  );

  // Aggregated capabilities across all enabled models
  const allCaps = useMemo(() => {
    const set = new Set<string>();
    for (const m of listed) {
      if (m.enabled === false) continue;
      for (const c of m.capabilities ?? []) set.add(c);
    }
    if (provider.supportsEmbed || kindCounts.embedding > 0) set.add("embedding");
    return Array.from(set).slice(0, 5);
  }, [listed, provider.supportsEmbed, kindCounts.embedding]);

  // Filtered models by search query + kind tab
  const filteredModels = useMemo(() => {
    const ql = modelQ.trim().toLowerCase();
    return listed.filter((m) => {
      if (kindFilter !== "all" && modelKind(m) !== kindFilter) return false;
      if (!ql) return true;
      return (
        m.id.toLowerCase().includes(ql) ||
        (m.name || "").toLowerCase().includes(ql) ||
        (m.capabilities ?? []).some((c) => c.toLowerCase().includes(ql))
      );
    });
  }, [listed, modelQ, kindFilter]);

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
                className="btn sm primary"
                type="button"
                disabled={isChecking}
                onClick={() => void runProviderCheck()}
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
                  onClick={() => void runProviderCheck()}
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

        {/* ---- 4-Tile KPI Overview ---- */}
        <section className="pvd-kpis">
          <div className="pvd-kpi">
            <span className="pvd-kpi-lbl">{t("pvd.kpiModels")}</span>
            <div className="pvd-kpi-val">{listed.filter((m) => m.enabled !== false).length}</div>
            <div className="pvd-kpi-sub">
              {presentKinds.map((k) => (
                <span key={k}>
                  {t(`set.kind.${k}` as Key)} {kindCounts[k]}
                </span>
              ))}
            </div>
          </div>

          <div className="pvd-kpi">
            <span className="pvd-kpi-lbl">{t("pvd.kpiLatency")}</span>
            {checkRes ? (
              <>
                <div className={"pvd-kpi-val " + (checkRes.ok ? "ok" : "err")}>
                  {checkRes.ok ? `${checkRes.ttftMs || checkRes.latencyMs} ms` : t("pvd.pingFail")}
                </div>
                <div className="pvd-kpi-sub">
                  <span className="mono" title={checkRes.probeModel || undefined}>
                    {checkRes.probeModel || (checkRes.listOk ? "GET /models" : "")}
                  </span>
                </div>
              </>
            ) : (
              <>
                <div className="pvd-kpi-val sm muted">{t("pvd.kpiLatencyNone")}</div>
                <div className="pvd-kpi-sub">
                  <button
                    type="button"
                    className="pvd-kpi-link"
                    disabled={isChecking}
                    onClick={() => void runProviderCheck()}
                  >
                    {t("pvd.kpiLatencyAction")} →
                  </button>
                </div>
              </>
            )}
          </div>

          <div className="pvd-kpi">
            <span className="pvd-kpi-lbl">{t("pvd.kpiAgents")}</span>
            <div className="pvd-kpi-val">{agents.length}</div>
            <div className="pvd-kpi-sub">
              {agents.length ? (
                agents.slice(0, 3).map((a) => (
                  <button key={a.id} className="uchip" type="button" onClick={() => openSession(a.session)}>
                    <Avatar agent={a} size={15} />
                    {a.name}
                  </button>
                ))
              ) : (
                <span>{t("pvd.kpiAgentsNone")}</span>
              )}
            </div>
          </div>

          <div className="pvd-kpi">
            <span className="pvd-kpi-lbl">{t("pvd.kpiCaps")}</span>
            <div className="pvd-kpi-val">{allCaps.length || 1}</div>
            <div className="pvd-kpi-sub">
              {allCaps.length ? (
                allCaps.map((c) => (
                  <span key={c} className={"cap c-" + c.split("-")[0]}>
                    {capName(c)}
                  </span>
                ))
              ) : (
                <span>{t("pvd.kpiCapsNone")}</span>
              )}
            </div>
          </div>
        </section>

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
            {t("set.availableModels", { n: filteredModels.length })}
            {listed.some((m) => m.enabled === false) && (
              <span className="small">
                · {t("set.modelsOff", { n: listed.filter((m) => m.enabled === false).length })}
              </span>
            )}
          </span>
          {presentKinds.length > 1 && (
            <div className="pvd-pills" role="group">
              <button
                type="button"
                className="pvd-pill"
                aria-pressed={kindFilter === "all"}
                onClick={() => setKindFilter("all")}
              >
                {t("pvd.filterAll")}
                <span className="n">{listed.length}</span>
              </button>
              {presentKinds.map((k) => (
                <button
                  key={k}
                  type="button"
                  className="pvd-pill"
                  aria-pressed={kindFilter === k}
                  onClick={() => setKindFilter(k)}
                >
                  {t(`set.kind.${k}` as Key)}
                  <span className="n">{kindCounts[k]}</span>
                </button>
              ))}
            </div>
          )}
          <div className="pvd-mtools">
            {listed.length > 5 && (
              <label className="pvd-search">
                <Search size={13} />
                <input
                  value={modelQ}
                  onChange={(e) => setModelQ(e.target.value)}
                  onKeyDown={(e) => {
                    if (!isComposing(e) && e.key === "Escape") setModelQ("");
                  }}
                  placeholder={t("pvd.searchModels")}
                />
              </label>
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
        ) : filteredModels.length === 0 ? (
          <div className="empty">
            {t("pvd.noFilterMatch")}{" "}
            <button
              type="button"
              className="pvd-kpi-link"
              onClick={() => {
                setModelQ("");
                setKindFilter("all");
              }}
            >
              {t("pvd.clearFilter")}
            </button>
          </div>
        ) : (
          <ModelDirectory
            provider={provider}
            models={filteredModels}
            busy={swBusy}
            onFlip={onFlipModel}
            switches={editingList}
            pings={pings}
            pingingKey={pingingKey}
            expandedErr={expandedErr}
            onPing={(m) => void runModelPing(m)}
            onToggleErr={(k) => setExpandedErr((prev) => ({ ...prev, [k]: !prev[k] }))}
          />
        )}
      </div>
    </div>
  );
}

function ModelDirectory({
  provider,
  models,
  busy,
  onFlip,
  switches,
  pings,
  pingingKey,
  expandedErr,
  onPing,
  onToggleErr,
}: {
  provider: ProviderView;
  models: ModelInfo[];
  busy: string | null;
  onFlip: (m: ModelInfo) => void;
  switches: boolean;
  pings: Record<string, ProviderCheckResult>;
  pingingKey: string | null;
  expandedErr: Record<string, boolean>;
  onPing: (m: ModelInfo) => void;
  onToggleErr: (key: string) => void;
}) {
  const kinds = (["chat", "image", "video", "embedding"] as const).filter((k) =>
    models.some((m) => modelKind(m) === k),
  );
  return (
    <>
      {kinds.map((kind) => {
        const list = models.filter((m) => modelKind(m) === kind);
        const common = commonCaps(list);
        return (
          <div key={kind} className="mkgroup">
            {kinds.length > 1 && (
              <div className="mkh">
                <span className={"mkind k-" + kind}>{t(`set.kind.${kind}` as Key)}</span>
                <span className="small">
                  {t(`set.kindDesc.${kind}` as Key)} · {list.length}
                </span>
              </div>
            )}
            {common.length > 0 && list.length > 3 && (
              <div className="mcommon small">
                {t("set.capsAll")}
                {common.map((c) => (
                  <span key={c} className={"cap c-" + c.split("-")[0]}>
                    {capName(c)}
                  </span>
                ))}
              </div>
            )}
            <div className="mtable">
              {list.map((m) => {
                const on = m.enabled !== false;
                const levels = (m.efforts ?? []).length;
                const key = `${provider.id}:${m.id}`;
                const ping = pings[key];
                const pinging = pingingKey === key;
                const canPing = kind === "chat" || kind === "embedding";
                const showErr = !!ping && !ping.ok && !!ping.error && !!expandedErr[key];
                return (
                  <div className="pvd-mrow-wrap" key={m.id}>
                    <div className={"pvd-mrow" + (on ? "" : " off") + (switches ? " has-switch" : "")}>
                      <span className="g">
                        <b>{m.name || m.id}</b>
                        <span className="mono">{m.id}</span>
                      </span>

                      <span className="caps">
                        {(m.capabilities ?? [])
                          .filter((c) => list.length <= 3 || !common.includes(c))
                          .map((c) => (
                            <span key={c} className={"cap c-" + c.split("-")[0]}>
                              {capName(c)}
                            </span>
                          ))}
                        {list.length > 3 &&
                          common
                            .filter((c) => !(m.capabilities ?? []).includes(c))
                            .map((c) => (
                              <span key={"no" + c} className="cap c-none" title={t("set.capMissing", { cap: capName(c) })}>
                                {t("set.capNo", { cap: capName(c) })}
                              </span>
                            ))}
                        {levels > 1 && (
                          <span className="cap c-reasoning" title={(m.efforts ?? []).join(" · ")}>
                            {t("set.capLevels", { n: levels })}
                          </span>
                        )}
                      </span>

                      <span className="pvd-mmeta">
                        {kind === "chat" ? (
                          <>
                            <span
                              className="mctx"
                              title={m.maxOutput ? t("mc.maxOut", { n: kfmt(m.maxOutput) }) : undefined}
                            >
                              {m.contextWindow ? kfmt(m.contextWindow) : "—"}
                            </span>
                            <span className="mprice" title={priceLong(m.pricing) || t("mc.noPrice")}>
                              {priceShort(m.pricing) || "—"}
                            </span>
                          </>
                        ) : (
                          <span className={"mkind sm k-" + kind}>{t(`set.kind.${kind}` as Key)}</span>
                        )}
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

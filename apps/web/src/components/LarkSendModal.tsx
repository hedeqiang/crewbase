import "../styles/29-datasources.css";
import { useCallback, useEffect, useMemo, useState } from "react";
import {
  Check,
  Copy,
  ExternalLink,
  FileText,
  MessageSquare,
  RefreshCw,
  Send,
  ShieldAlert,
  ShieldCheck,
  Table2,
  X,
} from "lucide-react";
import {
  DataSourcesAPI,
  type DataSourceQueryResult,
  type LarkBitableMode,
  type LarkBitableTable,
  type LarkChatItem,
  type LarkSendResult,
  type LarkStatusInfo,
  type LarkTarget,
} from "../api";
import { t } from "../i18n";
import { setState, toast } from "../store";

const BITABLE_MODES: { id: LarkBitableMode; titleKey: "ds.lark.modeCreateApp" | "ds.lark.modeCreateTable" | "ds.lark.modeAppend" | "ds.lark.modeUpsert"; subKey: "ds.lark.modeCreateAppSub" | "ds.lark.modeCreateTableSub" | "ds.lark.modeAppendSub" | "ds.lark.modeUpsertSub" }[] = [
  { id: "create_app", titleKey: "ds.lark.modeCreateApp", subKey: "ds.lark.modeCreateAppSub" },
  { id: "create_table", titleKey: "ds.lark.modeCreateTable", subKey: "ds.lark.modeCreateTableSub" },
  { id: "append", titleKey: "ds.lark.modeAppend", subKey: "ds.lark.modeAppendSub" },
  { id: "upsert", titleKey: "ds.lark.modeUpsert", subKey: "ds.lark.modeUpsertSub" },
];

export function LarkSendModal({
  res,
  defaultTitle,
  onClose,
}: {
  res: DataSourceQueryResult;
  defaultTitle?: string;
  onClose: () => void;
}) {
  const [status, setStatus] = useState<LarkStatusInfo | null>(null);
  const [loadingStatus, setLoadingStatus] = useState(true);
  const [target, setTarget] = useState<LarkTarget>("bitable");
  const [title, setTitle] = useState(() => (defaultTitle?.trim() || `${res.datasourceName} 数据查询`).slice(0, 80));
  const [summary, setSummary] = useState("");
  const [asMode, setAsMode] = useState<"" | "user" | "bot">("");

  // IM state
  const [chats, setChats] = useState<LarkChatItem[]>([]);
  const [loadingChats, setLoadingChats] = useState(false);
  const [receiveId, setReceiveId] = useState("");

  // Bitable state
  const [bitableMode, setBitableMode] = useState<LarkBitableMode>("create_app");
  const [bitableApp, setBitableApp] = useState("");
  const [bitableTables, setBitableTables] = useState<LarkBitableTable[]>([]);
  const [loadingTables, setLoadingTables] = useState(false);
  const [bitableTable, setBitableTable] = useState("");
  const [keyColumn, setKeyColumn] = useState(() => res.columns[0]?.name ?? "");

  // Submission state
  const [sending, setSending] = useState(false);
  const [err, setErr] = useState("");
  const [done, setDone] = useState<LarkSendResult | null>(null);

  const loadChats = useCallback(async (asVal: string) => {
    setLoadingChats(true);
    try {
      const r = await DataSourcesAPI.larkChats("", asVal);
      setChats(r.chats ?? []);
    } catch {
      setChats([]);
    } finally {
      setLoadingChats(false);
    }
  }, []);

  useEffect(() => {
    let active = true;
    DataSourcesAPI.larkStatus()
      .then((st) => {
        if (!active) return;
        setStatus(st);
        setLoadingStatus(false);
        if (st.ready) void loadChats("");
      })
      .catch(() => {
        if (!active) return;
        setStatus({ ready: false, installed: false, enabled: false });
        setLoadingStatus(false);
      });
    return () => {
      active = false;
    };
  }, [loadChats]);

  const fetchTables = async () => {
    if (!bitableApp.trim()) return;
    setLoadingTables(true);
    setErr("");
    try {
      const r = await DataSourcesAPI.larkBitableTables(bitableApp.trim(), asMode);
      setBitableTables(r.tables ?? []);
      if (r.tables?.length && !bitableTable) {
        setBitableTable(r.tables[0].tableId);
      }
    } catch (e: any) {
      const msg = e?.message ?? String(e);
      setErr(/external export to Lark\/Feishu is disabled by security policy/i.test(msg) ? t("ds.lark.blockedPolicy") : msg);
    } finally {
      setLoadingTables(false);
    }
  };

  const canSend = useMemo(() => {
    if (!status?.ready || sending) return false;
    if (target === "im") return Boolean(receiveId.trim());
    if (target === "bitable") {
      if (bitableMode === "create_app") return true;
      if (!bitableApp.trim()) return false;
      if (bitableMode === "upsert" && !keyColumn.trim()) return false;
      return true;
    }
    return Boolean(title.trim());
  }, [status?.ready, sending, target, receiveId, bitableMode, bitableApp, keyColumn, title]);

  const doSend = async () => {
    if (!canSend) return;
    setSending(true);
    setErr("");
    setDone(null);
    try {
      const r = await DataSourcesAPI.sendToLark({
        target,
        resultId: res.resultId,
        datasourceId: res.datasourceId,
        query: res.query,
        index: res.index,
        title: title.trim() || undefined,
        summary: summary.trim() || undefined,
        receiveId: target === "im" ? receiveId.trim() : undefined,
        bitableMode: target === "bitable" ? bitableMode : undefined,
        bitableApp: target === "bitable" && bitableMode !== "create_app" ? bitableApp.trim() : undefined,
        bitableTable: target === "bitable" ? bitableTable.trim() || undefined : undefined,
        keyColumn: target === "bitable" && bitableMode === "upsert" ? keyColumn : undefined,
        as: asMode || undefined,
      });
      setDone(r);
    } catch (e: any) {
      const msg = e?.message ?? String(e);
      setErr(/external export to Lark\/Feishu is disabled by security policy/i.test(msg) ? t("ds.lark.blockedPolicy") : msg);
    } finally {
      setSending(false);
    }
  };

  const goSetup = () => {
    onClose();
    setState({ view: "settings", settings: "market", settingsList: false });
  };

  return (
    <div className="scrim" role="presentation" onClick={onClose}>
      <div className="modal ds-modal ds-lark-modal" role="dialog" aria-modal="true" onClick={(e) => e.stopPropagation()}>
        <div className="ds-mhead">
          <div style={{ display: "flex", alignItems: "center", gap: 8, minWidth: 0 }}>
            <Send size={15} />
            <b>{t("ds.lark.modalTitle")}</b>
            {(res.maskedColumns?.length ?? 0) > 0 && (
              <span className="ds-shield">
                <ShieldCheck size={11} />
                {t("ds.lark.safeMask", { n: res.maskedColumns!.length })}
              </span>
            )}
          </div>
          <button type="button" className="ix" aria-label={t("common.close")} onClick={onClose}>
            <X size={14} />
          </button>
        </div>

        <div className="ds-mbody">
          {loadingStatus ? (
            <div className="small muted" style={{ padding: 24, textAlign: "center" }}>
              {t("common.loading")}
            </div>
          ) : !status?.ready ? (
            <div className="ds-secbox" style={{ alignItems: "center", textAlign: "center", padding: 28 }}>
              <ShieldAlert size={22} className="muted" />
              <b>{t("ds.lark.notReadyTitle")}</b>
              <p className="small muted" style={{ margin: 0, maxWidth: "46ch" }}>
                {t("ds.lark.notReadyDesc")}
              </p>
              <button type="button" className="btn sm pri" onClick={goSetup}>
                {t("ds.lark.goSetup")}
              </button>
            </div>
          ) : (
            <>
              <div className="ds-lark-tabs" role="tablist">
                <button
                  type="button"
                  role="tab"
                  className={target === "bitable" ? "on" : ""}
                  onClick={() => {
                    setTarget("bitable");
                    setErr("");
                    setDone(null);
                  }}
                >
                  <Table2 size={13} />
                  {t("ds.lark.tabBitable")}
                </button>
                <button
                  type="button"
                  role="tab"
                  className={target === "im" ? "on" : ""}
                  onClick={() => {
                    setTarget("im");
                    setErr("");
                    setDone(null);
                  }}
                >
                  <MessageSquare size={13} />
                  {t("ds.lark.tabIm")}
                </button>
                <button
                  type="button"
                  role="tab"
                  className={target === "doc" ? "on" : ""}
                  onClick={() => {
                    setTarget("doc");
                    setErr("");
                    setDone(null);
                  }}
                >
                  <FileText size={13} />
                  {t("ds.lark.tabDoc")}
                </button>
              </div>

              {target === "im" && (
                <>
                  <div className="ds-field">
                    <div style={{ display: "flex", alignItems: "center", justifyContent: "space-between" }}>
                      <label>{t("ds.lark.chat")}</label>
                      <button type="button" className="btn sm ghost" disabled={loadingChats} onClick={() => void loadChats(asMode)}>
                        <RefreshCw size={11} className={loadingChats ? "spin-ic" : ""} />
                        {t("ds.lark.refreshChats")}
                      </button>
                    </div>
                    {chats.length > 0 && (
                      <select className="fi" value={chats.some((c) => c.chatId === receiveId) ? receiveId : ""} onChange={(e) => e.target.value && setReceiveId(e.target.value)}>
                        <option value="">{t("ds.lark.chatSelectPh")}</option>
                        {chats.map((c) => (
                          <option key={c.chatId} value={c.chatId}>
                            {c.name || c.chatId} ({c.chatId})
                          </option>
                        ))}
                      </select>
                    )}
                    <input
                      className="fi mono"
                      value={receiveId}
                      placeholder={t("ds.lark.chatPh")}
                      onChange={(e) => setReceiveId(e.target.value)}
                    />
                    {!loadingChats && chats.length === 0 && <span className="small muted">{t("ds.lark.noChats")}</span>}
                  </div>
                  <div className="ds-field">
                    <label>{t("ds.lark.title")}</label>
                    <input className="fi" value={title} placeholder={t("ds.lark.titlePh")} onChange={(e) => setTitle(e.target.value)} />
                  </div>
                  <div className="ds-field">
                    <label>{t("ds.lark.summary")}</label>
                    <textarea className="fi" rows={2} value={summary} placeholder={t("ds.lark.summaryPh")} onChange={(e) => setSummary(e.target.value)} />
                  </div>
                </>
              )}

              {target === "bitable" && (
                <>
                  <div className="ds-field">
                    <label>{t("ds.lark.bitableMode")}</label>
                    <div className="ds-btmodes">
                      {BITABLE_MODES.map((m) => (
                        <button
                          key={m.id}
                          type="button"
                          className={"ds-btmode" + (bitableMode === m.id ? " on" : "")}
                          onClick={() => {
                            setBitableMode(m.id);
                            setErr("");
                          }}
                        >
                          <b>{t(m.titleKey)}</b>
                          <span>{t(m.subKey)}</span>
                        </button>
                      ))}
                    </div>
                  </div>

                  {bitableMode === "create_app" ? (
                    <div className="ds-fgrid">
                      <div className="ds-field">
                        <label>{t("ds.lark.title")}</label>
                        <input className="fi" value={title} placeholder={t("ds.lark.titlePh")} onChange={(e) => setTitle(e.target.value)} />
                      </div>
                      <div className="ds-field">
                        <label>{t("ds.lark.tableName")}</label>
                        <input className="fi" value={bitableTable} placeholder={t("ds.lark.tableNamePh")} onChange={(e) => setBitableTable(e.target.value)} />
                      </div>
                    </div>
                  ) : (
                    <>
                      <div className="ds-field">
                        <label>{t("ds.lark.bitableUrl")}</label>
                        <div className="ds-uribar">
                          <input
                            className="fi mono"
                            value={bitableApp}
                            placeholder={t("ds.lark.bitableUrlPh")}
                            onChange={(e) => setBitableApp(e.target.value)}
                          />
                          {bitableMode !== "create_table" && (
                            <button type="button" className="btn sm" disabled={loadingTables || !bitableApp.trim()} onClick={() => void fetchTables()}>
                              {loadingTables ? t("ds.lark.loadingTables") : t("ds.lark.loadTables")}
                            </button>
                          )}
                        </div>
                      </div>

                      {bitableMode === "create_table" ? (
                        <div className="ds-field">
                          <label>{t("ds.lark.tableName")}</label>
                          <input className="fi" value={bitableTable} placeholder={t("ds.lark.tableNamePh")} onChange={(e) => setBitableTable(e.target.value)} />
                        </div>
                      ) : (
                        <div className="ds-fgrid">
                          <div className="ds-field">
                            <label>{t("ds.lark.tableSelect")}</label>
                            {bitableTables.length > 0 ? (
                              <select className="fi" value={bitableTable} onChange={(e) => setBitableTable(e.target.value)}>
                                {bitableTables.map((tb) => (
                                  <option key={tb.tableId} value={tb.tableId}>
                                    {tb.name} ({tb.tableId})
                                  </option>
                                ))}
                              </select>
                            ) : (
                              <input className="fi mono" value={bitableTable} placeholder={t("ds.lark.tableIdPh")} onChange={(e) => setBitableTable(e.target.value)} />
                            )}
                          </div>
                          {bitableMode === "upsert" && (
                            <div className="ds-field">
                              <label>{t("ds.lark.keyColumn")}</label>
                              <select className="fi mono" value={keyColumn} onChange={(e) => setKeyColumn(e.target.value)}>
                                {res.columns.map((c) => (
                                  <option key={c.name} value={c.name}>
                                    {c.name}
                                  </option>
                                ))}
                              </select>
                            </div>
                          )}
                        </div>
                      )}
                    </>
                  )}
                </>
              )}

              {target === "doc" && (
                <>
                  <div className="ds-field">
                    <label>{t("ds.lark.title")}</label>
                    <input className="fi" value={title} placeholder={t("ds.lark.titlePh")} onChange={(e) => setTitle(e.target.value)} />
                  </div>
                  <div className="ds-field">
                    <label>{t("ds.lark.summary")}</label>
                    <textarea className="fi" rows={3} value={summary} placeholder={t("ds.lark.summaryPh")} onChange={(e) => setSummary(e.target.value)} />
                  </div>
                  <div className="small muted">{t("ds.lark.docHint", { n: res.rowCount })}</div>
                </>
              )}

              {err && (
                <div className="ds-testbanner err">
                  <div className="ds-testbanner-l">
                    <ShieldAlert size={14} style={{ flex: "none" }} />
                    <span>{err}</span>
                  </div>
                </div>
              )}

              {done && (
                <div className="ds-testbanner ok">
                  <div className="ds-testbanner-l">
                    <Check size={14} style={{ flex: "none" }} />
                    <span>
                      {done.target === "im"
                        ? t("ds.lark.doneIm", { n: done.rowsTotal })
                        : done.target === "doc"
                          ? t("ds.lark.doneDoc", { n: done.rowsTotal })
                          : t("ds.lark.doneBitable", {
                              created: done.created ?? 0,
                              updated: done.updated ? t("ds.lark.doneBitableUpdated", { n: done.updated }) : "",
                            })}
                    </span>
                  </div>
                  {done.url && (
                    <div style={{ display: "flex", gap: 6, flex: "none" }}>
                      <button
                        type="button"
                        className="btn sm ghost"
                        onClick={() => {
                          void navigator.clipboard?.writeText(done.url!);
                          toast(t("ds.lark.linkCopied"));
                        }}
                      >
                        <Copy size={11} />
                        {t("ds.lark.copyLink")}
                      </button>
                      <a href={done.url} target="_blank" rel="noreferrer" className="btn sm pri" style={{ textDecoration: "none" }}>
                        <ExternalLink size={11} />
                        {t("ds.lark.openInLark")}
                      </a>
                    </div>
                  )}
                </div>
              )}
            </>
          )}
        </div>

        <div className="ds-mfoot">
          {status?.ready ? (
            <label className="small" style={{ display: "inline-flex", alignItems: "center", gap: 6 }}>
              <span className="muted">{t("ds.lark.identity")}</span>
              <select className="fi" style={{ height: 28, padding: "0 8px", fontSize: 12, width: "auto" }} value={asMode} onChange={(e) => setAsMode(e.target.value as "" | "user" | "bot")}>
                <option value="">{t("ds.lark.asDefault")}</option>
                <option value="user">{t("ds.lark.asUser")}</option>
                <option value="bot">{t("ds.lark.asBot")}</option>
              </select>
            </label>
          ) : (
            <span />
          )}
          <div style={{ display: "flex", gap: 8 }}>
            <button type="button" className="btn sm ghost" onClick={onClose}>
              {t("common.close")}
            </button>
            {status?.ready && (
              <button type="button" className="btn sm pri" disabled={!canSend} onClick={() => void doSend()}>
                <Send size={12} />
                {sending ? t("ds.lark.sending") : t("ds.lark.send")}
              </button>
            )}
          </div>
        </div>
      </div>
    </div>
  );
}

// 设置 › 模型: providers and their models (on / off, prices, quota, live connectivity),
// adding and editing a provider, routing and the model catalog.

import "../../styles/26-provider-detail.css";
import { AddProviderDialog } from "./AddProvider";
import { MagpieModelsDialog, ModelCatalog } from "./ModelSources";
import { useEffect, useMemo, useState } from "react";
import { Plus, Search } from "lucide-react";
import { Head } from "./Head";
import { API, type ModelInfo, type ProviderView, type UserProvider } from "../../api";
import { t, type Key } from "../../i18n";
import { providerName } from "../../format";
import { refreshModels, setState, toast, useStore, resync } from "../../store";
import { Routing } from "./Routing";
import { ProviderMark } from "../ProviderMark";
import { confirmDialog } from "../Confirm";
import { ProviderDetail } from "./ProviderDetail";

function providerState(p: ProviderView, exhausted: boolean): "ok" | "err" | "" {
  if (p.error || exhausted) return "err";
  return "ok";
}

export function Models() {
  const models = useStore((s) => s.models);
  const agents = useStore((s) => s.agents);
  const [sel, setSel] = useState<string | null>(null);
  const tab = useStore((s) => s.modelsTab);
  const setTab = (v: "providers" | "routing" | "catalog") => setState({ modelsTab: v });
  const [q, setQ] = useState("");
  const [adding, setAdding] = useState(false);
  const [editing, setEditing] = useState<UserProvider | null>(null);
  const [choosingMagpie, setChoosingMagpie] = useState(false);

  // 额度 changes while you look (and was read when the app started, maybe
  // before a gateway had it): fresh on opening, then every minute
  useEffect(() => {
    void refreshModels();
    const iv = window.setInterval(() => document.visibilityState === "visible" && void refreshModels(), 60_000);
    return () => window.clearInterval(iv);
  }, []);

  const [userProv, setUserProv] = useState<UserProvider[]>([]);
  const pname = (id: string) => userProv.find((u) => u.id === id)?.name || providerName(id);
  const loadUser = () =>
    API.providers()
      .then((r) => setUserProv(r.providers))
      .catch(() => setUserProv([]));
  useEffect(() => {
    void loadUser();
  }, [models]);

  const providers = useMemo(() => models?.providers ?? [], [models]);
  const exhaustedOf = (p: ProviderView) =>
    (models?.exhausted ?? []).filter((x) => x.model === p.id || x.model.startsWith(p.id + "/"));
  const isEx = (p: ProviderView) => exhaustedOf(p).length > 0 || (!!p.quota?.known && p.quota.remaining <= 0);
  const groups = useMemo(() => {
    const ql = q.trim().toLowerCase();
    const out: [string, ProviderView[]][] = [];
    for (const kind of ["api", "local"]) {
      const ps = providers.filter(
        (p) =>
          (p.kind === kind || (kind === "api" && p.kind !== "local")) &&
          (!ql || p.id.toLowerCase().includes(ql) || pname(p.id).toLowerCase().includes(ql)),
      );
      if (ps.length) out.push([kind, ps]);
    }
    return out;
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [providers, q, userProv]);

  const cur = providers.find((p) => p.id === sel) ?? groups[0]?.[1][0];

  // every model of the selected provider with its on/off switch (the
  // pickers' list leaves out what magpie / added providers have off)
  const [sw, setSw] = useState<{ provider: string; models: ModelInfo[] } | null>(null);
  const [swBusy, setSwBusy] = useState<string | null>(null);
  const [editingList, setEditingList] = useState(false);
  useEffect(() => setEditingList(false), [cur?.id]);
  useEffect(() => {
    if (!cur || !editingList) return;
    let live = true;
    API.modelSwitches(cur.id).then(
      (r) => live && setSw({ provider: cur.id, models: r.models ?? [] }),
      () => live && setSw(null),
    );
    return () => {
      live = false;
    };
  }, [cur?.id, cur?.models, editingList]);

  const listed = cur
    ? editingList && sw?.provider === cur.id && sw.models.length
      ? sw.models
      : cur.models.filter((m) => m.enabled !== false)
    : [];

  const flip = async (m: ModelInfo) => {
    if (!cur) return;
    setSwBusy(m.id);
    try {
      const r = await API.setModelSwitch(cur.id, m.id, m.enabled === false);
      setSw({ provider: cur.id, models: r.models ?? [] });
      toast(t(m.enabled === false ? "set.modelOnToast" : "set.modelOffToast", { name: m.name || m.id }));
      void refreshModels();
    } catch (e: any) {
      toast(e?.message ?? String(e));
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
      void loadUser();
    } catch (e: any) {
      toast(t("ap.failed", { error: e?.message ?? String(e) }));
    }
  };

  const users = cur ? Object.values(agents).filter((a) => (a.models ?? []).some((r) => r.provider === cur.id)) : [];
  const curUser = cur ? userProv.find((u) => u.id === cur.id) : undefined;

  return (
    <>
      <Head
        title={t("set.models")}
        sub={t("sub.models")}
        right={
          <>
            <div className="seg">
              <button type="button" aria-pressed={tab === "providers" && !adding} onClick={() => (setAdding(false), setTab("providers"))}>
                {t("set.providers")}
              </button>
              <button type="button" aria-pressed={tab === "routing" && !adding} onClick={() => (setAdding(false), setTab("routing"))}>
                {t("set.routing")}
              </button>
              <button type="button" aria-pressed={tab === "catalog" && !adding} onClick={() => (setAdding(false), setTab("catalog"))}>
                {t("mcat.tab")}
              </button>
            </div>
            <button className="btn" type="button" aria-pressed={adding} onClick={() => setAdding(true)}>
              <Plus size={14} />
              {t("set.addProvider")}
            </button>
          </>
        }
      />
      {editing && (
        <AddProviderDialog
          existing={providers.map((p) => p.id)}
          edit={editing}
          onClose={() => {
            setEditing(null);
            void loadUser();
          }}
        />
      )}
      {choosingMagpie && <MagpieModelsDialog onClose={() => setChoosingMagpie(false)} />}
      {adding ? (
        <AddProviderDialog page existing={providers.map((p) => p.id)} onClose={() => setAdding(false)} />
      ) : tab === "routing" ? (
        <Routing />
      ) : tab === "catalog" ? (
        <ModelCatalog />
      ) : providers.length === 0 ? (
        <div className="vb">
          <div className="empty">{models ? t("set.noProviders") : t("common.loading")}</div>
        </div>
      ) : (
        <div className="pvwrap">
          <div className="pvlist">
            <label className="search">
              <Search size={14} />
              <input value={q} onChange={(e) => setQ(e.target.value)} placeholder={t("set.searchProviders")} />
            </label>
            {groups.map(([kind, ps]) => (
              <div key={kind}>
                <div className="pvg">{t(`kind.${kind}` as Key)}</div>
                {ps.map((p) => {
                  const st = providerState(p, isEx(p));
                  const enabledCount = p.models.filter((m) => m.enabled !== false).length;
                  return (
                    <button key={p.id} type="button" className="pvi" aria-current={cur?.id === p.id} onClick={() => setSel(p.id)}>
                      <ProviderMark provider={p.id} size={22} />
                      <span className="g">
                        <b>{pname(p.id)}</b>
                        <span>{p.error ? t("set.errorState") : isEx(p) ? t("set.exhaustedState") : t("set.connectedState")}</span>
                      </span>
                      <span className="pv-cnt">{enabledCount}</span>
                      {st && <span className={"sdot " + st} />}
                    </button>
                  );
                })}
              </div>
            ))}
          </div>
          {cur && (
            <ProviderDetail
              provider={cur}
              displayName={pname(cur.id)}
              userProvider={curUser}
              agents={users}
              exhausted={exhaustedOf(cur)}
              isExhausted={isEx(cur)}
              listed={listed}
              editingList={editingList}
              swBusy={swBusy}
              onToggleEditList={() => setEditingList((v) => !v)}
              onFlipModel={(m) => void flip(m)}
              onChooseMagpie={() => setChoosingMagpie(true)}
              onEditUser={(u) => setEditing(u)}
              onRemoveUser={(u) => void removeUser(u)}
              onReloadUser={() => void loadUser()}
            />
          )}
        </div>
      )}
    </>
  );
}

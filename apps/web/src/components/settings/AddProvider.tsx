import "../../styles/07h-add-provider.css";
import "../../styles/24-add-provider-page.css";
import { AlertTriangle, Check, ChevronDown, ChevronLeft, ChevronRight, ExternalLink, KeyRound, Loader2, Plus, Search, ShieldCheck, Sparkles, X } from "lucide-react";
import { useEffect, useMemo, useRef, useState } from "react";
import { API, desktop, type ModelKind, type ProviderPreset, type ProviderTestResult, type UserProvider } from "../../api";
import { classifyModelId, modelKind } from "../../format";
import { getLang, t, type Key } from "../../i18n";
import { isComposing } from "../../ime";
import { resync, toast } from "../../store";
import { autoIcon, IconMark, markName, PICKABLE, ProviderMark } from "../ProviderMark";
import { ModelChecklist } from "./ModelChecklist";

type Step = "pick" | "key";

/** Settings › 模型 › 添加提供方: pick a provider, paste the key, test,
 *  choose models, add. The key goes to the vault; the provider is
 *  live immediately, no restart.
 *
 *  With `edit`, the same dialog edits an added provider, opened at the
 *  models step: the listing is fetched again with the stored key, models
 *  can be ticked / unticked or typed by hand, and a blank key keeps the
 *  stored one. */
export function AddProviderDialog({ onClose, existing, edit, page }: { onClose: () => void; existing: string[]; edit?: UserProvider; page?: boolean }) {
  const [presets, setPresets] = useState<ProviderPreset[] | null>(null);
  const [loadErr, setLoadErr] = useState("");
  const [step, setStep] = useState<Step>(edit ? "key" : "pick");
  const [q, setQ] = useState("");
  const [pre, setPre] = useState<ProviderPreset | null>(null);
  const [custom, setCustom] = useState(!!edit && !edit.preset);
  const [id, setId] = useState(edit?.id ?? "");
  const [name, setName] = useState(edit?.name ?? "");
  const [baseURL, setBaseURL] = useState(edit?.baseURL ?? "");
  const [api, setApi] = useState(edit?.api ?? "openai");
  /** which OpenAI API a custom provider's chat requests use (new ones: 自动) */
  const [resp, setResp] = useState(edit ? (edit.responses ?? "") : "auto");
  const [key, setKey] = useState("");
  /** "" = automatic (detected from the endpoint, name and models) */
  const [icon, setIcon] = useState(edit?.icon ?? "");
  const [iconOpen, setIconOpen] = useState(false);
  const [test, setTest] = useState<ProviderTestResult | null>(null);
  /** ids not in the listing: typed by hand, or enabled before */
  const [extra, setExtra] = useState<string[]>(edit?.models ?? []);
  const [busy, setBusy] = useState<"" | "test" | "add">("");
  const [picked, setPicked] = useState<Set<string>>(new Set(edit?.models ?? []));
  /** model kinds chosen by hand (otherwise: the listing's, else by id) */
  const [kinds, setKinds] = useState<Record<string, ModelKind>>((edit?.kinds as Record<string, ModelKind>) ?? {});
  const keyRef = useRef<HTMLInputElement>(null);

  useEffect(() => {
    API.providers()
      .then((r) => {
        setPresets(r.presets ?? []);
        if (edit?.preset) setPre(r.presets?.find((p) => p.id === edit.preset) ?? null);
      })
      .catch((e: any) => {
        setPresets([]);
        // an older daemon without the providers API answers 404
        setLoadErr(e?.status === 404 ? t("ap.oldDaemon") : t("ap.loadFailed", { error: e?.message ?? String(e) }));
      });
    // editing: list the provider's models again with the stored key
    if (edit) void runTest();
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, []);
  useEffect(() => {
    if (step === "key" && !edit) keyRef.current?.focus();
  }, [step, edit]);

  const en = getLang() === "en";
  const pName = (p: ProviderPreset) => (en ? p.nameEn || p.name : p.name);
  const pDesc = (p: ProviderPreset) => (en ? p.descEn || p.desc : p.desc);
  const pHint = (p: ProviderPreset) => (en ? p.modelHintEn || p.modelHint : p.modelHint);

  const list = useMemo(() => {
    const ql = q.trim().toLowerCase();
    return (presets ?? []).filter(
      (p) => !ql || p.name.toLowerCase().includes(ql) || (p.nameEn || "").toLowerCase().includes(ql) || p.id.includes(ql),
    );
  }, [presets, q]);
  // the four kinds of preset; on the page a row of chips picks one
  const [cat, setCat] = useState<"all" | Group>("all");
  const groups = (["local", "intl", "cn", "platform"] as Group[]).map((g) => ({ g, items: list.filter((p) => groupOf(p) === g) }));
  const locals = list.filter((p) => groupOf(p) === "local");
  const vendors = list.filter((p) => groupOf(p) === "intl" || groupOf(p) === "cn");
  const platforms = list.filter((p) => groupOf(p) === "platform");
  const showCustom = !q.trim() || t("ap.custom").toLowerCase().includes(q.trim().toLowerCase()) || !list.length;
  // Esc on the page: clear search first, then from the key step back to the list, then close
  useEffect(() => {
    if (!page) return;
    const key = (e: KeyboardEvent) => {
      if (e.key !== "Escape" || isComposing(e) || e.defaultPrevented) return;
      e.preventDefault();
      if (step === "pick" && q.trim()) setQ("");
      else if (step === "key" && !edit) setStep("pick");
      else onClose();
    };
    window.addEventListener("keydown", key);
    return () => window.removeEventListener("keydown", key);
  }, [page, step, edit, onClose, q]);

  const choose = (p: ProviderPreset | null) => {
    setPre(p);
    setCustom(!p);
    setId(p?.id ?? "");
    setName(p ? pName(p) : "");
    setBaseURL(p?.baseURL ?? "");
    setApi(p?.api ?? "openai");
    setIcon(p?.icon ?? "");
    // a key typed for another provider is not carried over to this one
    setKey("");
    setTest(null);
    setExtra([]);
    setPicked(new Set());
    setKinds({});
    setStep("key");
  };

  const detected = useMemo(() => autoIcon(baseURL, name, test?.models?.map((m) => m.id) ?? []), [baseURL, name, test]);
  const effIcon = icon || detected;
  // the listing is unavailable: models are typed by hand (editing: also
  // when the re-fetch failed, so the stored list stays editable)
  const manualMode = !!test && !test.ok && (!!test.manualModels || !!edit);
  const listing = test?.ok ? test.models : [];
  const all = [...listing.map((m) => m.id), ...extra.filter((x) => !listing.some((m) => m.id === x))];
  const chosen = all.filter((m) => picked.has(m));

  const input = () => ({
    id: id.trim(),
    name: name.trim(),
    preset: edit ? (edit.preset ?? "") : (pre?.id ?? ""),
    api,
    baseURL: baseURL.trim(),
    apiKey: key,
    icon: custom || edit ? effIcon : (pre?.icon ?? ""),
    responses: custom && api === "openai" ? resp || undefined : undefined,
  });

  const runTest = async () => {
    setBusy("test");
    setTest(null);
    try {
      const r = await API.testProvider(input());
      r.models = r.models ?? [];
      setTest(r);
      // start with two chat models; image / video models are opt-in
      // (editing keeps what is enabled)
      if (r.ok && !edit) setPicked(new Set(r.models.filter((m) => modelKind(m) === "chat").slice(0, 2).map((m) => m.id)));
    } catch (e: any) {
      setTest({ ok: false, latencyMs: 0, models: [], error: e?.message ?? String(e) });
    } finally {
      setBusy("");
    }
  };

  const add = async () => {
    setBusy("add");
    try {
      const models = chosen;
      // send only kinds the daemon would not derive from the id itself
      const marks: Record<string, ModelKind> = {};
      for (const m of models) if (kindOf(m) !== classifyModelId(m)) marks[m] = kindOf(m);
      if (edit) {
        const inp = input();
        await API.updateProvider(edit.id, {
          name: inp.name,
          icon: inp.icon,
          baseURL: inp.baseURL,
          apiKey: key || undefined,
          models,
          kinds: marks,
          // only when changed: an old provider without a choice keeps its fallback to Responses
          responses: custom && api === "openai" && resp !== (edit.responses ?? "") ? resp : undefined,
        });
        toast(t("ap.saved", { name: name || id }));
      } else {
        await API.addProvider({ ...input(), models, kinds: marks });
        toast(t("ap.added", { name: name || id }));
      }
      await resync();
      onClose();
    } catch (e: any) {
      toast(t("ap.failed", { error: e?.message ?? String(e) }));
    } finally {
      setBusy("");
    }
  };

  const kindOf = (m: string): ModelKind => {
    if (kinds[m]) return kinds[m];
    const listed = test?.models?.find((x) => x.id === m);
    return listed ? modelKind(listed) : classifyModelId(m);
  };
  const kindSelect = (m: string) => (
    <select
      className="ap-kind"
      aria-label={t("ap.kindOf", { id: m })}
      value={kindOf(m)}
      onClick={(e) => e.stopPropagation()}
      onChange={(e) => setKinds((k) => ({ ...k, [m]: e.target.value as ModelKind }))}
    >
      <option value="chat">{t("set.kind.chat")}</option>
      <option value="image">{t("set.kind.image")}</option>
      <option value="video">{t("set.kind.video")}</option>
      <option value="embedding">{t("set.kind.embedding")}</option>
    </select>
  );

  const open = (url?: string) => {
    if (!url) return;
    const d = desktop();
    if (d?.openExternal) d.openExternal(url);
    else window.open(url, "_blank", "noopener");
  };

  const addIds = (ids: string[]) => {
    setExtra((x) => [...x, ...ids.filter((i) => !x.includes(i))]);
    setPicked((s) => new Set([...s, ...ids]));
  };

  const idTaken = !edit && !!id && existing.includes(id) && !test?.ok;
  const showIdent = custom || !!edit;
  const keyOptional = !!pre?.optionalKey || isLocalURL(baseURL);

  const card = (p: ProviderPreset) => {
    const added = existing.includes(p.id);
    const label = pName(p);
    const desc = pDesc(p);
    return (
      <button key={p.id} type="button" className="ap-card" disabled={added} onClick={() => choose(p)} title={added ? t("ap.already") : p.baseURL}>
        {p.icon ? <IconMark icon={p.icon} id={p.id} label={label} size={24} /> : <ProviderMark provider={p.id} size={24} />}
        <span className="ap-ct">
          <b>
            {label}
            {fresh.includes(p.id) && !added && <i className="ap-new" aria-label={t("ap.newTag")} title={t("ap.newTag")} />}
          </b>
          {desc && <span>{desc}</span>}
        </span>
        {added ? (
          <span className="ap-state">
            <Check size={13} /> {t("ap.addedTag")}
          </span>
        ) : (
          <ChevronRight size={15} className="ap-go" />
        )}
      </button>
    );
  };
  // a provider just added to the list carries a dot until the dialog has
  // shown it once
  const [fresh] = useState(() => unseenNew());
  useEffect(() => markNewSeen(), []);

  const title = edit ? t("ap.edit", { name: edit.name || edit.id }) : step === "pick" ? t("set.addProvider") : t("ap.connect", { name: name || t("ap.custom") });
  const pickBody = (
    <>
              <label className="search ap-search">
                <Search size={14} />
                <input autoFocus value={q} placeholder={t("ap.search")} onChange={(e) => setQ(e.target.value)} />
              </label>
              {loadErr && (
                <div className="ap-warn">
                  <AlertTriangle size={15} />
                  <span>{loadErr}</span>
                </div>
              )}
              {presets === null && !loadErr && (
                <div className="small ap-loading">
                  <Loader2 size={14} className="spin" /> {t("common.loading")}
                </div>
              )}
              {locals.length > 0 && (
                <>
                  <div className="ap-sec">{t("ap.g.local")}</div>
                  <div className="ap-grid">{locals.map(card)}</div>
                </>
              )}
              {vendors.length > 0 && (
                <>
                  <div className="ap-sec">{t("ap.vendors")}</div>
                  <div className="ap-grid">{vendors.map(card)}</div>
                </>
              )}
              {(platforms.length > 0 || showCustom) && <div className="ap-sec">{t("ap.platforms")}</div>}
              <div className="ap-grid">
                {platforms.map(card)}
                {showCustom && (
                  <button type="button" className="ap-card" disabled={!!loadErr} onClick={() => choose(null)}>
                    <span className="ap-plus">
                      <Plus size={14} />
                    </span>
                    <span className="ap-ct">
                      <b>{t("ap.custom")}</b>
                      <span>{t("ap.customDesc")}</span>
                    </span>
                    <ChevronRight size={15} className="ap-go" />
                  </button>
                )}
              </div>
              <p className="small ap-note">{t("ap.subNote")}</p>
    </>
  );
  const keyBody = (
    <>
              {!showIdent && pre && (
                <div className="ap-who">
                  <IconMark icon={pre.icon || pre.id} id={pre.id} label={pName(pre)} size={36} />
                  <span className="ap-ct">
                    <b>{pName(pre)}</b>
                    <span className="mono">{pre.baseURL}</span>
                  </span>
                </div>
              )}
              {showIdent && (
                <div className="ap-ident">
                  <div className="ap-iconpick">
                    <button
                      type="button"
                      className={"ap-iconbtn" + (iconOpen ? " on" : "")}
                      aria-haspopup="listbox"
                      aria-expanded={iconOpen}
                      title={t("ap.icon")}
                      onClick={() => setIconOpen((v) => !v)}
                    >
                      <IconMark icon={effIcon} id={id || "custom"} label={name || id || "?"} size={28} />
                      <ChevronDown size={12} />
                    </button>
                    <span className="ap-iconhint">
                      {icon ? (
                        <button type="button" className="btn sm ghost" onClick={() => setIcon("")}>
                          <Sparkles size={11} /> {t("ap.iconAutoBack")}
                        </button>
                      ) : (
                        <>
                          <Sparkles size={11} /> {t("ap.iconAuto")}
                        </>
                      )}
                    </span>
                  </div>
                  <div className="ap-row2 grow">
                    <label className="fl">
                      <span>{t("ap.id")}</span>
                      <input className="fi sm" value={id} disabled={!!edit} placeholder="my-provider" onChange={(e) => setId(e.target.value.toLowerCase())} />
                    </label>
                    <label className="fl">
                      <span>{t("ap.name")}</span>
                      <input className="fi sm" value={name} placeholder={t("ap.namePh")} onChange={(e) => setName(e.target.value)} />
                    </label>
                  </div>
                </div>
              )}
              {showIdent && iconOpen && (
                <div className="ap-icons" role="listbox" aria-label={t("ap.icon")}>
                  <button
                    type="button"
                    role="option"
                    aria-selected={!icon}
                    className={"ap-ic auto" + (!icon ? " sel" : "")}
                    title={t("ap.iconAuto")}
                    onClick={() => {
                      setIcon("");
                      setIconOpen(false);
                    }}
                  >
                    <Sparkles size={16} />
                  </button>
                  <button
                    type="button"
                    role="option"
                    aria-selected={icon === "mono"}
                    className={"ap-ic" + (icon === "mono" ? " sel" : "")}
                    title={t("ap.iconMono")}
                    onClick={() => {
                      setIcon("mono");
                      setIconOpen(false);
                    }}
                  >
                    <IconMark icon="mono" id={id || "custom"} label={name || id || "?"} size={20} />
                  </button>
                  {PICKABLE.map((p) => {
                    const label = markName(p.key);
                    return (
                      <button
                        key={p.key}
                        type="button"
                        role="option"
                        aria-selected={icon === p.key}
                        className={"ap-ic" + (icon === p.key ? " sel" : "")}
                        title={label}
                        onClick={() => {
                          setIcon(p.key);
                          setIconOpen(false);
                        }}
                      >
                        <IconMark icon={p.key} id={p.key} label={label} size={20} />
                      </button>
                    );
                  })}
                </div>
              )}
              <label className="fl">
                <span className="flh">
                  {keyOptional ? t("ap.keyOptional") : t("ap.key")}
                  {pre?.keyURL && (
                    <button type="button" className="linkbtn ap-keylink" onClick={() => open(pre.keyURL)}>
                      {t("ap.getKey")} <ExternalLink size={12} />
                    </button>
                  )}
                </span>
                <span className="iwrap fi sm">
                  <KeyRound size={14} />
                  <input
                    ref={keyRef}
                    type="password"
                    autoComplete="off"
                    spellCheck={false}
                    value={key}
                    placeholder={edit ? t("ap.keyKeep", { masked: edit.masked || "••••" }) : keyOptional ? t("ap.keyOptionalPh") : "sk-…"}
                    onChange={(e) => {
                      setKey(e.target.value);
                      if (!edit) setTest(null);
                    }}
                    onKeyDown={(e) => !isComposing(e) && e.key === "Enter" && (key || edit || keyOptional) && void runTest()}
                  />
                </span>
                <span className="small ap-keynote">{edit ? t("ap.keyKeepNote") : keyOptional ? t("ap.keyOptionalNote") : t("ap.keyNote")}</span>
              </label>
              {showIdent || keyOptional ? (
                <label className="fl">
                  <span>{t("ap.base")}</span>
                  <input
                    className="fi sm mono"
                    value={baseURL}
                    placeholder={keyOptional ? "http://127.0.0.1:8000/v1" : "https://…/v1"}
                    onChange={(e) => {
                      setBaseURL(e.target.value);
                      if (!edit) setTest(null);
                    }}
                    onKeyDown={(e) => !isComposing(e) && e.key === "Enter" && (key || edit || keyOptional) && baseURL && void runTest()}
                  />
                </label>
              ) : (
                <details className="ap-adv">
                  <summary>{t("ap.advanced")}</summary>
                  <label className="fl">
                    <span>{t("ap.base")}</span>
                    <input className="fi sm mono" value={baseURL} placeholder="https://…/v1" onChange={(e) => setBaseURL(e.target.value)} />
                  </label>
                </details>
              )}
              {custom && (!edit || api === "openai") && (
                <label className="fl">
                  <span>{t("ap.api")}</span>
                  <select
                    className="fi sm"
                    value={api === "openai" ? `openai:${resp || "never"}` : api}
                    onChange={(e) => {
                      const [a, r] = e.target.value.split(":");
                      setApi(a);
                      if (r) setResp(r);
                    }}
                  >
                    <option value="openai:auto">{t("ap.proto.auto")}</option>
                    <option value="openai:never">OpenAI Chat Completions</option>
                    <option value="openai:always">OpenAI Responses</option>
                    {!edit && <option value="anthropic">Anthropic Messages</option>}
                    {!edit && <option value="gemini">Google Gemini</option>}
                    {!edit && <option value="ollama">Ollama Native API</option>}
                  </select>
                  {api === "openai" && <span className="small muted">{t(`ap.proto.${resp || "never"}Hint` as Key)}</span>}
                </label>
              )}

              {test && !test.ok && !manualMode && <div className="confirmbar errbar">{test.error || t("ap.testFailed")}</div>}
              {(manualMode || test?.ok) && (
                <div className="ap-models">
                  <div className="ap-mh">
                    {test?.ok ? (
                      <span className="okt">
                        <Check size={14} /> {t("ap.connected", { ms: test.latencyMs, n: test.models.length })}
                      </span>
                    ) : (
                      <span className="amt">
                        <AlertTriangle size={14} /> {test?.manualModels ? t("ap.noList") : t("ap.listFailed")}
                      </span>
                    )}
                    {edit && (
                      <button type="button" className="btn sm ghost" disabled={busy !== ""} onClick={() => void runTest()}>
                        {t("ap.refetch")}
                      </button>
                    )}
                  </div>
                  <ModelChecklist
                    models={listing}
                    extra={extra}
                    picked={picked}
                    setPicked={setPicked}
                    kindOf={kindOf}
                    kindSelect={kindSelect}
                    onAdd={addIds}
                    addPlaceholder={pre ? pHint(pre) : undefined}
                    autoFocus={!edit}
                  />
                  <p className="small">
                    {manualMode ? t("ap.manualNote") : t("ap.modelsNote")}
                    {manualMode && test?.error ? <span className="mono ap-err"> {test.error}</span> : null}
                  </p>
                </div>
              )}
              {edit && busy === "test" && (
                <div className="small ap-loading">
                  <Loader2 size={14} className="spin" /> {t("ap.refetching")}
                </div>
              )}
              {idTaken && <p className="small dngt">{t("ap.idTaken", { id })}</p>}

              <div className="mft">
                <button className="btn" type="button" onClick={() => (edit ? onClose() : setStep("pick"))}>
                  {edit ? t("common.cancel") : t("ap.back")}
                </button>
                {test?.ok || manualMode ? (
                  <button className="btn pri" type="button" disabled={busy !== "" || chosen.length === 0} onClick={() => void add()}>
                    {busy === "add" ? <Loader2 size={14} className="spin" /> : null}
                    {edit ? t("ap.save", { n: chosen.length }) : t("ap.add", { n: chosen.length })}
                  </button>
                ) : (
                  <button className="btn pri" type="button" disabled={busy !== "" || (!key && !edit && !keyOptional) || !id || !baseURL} onClick={() => void runTest()}>
                    {busy === "test" ? <Loader2 size={14} className="spin" /> : null}
                    {t("ap.test")}
                  </button>
                )}
              </div>
    </>
  );

  // 设置 › 模型 › 添加提供方 as a page of its own (many presets do not fit
  // a dialog): a bar with 返回 and the search, chips for the kinds, a grid
  if (page)
    return (
      <div className="apage" role="region" aria-label={title}>
        <div className="apage-bar">
          <button className="btn ghost sm" type="button" onClick={() => (step === "key" && !edit ? setStep("pick") : onClose())}>
            <ChevronLeft size={14} />
            {step === "key" && !edit ? t("ap.allProviders") : t("set.models")}
          </button>
          <b className="apage-t">{title}</b>
          {step === "pick" && (
            <label className="search apage-q">
              <Search size={14} />
              <input autoFocus value={q} placeholder={t("ap.search")} aria-label={t("ap.search")} onChange={(e) => setQ(e.target.value)} />
            </label>
          )}
        </div>
        {step === "pick" ? (
          <div className="apage-body">
            <div className="apage-cats" role="tablist" aria-label={t("ap.kinds")}>
              <button type="button" role="tab" aria-selected={cat === "all"} className={"mkkind" + (cat === "all" ? " on" : "")} onClick={() => setCat("all")}>
                {t("ap.g.all")}
                <span>{list.length}</span>
              </button>
              {groups.map(({ g, items }) => (
                <button key={g} type="button" role="tab" aria-selected={cat === g} className={"mkkind" + (cat === g ? " on" : "")} onClick={() => setCat(g)}>
                  {t(`ap.g.${g}` as Key)}
                  <span>{items.length}</span>
                </button>
              ))}
            </div>
            {loadErr && (
              <div className="ap-warn">
                <AlertTriangle size={15} />
                <span>{loadErr}</span>
              </div>
            )}
            {presets === null && !loadErr && (
              <div className="small ap-loading">
                <Loader2 size={14} className="spin" /> {t("common.loading")}
              </div>
            )}
            {groups
              .filter(({ g, items }) => items.length > 0 && (cat === "all" || cat === g))
              .map(({ g, items }) => (
                <section key={g} className="apage-sec">
                  <div className="ap-sec">
                    {t(`ap.g.${g}` as Key)} <span className="muted">{items.length}</span>
                  </div>
                  <div className="ap-grid apage-grid">{items.map(card)}</div>
                </section>
              ))}
            {showCustom && (
              <section className="apage-sec">
                <div className="ap-sec">{t("ap.g.other")}</div>
                <div className="ap-grid apage-grid">
                  <button type="button" className="ap-card" disabled={!!loadErr} onClick={() => choose(null)}>
                    <span className="ap-plus">
                      <Plus size={14} />
                    </span>
                    <span className="ap-ct">
                      <b>{t("ap.custom")}</b>
                      <span>{t("ap.customDesc")}</span>
                    </span>
                    <ChevronRight size={15} className="ap-go" />
                  </button>
                </div>
              </section>
            )}
            {q.trim() && list.length === 0 && <p className="small muted apage-none">{t("ap.noMatch", { q: q.trim() })}</p>}
            <p className="small ap-note">{t("ap.subNote")}</p>
          </div>
        ) : (
          <div className="apage-body apage-key">
            <div className="apk-main">{keyBody}</div>
            <ProviderAside pre={pre} custom={custom} api={api} resp={resp} baseURL={baseURL} test={test} onOpen={open} />
          </div>
        )}
      </div>
    );

  return (
    <>
      <div className="ovscrim show" onMouseDown={onClose} />
      <div className="modal addprov" role="dialog" aria-modal="true" aria-label={title}>
        <div className="mhd">
          <h3>{title}</h3>
          <button className="ib" type="button" aria-label={t("common.close")} onClick={onClose}>
            <X size={16} />
          </button>
        </div>
        <div className="mbd">{step === "pick" ? pickBody : keyBody}</div>
      </div>
    </>
  );
}

/** The key step's side panel (page mode): how to connect this provider,
 *  what it is, and where the key goes. Built from the preset itself. */
function ProviderAside({
  pre,
  custom,
  api,
  resp,
  baseURL,
  test,
  onOpen,
}: {
  pre: ProviderPreset | null;
  custom: boolean;
  api: string;
  resp: string;
  baseURL: string;
  test: ProviderTestResult | null;
  onOpen: (url?: string) => void;
}) {
  const en = getLang() === "en";
  const preName = pre ? (en ? pre.nameEn || pre.name : pre.name) : "";
  const preDesc = pre ? (en ? pre.descEn || pre.desc : pre.desc) : "";
  const preHint = pre ? (en ? pre.modelHintEn || pre.modelHint : pre.modelHint) : "";
  const done = { key: !!test?.ok || !!test?.manualModels, models: !!test?.ok };
  const isLocal = !!pre?.optionalKey || isLocalURL(baseURL);
  const steps = custom
    ? [t("apx.c1"), t("apx.c2"), t("apx.c3")]
    : isLocal
      ? [t("apx.l1", { name: preName }), t("apx.l2"), t("apx.l3")]
      : [pre?.keyURL ? t("apx.s1", { name: preName }) : t("apx.s1nolink"), t("apx.s2"), t("apx.s3")];
  const proto =
    api === "anthropic"
      ? "Anthropic Messages"
      : api === "gemini"
        ? "Google Gemini"
        : api === "ollama"
          ? "Ollama Native API"
          : !custom
            ? pre?.id === "openai"
              ? t("ap.proto.auto")
              : "OpenAI Chat Completions"
            : resp === "auto"
              ? t("ap.proto.auto")
              : resp === "always"
                ? "OpenAI Responses"
                : "OpenAI Chat Completions";
  return (
    <aside className="apk-side" aria-label={t("apx.title")}>
      <section className="apk-card">
        <h4>{t("apx.title")}</h4>
        <ol className="apk-steps">
          {steps.map((x, i) => {
            const on = i === 0 ? done.key : i === 1 ? done.key : done.models;
            return (
              <li key={i} className={on ? "done" : ""}>
                <span className="apk-n" aria-hidden>
                  {on ? <Check size={12} /> : i + 1}
                </span>
                <span>{x}</span>
              </li>
            );
          })}
        </ol>
        {!custom && pre?.keyURL && (
          <button type="button" className="btn sm apk-go" onClick={() => onOpen(pre.keyURL)}>
            <KeyRound size={13} />
            {t("apx.getKey", { name: preName })}
            <ExternalLink size={12} />
          </button>
        )}
      </section>

      <section className="apk-card">
        <h4>{t("apx.about")}</h4>
        <dl className="apk-facts">
          {!custom && preDesc && (
            <>
              <dt>{t("apx.offers")}</dt>
              <dd>{preDesc}</dd>
            </>
          )}
          <dt>{t("apx.protocol")}</dt>
          <dd>{proto}</dd>
          <dt>{t("apx.endpoint")}</dt>
          <dd className={"mono" + (baseURL ? "" : " apk-ph")}>{baseURL || "https://…/v1"}</dd>
          {!custom && preHint && (
            <>
              <dt>{t("apx.models")}</dt>
              <dd>{preHint}</dd>
            </>
          )}
        </dl>
      </section>

      <p className="apk-safe">
        <ShieldCheck size={14} />
        <span>{t("apx.safe")}</span>
      </p>
    </aside>
  );
}

/** The kinds of preset: local on-this-machine runtimes, international vendors, Chinese vendors, platforms. */
type Group = "local" | "intl" | "cn" | "platform";
const groupOf = (p: ProviderPreset): Group =>
  p.group === "local" ? "local" : p.group === "platform" ? "platform" : p.group === "cn" ? "cn" : "intl";

function isLocalURL(raw: string): boolean {
  try {
    const u = new URL(raw.trim());
    const h = u.hostname.toLowerCase();
    return (
      h === "localhost" ||
      h === "127.0.0.1" ||
      h === "::1" ||
      h.endsWith(".local") ||
      /^10\./.test(h) ||
      /^192\.168\./.test(h) ||
      /^172\.(1[6-9]|2\d|3[01])\./.test(h)
    );
  } catch {
    return false;
  }
}

/** Providers new in this version: a dot on their card until the add
 *  dialog has been opened once. */
const NEW_PROVIDERS: string[] = [];
const SEEN_KEY = "crewbase.newProvidersSeen";

function unseenNew(): string[] {
  try {
    const seen: string[] = JSON.parse(localStorage.getItem(SEEN_KEY) || "[]");
    return NEW_PROVIDERS.filter((id) => !seen.includes(id));
  } catch {
    return [];
  }
}

function markNewSeen() {
  try {
    const seen: string[] = JSON.parse(localStorage.getItem(SEEN_KEY) || "[]");
    localStorage.setItem(SEEN_KEY, JSON.stringify([...new Set([...seen, ...NEW_PROVIDERS])]));
  } catch {
    /* storage unavailable: the dot shows again next time */
  }
}

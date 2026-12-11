import "../../styles/05-settings.css";
import "../../styles/07h-add-provider.css";
import "../../styles/24-add-provider-page.css";
import "../../styles/26-provider-detail.css";
import { AlertTriangle, Check, ChevronDown, ChevronLeft, ChevronRight, ExternalLink, Eye, EyeOff, KeyRound, Loader2, Plus, RefreshCw, Search, ShieldCheck, Sparkles, X } from "lucide-react";
import { useEffect, useEffectEvent, useMemo, useRef, useState } from "react";
import { API, desktop, type ModelKind, type ProviderPreset, type ProviderTestResult, type UserProvider } from "../../api";
import { classifyModelId, modelKind } from "../../format";
import { getLang, t, type Key } from "../../i18n";
import { isComposing } from "../../ime";
import { resync, toast } from "../../store";
import { autoIcon, IconMark, markName, PICKABLE, ProviderMark } from "../ProviderMark";
import { ModelChecklist } from "./ModelChecklist";
import { Dialog } from "../Dialog";
import { errMsg, errStatus } from "../../lib/errors";

type Step = "pick" | "key";

/** Settings › 模型 › 添加/编辑提供方:
 *  - In `page` mode (Settings › Models): full-canvas adaptive workspace.
 *    Step 1: full-width searchable preset gallery.
 *    Step 2A (before test): centered focused credential card.
 *    Step 2B (after test / editing): full-bleed split workspace (left sticky
 *    connection pane + right full-height model directory).
 *  - Without `page` (e.g. onboarding modal): compact modal flow. */
export function AddProviderDialog({
  onClose,
  existing,
  edit,
  page,
}: {
  onClose: (savedId?: string) => void;
  existing: string[];
  edit?: UserProvider;
  page?: boolean;
}) {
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
  const [showKey, setShowKey] = useState(false);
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

  // once, on open: the presets, and a test of the provider being edited
  const init = useEffectEvent(() => {
    API.providers()
      .then((r) => {
        setPresets(r.presets ?? []);
        if (edit?.preset) setPre(r.presets?.find((p) => p.id === edit.preset) ?? null);
      })
      .catch((e: unknown) => {
        setPresets([]);
        setLoadErr(errStatus(e) === 404 ? t("ap.oldDaemon") : t("ap.loadFailed", { error: errMsg(e) }));
      });
    if (edit) void runTest();
  });
  useEffect(() => {
    init();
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
  const [cat, setCat] = useState<"all" | Group>("all");
  const groups = (["local", "intl", "cn", "platform"] as Group[]).map((g) => ({ g, items: list.filter((p) => groupOf(p) === g) }));
  const locals = list.filter((p) => groupOf(p) === "local");
  const vendors = list.filter((p) => groupOf(p) === "intl" || groupOf(p) === "cn");
  const platforms = list.filter((p) => groupOf(p) === "platform");
  const showCustom = !q.trim() || t("ap.custom").toLowerCase().includes(q.trim().toLowerCase()) || !list.length;

  // Esc: clear search first, then from the key step back to the list, then close
  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      if (e.key !== "Escape" || isComposing(e) || e.defaultPrevented) return;
      e.preventDefault();
      if (step === "pick" && q.trim()) setQ("");
      else if (step === "key" && !edit) setStep("pick");
      else onClose();
    };
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, [step, edit, onClose, q]);

  const choose = (p: ProviderPreset | null) => {
    setPre(p);
    setCustom(!p);
    setId(p?.id ?? "");
    setName(p ? pName(p) : "");
    setBaseURL(p?.baseURL ?? "");
    setApi(p?.api ?? "openai");
    setIcon(p?.icon ?? "");
    setKey("");
    setShowKey(false);
    setTest(null);
    setExtra([]);
    setPicked(new Set());
    setKinds({});
    setStep("key");
  };

  const detected = useMemo(() => autoIcon(baseURL, name, test?.models?.map((m) => m.id) ?? []), [baseURL, name, test]);
  const effIcon = icon || detected;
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
    if (busy !== "") return;
    setBusy("test");
    setTest(null);
    try {
      const r = await API.testProvider(input());
      r.models = r.models ?? [];
      setTest(r);
      if (r.ok && !edit) setPicked(new Set(r.models.filter((m) => modelKind(m) === "chat").slice(0, 2).map((m) => m.id)));
    } catch (e) {
      setTest({ ok: false, latencyMs: 0, models: [], error: errMsg(e) });
    } finally {
      setBusy("");
    }
  };

  const add = async () => {
    if (busy !== "") return;
    setBusy("add");
    try {
      const models = chosen;
      const marks: Record<string, ModelKind> = {};
      for (const m of models) if (kindOf(m) !== classifyModelId(m)) marks[m] = kindOf(m);
      const savedId = edit?.id ?? id.trim();
      if (edit) {
        const inp = input();
        await API.updateProvider(edit.id, {
          name: inp.name,
          icon: inp.icon,
          baseURL: inp.baseURL,
          apiKey: key || undefined,
          models,
          kinds: marks,
          responses: custom && api === "openai" && resp !== (edit.responses ?? "") ? resp : undefined,
        });
        toast(t("ap.saved", { name: name || id }));
      } else {
        await API.addProvider({ ...input(), models, kinds: marks });
        toast(t("ap.added", { name: name || id }));
      }
      await resync();
      onClose(savedId);
    } catch (e) {
      toast(t("ap.failed", { error: errMsg(e) }), "error");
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
  const canTest = busy === "" && (!!key || !!edit || keyOptional) && !!id.trim() && !!baseURL.trim();
  const hasModelsPane = !!edit || !!test?.ok || manualMode;
  const protoLabel =
    api === "anthropic"
      ? "Anthropic"
      : api === "gemini"
        ? "Gemini"
        : api === "ollama"
          ? "Ollama"
          : "OpenAI API";

  const [fresh] = useState(() => unseenNew());
  useEffect(() => markNewSeen(), []);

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

  const title = edit ? t("ap.edit", { name: edit.name || edit.id }) : step === "pick" ? t("set.addProvider") : t("ap.connect", { name: name || t("ap.custom") });

  const credentialsForm = (
    <>
      {!showIdent && pre && (
        <div className="ap-who">
          <IconMark icon={pre.icon || pre.id} id={pre.id} label={pName(pre)} size={38} />
          <span className="ap-ct">
            <b>{pName(pre)}</b>
            <span>{pDesc(pre) || pre.baseURL}</span>
          </span>
          {pre.keyURL && (
            <button type="button" className="btn sm ghost ap-getkey" onClick={() => open(pre.keyURL)}>
              {t("ap.getKey")} <ExternalLink size={12} />
            </button>
          )}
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
          {showIdent && pre?.keyURL && (
            <button type="button" className="linkbtn ap-keylink" onClick={() => open(pre.keyURL)}>
              {t("ap.getKey")} <ExternalLink size={12} />
            </button>
          )}
        </span>
        <span className="iwrap fi sm">
          <KeyRound size={14} />
          <input
            ref={keyRef}
            type={showKey ? "text" : "password"}
            autoComplete="off"
            spellCheck={false}
            value={key}
            placeholder={edit ? t("ap.keyKeep", { masked: edit.masked || "••••" }) : keyOptional ? t("ap.keyOptionalPh") : "sk-…"}
            onChange={(e) => {
              setKey(e.target.value);
              if (!edit) setTest(null);
            }}
            onKeyDown={(e) => !isComposing(e) && e.key === "Enter" && busy === "" && canTest && void runTest()}
          />
          {key && (
            <button
              type="button"
              className="ap-eye"
              tabIndex={-1}
              aria-label={showKey ? "Hide key" : "Show key"}
              onClick={() => setShowKey((v) => !v)}
            >
              {showKey ? <EyeOff size={14} /> : <Eye size={14} />}
            </button>
          )}
        </span>
        <span className="small ap-safe-inline">
          <ShieldCheck size={12} />
          <span>{edit ? t("ap.keyKeepNote") : keyOptional ? t("ap.keyOptionalNote") : t("ap.keyNote")}</span>
        </span>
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
            onKeyDown={(e) => !isComposing(e) && e.key === "Enter" && busy === "" && canTest && void runTest()}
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
      {idTaken && <p className="small dngt">{t("ap.idTaken", { id })}</p>}
    </>
  );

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

  // Full-canvas page mode inside Settings › Models
  if (page) {
    const canSave = busy === "" && chosen.length > 0 && (!!test?.ok || manualMode);
    return (
      <div className="apage" role="region" aria-label={title}>
        <div className="apage-bar">
          <button className="btn ghost sm" type="button" onClick={() => (step === "key" && !edit ? setStep("pick") : onClose())}>
            <ChevronLeft size={14} />
            {step === "key" && !edit ? t("ap.allProviders") : t("set.models")}
          </button>
          <span className="apage-sep" aria-hidden />
          {step === "key" && (
            <IconMark icon={custom || edit ? effIcon : (pre?.icon || pre?.id || "custom")} id={id || pre?.id || "custom"} label={name || id || "?"} size={20} />
          )}
          <b className="apage-t">{title}</b>
          {step === "key" && <span className="apage-badge">{keyOptional ? t("kind.local") : protoLabel}</span>}

          {step === "pick" ? (
            <label className="search apage-q">
              <Search size={14} />
              <input autoFocus value={q} placeholder={t("ap.search")} aria-label={t("ap.search")} onChange={(e) => setQ(e.target.value)} />
            </label>
          ) : (
            <div className="apage-acts">
              {test?.ok && (
                <span className="apage-stat ok">
                  <Check size={13} /> {t("ap.connected", { ms: test.latencyMs, n: test.models.length })}
                </span>
              )}
              {manualMode && (
                <span className="apage-stat warn">
                  <AlertTriangle size={13} /> {test?.manualModels ? t("ap.noList") : t("ap.listFailed")}
                </span>
              )}
              {hasModelsPane && (
                <button className="btn sm pri" type="button" disabled={!canSave} onClick={() => void add()}>
                  {busy === "add" ? <Loader2 size={13} className="spin" /> : null}
                  {edit ? t("ap.save", { n: chosen.length }) : t("ap.add", { n: chosen.length })}
                </button>
              )}
            </div>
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
                  <button type="button" className="ap-card ap-card-custom" disabled={!!loadErr} onClick={() => choose(null)}>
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
        ) : !hasModelsPane ? (
          /* Stage 2A: centered focused credential card before models are loaded */
          <div className="apage-body apage-focus">
            <div className="ap-focus-card">
              {credentialsForm}
              <div className="ap-focus-foot">
                <button className="btn" type="button" onClick={() => setStep("pick")}>
                  {t("ap.back")}
                </button>
                <button className="btn pri" type="button" disabled={!canTest} onClick={() => void runTest()}>
                  {busy === "test" ? <Loader2 size={14} className="spin" /> : null}
                  {t("ap.test")}
                </button>
              </div>
            </div>
          </div>
        ) : (
          /* Stage 2B: full-bleed split workspace (left config + right full-height model catalog) */
          <div className="apage-split">
            <div className="aps-left">
              <div className="aps-form">
                {credentialsForm}
                <div className="aps-retest">
                  <button className="btn sm" type="button" disabled={!canTest} onClick={() => void runTest()}>
                    {busy === "test" ? <Loader2 size={13} className="spin" /> : <RefreshCw size={13} />}
                    {edit ? t("ap.refetch") : t("ap.test")}
                  </button>
                  {manualMode && test?.error && <span className="small mono ap-err">{test.error}</span>}
                </div>
              </div>
            </div>

            <div className="aps-right">
              {edit && busy === "test" && !test ? (
                <div className="aps-loading small muted">
                  <Loader2 size={16} className="spin" /> {t("ap.refetching")}
                </div>
              ) : (
                <ModelChecklist
                  full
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
              )}
            </div>
          </div>
        )}
      </div>
    );
  }

  // Modal fallback (e.g. onboarding connect dialog from App.tsx)
  const modalKeyBody = (
    <>
      {credentialsForm}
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
          <button className="btn pri" type="button" disabled={!canTest} onClick={() => void runTest()}>
            {busy === "test" ? <Loader2 size={14} className="spin" /> : null}
            {t("ap.test")}
          </button>
        )}
      </div>
    </>
  );

  return (
    <>
      <Dialog onClose={() => onClose()} scrim="overlay" className="addprov" label={title}>
        <div className="mhd">
          <h3>{title}</h3>
          <button className="ix" type="button" aria-label={t("common.close")} onClick={() => onClose()}>
            <X size={14} />
          </button>
        </div>
        <div className="mbd">{step === "pick" ? pickBody : modalKeyBody}</div>
      </Dialog>
    </>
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
    /* storage unavailable */
  }
}

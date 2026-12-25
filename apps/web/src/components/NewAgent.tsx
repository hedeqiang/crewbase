import { reducedMotion } from "../lib/motion";
import "../styles/08g-new-agent.css";
import { Fragment, useEffect, useEffectEvent, useLayoutEffect, useMemo, useRef, useState } from "react";
import { leaveTo } from "../router";
import { Check, ChevronDown, Clock, ArrowLeft, Folder, FolderOpen, RefreshCw, Search, Shield } from "lucide-react";
import { API, DEFAULT_TEAM, desktop, refString, teamOf, type ModelRef } from "../api";
import { isComposing } from "../ime";
import { ImportRoleDialog } from "./ImportRole";
import { t, type Key } from "../i18n";
import { allModels, effortLabel, findModel, quotaWarning, localAgentLabel, modeLabel, modelMeta, providerName, sameRef, shortModel } from "../format";
import { getState, openSession, refreshAgents, refreshSessions, setState, toast, useFolders, useStore, currentTeam, teamMode, refreshSchedules } from "../store";
import { LookAvatar } from "./Avatar";
import { AvatarEditor, RandomLookButton } from "./AvatarEditor";
import { Popover, useMenu } from "./Popover";
import { ProviderMark } from "./ProviderMark";
import { effortsFor } from "./ModelPicker";
import { emptyDraft, usePreferredModel, type Draft, type SetupTarget } from "./agentDraft";
import { DirBrowser } from "./conversation/composerParts";
import { dirName, recentDirs, rememberDir, shortPath } from "./conversation/util";
import { errMsg } from "../lib/errors";

export { emptyDraft, usePreferredModel, type Draft };

import { assignLooks, randomCharacter, type CharacterLook } from "../lib/avatarLooks";
import { FEATURED, TEMPLATES, describeTemplate, starterFor, templatePlan, installPlan, type TemplateCat, type AgentTemplate, type TemplatePlan } from "../lib/agentTemplates";
import { TemplateDetails, TemplateMarket } from "./TemplateMarket";
import { connectorsFor, useConnectors } from "./AgentConnectors";
export { TEMPLATES, TEMPLATE_CATS, type TemplateCat, type TemplateKey } from "../lib/agentTemplates";

export function newTemplateLooks() {
  const keys = TEMPLATES.map((x) => x.key);
  return assignLooks([...FEATURED, ...keys.filter((key) => !FEATURED.includes(key))], Object.values(getState().agents));
}

export function templateDraft(x: AgentTemplate & CharacterLook): Draft {
  const recipe = describeTemplate(x, t);
  return {
    ...emptyDraft(x), name: recipe.name, role: recipe.role, desc: recipe.instructions, editing: true,
    starter: starterFor(recipe, currentTeam() ?? DEFAULT_TEAM),
  };
}

/** Three templates of an area ("" = all) starting at page*3, wrapping around. */
export function templatePage(page: number, cat: TemplateCat | "" = "") {
  const list = cat ? TEMPLATES.filter((x) => x.cat === cat) : TEMPLATES;
  const n = list.length;
  if (n <= 3) return list;
  const start = ((page * 3) % n + n) % n;
  return [0, 1, 2].map((i) => list[(start + i) % n]);
}

/** "Shuffle" control: 换一批 with a page counter. */
export function ShuffleButton({ page, onNext, cat = "" }: { page: number; onNext: () => void; cat?: TemplateCat | "" }) {
  const pages = Math.ceil((cat ? TEMPLATES.filter((x) => x.cat === cat) : TEMPLATES).length / 3);
  if (pages <= 1) return null;
  return (
    <button className="btn ghost sm shuffle" type="button" onClick={onNext} title={t("na.shuffle")}>
      <RefreshCw size={13} />
      {t("na.shuffle")}
      <span className="muted">
        {(((page % pages) + pages) % pages) + 1}/{pages}
      </span>
    </button>
  );
}

/** The model a new agent starts on: the first of Settings › 路由与切换's
 *  order that is connected, else a strong one, else the first listed. */
export function NewAgent({ draft: f, setDraft }: { draft: Draft; setDraft: (d: Draft) => void }) {
  const models = useStore((s) => s.models);
  const [err, setErr] = useState(false);
  const [busy, setBusy] = useState(false);
  const nameRef = useRef<HTMLInputElement>(null);
  const lookM = useMenu();
  const modelM = useMenu();
  const [mq, setMq] = useState("");
  const folderM = useMenu();
  const [newFolder, setNewFolder] = useState("");
  const [looks] = useState(newTemplateLooks);
  const [browsing, setBrowsing] = useState(!f.editing);
  const [query, setQuery] = useState("");
  const [cat, setCat] = useState<TemplateCat | "">("");
  const gallery = useRef<HTMLDivElement>(null);
  const scroll = useRef(0);
  useLayoutEffect(() => {
    if (browsing && gallery.current) gallery.current.scrollTop = scroll.current;
  }, [browsing]);
  const team = useStore((s) => s.team);
  const selected = TEMPLATES.find((x) => x.key === f.starter?.key);
  const recipe = selected && describeTemplate(selected, t);
  // Never transfer connector grants or a scheduled run between teams.
  const choice = f.starter?.team === team ? f.starter : recipe && starterFor(recipe, team);
  const partial = f.pending;
  const edit = () => {
    scroll.current = gallery.current?.scrollTop ?? 0;
    setBrowsing(false);
  };
  const pick = (x?: AgentTemplate & CharacterLook) => {
    setErr(false);
    const { folder, model, effort, localAgent, sharedWorkspace } = f;
    const draft = x ? templateDraft(x) : emptyDraft(randomCharacter(f));
    setDraft({ ...draft, folder, model, effort, localAgent, sharedWorkspace, editing: true, mode: teamMode(f.mode) });
    edit();
  };
  const modeM = useMenu();
  const all = useMemo(() => allModels(models), [models]);
  // grouped by provider (the same model through two gateways is told apart
  // by its group), filtered by the search
  const shownModels = useMemo(() => {
    const q = mq.trim().toLowerCase();
    return all
      .filter((m) => !q || [m.info.id, m.info.name, m.provider.id, providerName(m.provider.id)].some((x) => x?.toLowerCase().includes(q)))
      .sort((a, b) => all.findIndex((x) => x.provider.id === a.provider.id) - all.findIndex((x) => x.provider.id === b.provider.id));
  }, [all, mq]);
  const folders = useFolders();
  // the team on screen may start its agents read-only (teams load after
  // the draft was first made)
  const teamDefault = useStore((s) => s.teams.find((x) => x.id === s.team)?.defaultMode);
  // opened from a folder's + : the agent goes into that folder
  const createIn = useStore((s) => s.createIn);
  // (effect events: the draft as it is then, without re-running on every edit)
  const intoFolder = useEffectEvent((folder: string) => {
    setDraft({ ...f, folder });
    setState({ createIn: "" });
  });
  useEffect(() => {
    if (createIn) intoFolder(createIn);
  }, [createIn]);
  const askByDefault = useEffectEvent(() => {
    if (f.mode === "sandbox") setDraft({ ...f, mode: "ask" });
  });
  useEffect(() => {
    if (teamDefault === "ask" || teamDefault === "read-only") askByDefault();
  }, [teamDefault]);
  // Default: the same preference the daemon uses for new agents (a strong
  // model from what is available), not simply the first listed.
  const defaultOrder = useStore((s) => s.profile.defaultModels);
  const preferred = usePreferredModel();
  const primary = f.model ?? preferred;
  const primaryLevels = effortsFor(primary ? findModel(models, primary) : undefined);
  // Fallbacks follow the default order (Settings › 路由与切换), not the next
  // model in the list (which could be a far more expensive one).
  const backups = useMemo(() => {
    const out: ModelRef[] = [];
    for (const r of defaultOrder ?? []) {
      const base = r.split("@")[0];
      const hit = all.find((m) => refString({ ...m.ref, effort: undefined }) === base);
      if (hit && !(primary && sameRef(hit.ref, primary)) && !out.some((x) => sameRef(x, hit.ref))) out.push(hit.ref);
    }
    return out.slice(0, 2);
  }, [all, defaultOrder, primary]);
  const backup = backups[0] ?? null;
  const set = (p: Partial<Draft>) => setDraft({ ...f, ...p });
  const manage = useStore((s) => s.tier === "desktop");
  const isOwner = useStore((s) => !s.me || s.me.role === "owner");
  const localAgents = useStore((s) => s.localAgents);
  const availLocal = useMemo(
    () => (manage && isOwner ? localAgents.filter((la) => la.installed && la.enabled) : []),
    [localAgents, manage, isOwner],
  );
  const shownLocal = useMemo(() => {
    const q = mq.trim().toLowerCase();
    return availLocal.filter((la) => !q || [la.id, la.name, la.binary].some((x) => x?.toLowerCase().includes(q)));
  }, [availLocal, mq]);
  const effectiveLocal = f.localAgent || (!primary ? availLocal[0]?.id ?? "" : "");
  const desktopSetup = manage && !effectiveLocal;
  const setup = !desktopSetup ? "inline" : f.sharedWorkspace.trim() ? "shared" : "private";
  const allConnectors = useConnectors(!!recipe && !browsing && desktopSetup);
  const connectors = allConnectors && connectorsFor(allConnectors, { team, id: "" });
  const invalidTime = desktopSetup && choice?.run && !/^([01]\d|2[0-3]):[0-5]\d$/.test(choice.time);
  const liveModel: ModelRef | null = effectiveLocal ? { provider: "local", model: effectiveLocal } : primary;
  const wsM = useMenu();
  const [wsBrowse, setWsBrowse] = useState(false);
  const [wsTyped, setWsTyped] = useState("");
  const [importing, setImporting] = useState(false);
  const modelRefs = () => {
    const refs: string[] = [];
    if (primary) refs.push(refString({ ...primary, effort: f.effort || undefined }));
    for (const b of backups) refs.push(refString(b));
    return refs;
  };

  const finish = async (session: string) => {
    setDraft(emptyDraft());
    await Promise.allSettled([refreshAgents(), refreshSessions()]);
    openSession(session);
  };
  const configure = async ({ id, session, workspace, team: targetTeam }: SetupTarget, plan: TemplatePlan, retry = false) => {
    try {
      if (retry) {
        // A resumed draft must not install skills into a different workspace.
        const current = await API.agent(id);
        if (current.session !== session || current.workspace !== workspace || teamOf(current) !== (targetTeam || DEFAULT_TEAM)) {
          throw new Error(t("tm.changed"));
        }
      }
      await installPlan(API, id, plan, retry);
      if (plan.routine) refreshSchedules();
      return true;
    } catch (error) {
      const target = { id, session, workspace, team: targetTeam };
      setDraft({ ...emptyDraft(), pending: { target, plan, error: errMsg(error) } });
      await Promise.allSettled([refreshAgents(), refreshSessions()]);
      return false;
    }
  };
  const retry = async () => {
    if (!partial || busy) return;
    setBusy(true);
    try {
      if (await configure(partial.target, partial.plan, true)) await finish(partial.target.session);
    } finally {
      setBusy(false);
    }
  };

  const create = async () => {
    if (busy || invalidTime || partial) return;
    const name = f.name.trim();
    if (!name) {
      // said once, at the field (no toast on top of it)
      setErr(true);
      nameRef.current?.scrollIntoView({ block: "center", behavior: reducedMotion() ? "instant" : "smooth" });
      nameRef.current?.focus({ preventScroll: true });
      return;
    }
    setBusy(true);
    try {
      const refs = effectiveLocal ? [] : modelRefs();
      const plan = recipe && choice && templatePlan(recipe, choice, setup, f.desc, t);
      const allowed = desktopSetup ? choice?.connectors.filter((name) => connectors?.some((c) => c.name === name)) : [];
      const a = await API.createAgent({
        name,
        role: f.role.trim() || undefined,
        instructions: (plan?.instructions ?? f.desc.trim()) || undefined,
        mode: f.mode,
        color: f.color,
        shape: f.shape,
        face: f.face,
        avatar: f.avatar || undefined,
        vendor: (f.avatar && f.vendor) || undefined,
        folder: f.folder.trim() || undefined,
        sharedWorkspace: f.sharedWorkspace.trim() || undefined,
        team: currentTeam(),
        localAgent: effectiveLocal || undefined,
        modelRefs: refs.length ? refs : undefined,
        template: recipe?.key,
        ...(recipe && { connectors: allowed ?? [] }),
        greet: !effectiveLocal,
      });
      if (f.sharedWorkspace.trim() && (a.projectRoot || a.workspace)) rememberDir(a.projectRoot || a.workspace);
      if (plan && !await configure(a, plan)) return;
      toast(t("na.created", { name }));
      await finish(a.session);
    } catch (e) {
      toast(t("na.failed", { error: errMsg(e) }), "error");
    } finally {
      setBusy(false);
    }
  };

  return (
    <section className="main">
      {browsing && !partial && (
        <div className="na tm-scroll" ref={gallery}>
          <TemplateMarket looks={looks} pick={pick} query={query} setQuery={setQuery} cat={cat} setCat={setCat}
            importFile={manage ? () => setImporting(true) : undefined} resume={f.editing ? edit : undefined} />
        </div>
      )}
      {partial && (
        <div className="na tm-scroll">
          <div className="na-card tm-partial" role="alert">
            <h2>{t("tm.partial")}</h2>
            <p>{partial.error}</p>
            <div className="tm-actions">
              <button className="btn" disabled={busy} onClick={() => void finish(partial.target.session)}>{t("tm.open")}</button>
              <button className="btn pri" disabled={busy} onClick={retry}>{t("tm.retry")}</button>
            </div>
          </div>
        </div>
      )}
      {!browsing && !partial && (
        <div className="na tm-scroll">
          <fieldset className="tm-editor" disabled={busy}>
            <div className="tm-head">
              <button type="button" className="tm-back" onClick={() => setBrowsing(true)}><ArrowLeft size={16} />{t("tm.back")}</button>
              <div className="tm-actions">
                <button className="btn" type="button" onClick={() => leaveTo("chat")}>{t("common.cancel")}</button>
                <button className="btn pri" type="button" disabled={busy || invalidTime} onClick={create}>
                  {busy ? t("na.creating") : t("na.create")}
                </button>
              </div>
            </div>
            <div className={"na-grid" + (recipe ? "" : " tm-blank")}>
              {recipe && choice && (
                <TemplateDetails x={recipe} avatar={f} model={liveModel} choice={choice} update={(patch) => set({ starter: { ...choice, ...patch } })}
                  desktop={desktopSetup} local={!!effectiveLocal} inline={setup !== "private"} connectors={connectors} />
              )}
              <div className="na-main">
                <h2>{t(recipe ? "tm.edit" : "tm.custom")}</h2>
                {!recipe && <p>{t("tm.blankDescription")}</p>}
                {/* who it is first: the avatar (click to change its look) beside
                    its name and role; the look picker comes up only when asked */}
                <div className="na-card na-who">
                  <div className="na-avwrap">
                    <button
                      type="button"
                      className="na-heroav"
                      ref={lookM.ref}
                      title={t("na.changeLook")}
                      aria-label={t("na.changeLook")}
                      aria-haspopup="dialog"
                      aria-expanded={lookM.open}
                      onClick={lookM.toggle}
                    >
                      <LookAvatar key={f.color + f.shape + f.face + f.avatar + f.vendor} look={f} model={liveModel} size={64} name={f.name} />
                    </button>
                    <RandomLookButton look={f} onChange={set} compact />
                  </div>
                  <div className="na-two">
                    <div>
                      <label className="fl" htmlFor="naName">
                        {t("na.name")} <i>*</i>
                      </label>
                      <input
                        ref={nameRef}
                        id="naName"
                        autoFocus={!recipe}
                        className={"fi" + (err ? " bad" : "")}
                        value={f.name}
                        maxLength={24}
                        autoComplete="off"
                        placeholder={t("na.namePh")}
                        onChange={(e) => {
                          set({ name: e.target.value });
                          if (e.target.value.trim()) setErr(false);
                        }}
                        onKeyDown={(e) => !isComposing(e) && e.key === "Enter" && create()}
                      />
                      {err && !f.name.trim() && <div className="ferr">{t("na.needName")}</div>}
                    </div>
                    <div>
                      <label className="fl" htmlFor="naRole">
                        {t("na.role")}
                      </label>
                      <input id="naRole" className="fi" value={f.role} maxLength={16} placeholder={t("na.rolePh")} onChange={(e) => set({ role: e.target.value })} />
                    </div>
                  </div>
                </div>
                <Popover anchor={lookM.anchor} open={lookM.open} onClose={lookM.close} width={360} className="na-lookpop">
                  <AvatarEditor look={f} name={f.name} live={liveModel} onChange={set} />
                </Popover>

                <div className="na-card tm-instructions">
                  <label className="fl" htmlFor="naInstructions">{t("tm.instructions")}</label>
                  <textarea className="fi" id="naInstructions" rows={recipe ? 8 : 5} value={f.desc}
                    placeholder={t("tm.placeholder")} onChange={(e) => set({ desc: e.target.value })} />
                </div>
                <div className="na-card rows">
                  <button type="button" className="rowsel" ref={modelM.ref} onClick={modelM.toggle} aria-haspopup="menu">
                    <span>{t("na.model")}</span>
                    <span className="v">
                      {effectiveLocal ? (
                        <>
                          <ProviderMark provider="local" model={effectiveLocal} />
                          {localAgentLabel(effectiveLocal)}
                          <i>· {t("la.badge")}</i>
                        </>
                      ) : primary ? (
                        <>
                          <ProviderMark provider={primary.provider} model={primary.model} />
                          {shortModel(models, primary)}
                          <i>· {effortLabel(f.effort) || t("effort.default")}</i>
                        </>
                      ) : (
                        <i>{t("na.modelNone")}</i>
                      )}
                      <ChevronDown size={14} />
                    </span>
                  </button>
                  {!effectiveLocal && (
                    <div className="rowhint">
                      {backup ? (
                        <>
                          <ProviderMark provider={backup.provider} model={backup.model} size={12} />
                          <span className="ml">{t("na.backup", { model: backups.map((b) => shortModel(models, b)).join(" → ") })}</span>
                        </>
                      ) : (
                        t(primary ? "na.noBackup" : "na.needsModel")
                      )}
                    </div>
                  )}
                  <button type="button" className="rowsel" ref={modeM.ref} onClick={modeM.toggle} aria-haspopup="menu">
                    <span>{t("na.mode")}</span>
                    <span className="v">
                      <Shield size={15} />
                      {modeLabel(f.mode)}
                      <ChevronDown size={14} />
                    </span>
                  </button>
                  {manage && (
                    <button type="button" className="rowsel" ref={wsM.ref} onClick={() => { setWsBrowse(false); wsM.toggle(); }} aria-haspopup="menu">
                      <span>{t("na.workspace")}</span>
                      <span className="v" title={f.sharedWorkspace || undefined}>
                        <FolderOpen size={15} />
                        {f.sharedWorkspace.trim() ? dirName(f.sharedWorkspace.trim(), true) : <i>{t("dir.default")}</i>}
                        <ChevronDown size={14} />
                      </span>
                    </button>
                  )}
                  <button type="button" className="rowsel" ref={folderM.ref} onClick={folderM.toggle} aria-haspopup="menu">
                    <span>{t("na.folder")}</span>
                    <span className="v">
                      <Folder size={15} />
                      {f.folder.trim() || <i>{t("na.noFolder")}</i>}
                      <ChevronDown size={14} />
                    </span>
                  </button>
                </div>

              </div>
            </div>
          </fieldset>
        </div>
      )}
      <Popover
        anchor={wsM.anchor}
        open={wsM.open}
        onClose={() => {
          wsM.close();
          setWsBrowse(false);
        }}
        width={300}
      >
        {wsBrowse ? (
          <DirBrowser
            start={f.sharedWorkspace || ""}
            busy={busy}
            onPick={(dir) => {
              set({ sharedWorkspace: dir });
              setWsBrowse(false);
              wsM.close();
            }}
            onBack={() => setWsBrowse(false)}
          />
        ) : (
          <>
            <div className="mlbl">{t("na.workspace")}</div>
            <button
              className="mi"
              type="button"
              onClick={() => {
                set({ sharedWorkspace: "" });
                wsM.close();
              }}
            >
              <Folder size={15} />
              <span className="g">{t("dir.default")}</span>
              <span className="ck">{!f.sharedWorkspace.trim() && <Check size={14} />}</span>
            </button>
            {recentDirs().map((r) => (
              <button
                key={r}
                className="mi"
                type="button"
                onClick={() => {
                  set({ sharedWorkspace: r });
                  wsM.close();
                }}
              >
                <Clock size={15} />
                <span className="g">
                  {dirName(r, true)}
                  <span className="mono">{shortPath(r)}</span>
                </span>
                <span className="ck">{f.sharedWorkspace.trim() === r && <Check size={14} />}</span>
              </button>
            ))}
            <hr />
            <button
              className="mi"
              type="button"
              onClick={async () => {
                const d = desktop();
                if (!d?.pickFolder) return setWsBrowse(true);
                const dir = await d.pickFolder(f.sharedWorkspace || undefined).catch(() => "");
                if (dir) {
                  set({ sharedWorkspace: dir });
                  wsM.close();
                }
              }}
            >
              <FolderOpen size={15} />
              <span className="g">{t("dir.pick")}</span>
            </button>
            <form
              className="dirtype"
              onKeyDown={(e) => {
                if (isComposing(e) && e.key === "Enter") e.preventDefault();
              }}
              onSubmit={(e) => {
                e.preventDefault();
                const v = wsTyped.trim();
                if (v) {
                  set({ sharedWorkspace: v });
                  setWsTyped("");
                  wsM.close();
                }
              }}
            >
              <input className="fi sm mono" value={wsTyped} spellCheck={false} autoComplete="off" onChange={(e) => setWsTyped(e.target.value)} placeholder={t("dir.pathPh")} />
              <button className="btn sm" type="submit" disabled={!wsTyped.trim()}>
                {t("dir.useShort")}
              </button>
            </form>
            <p className="small" style={{ margin: "4px 9px 6px" }}>
              {t("dir.note")}
            </p>
          </>
        )}
      </Popover>
      <Popover anchor={folderM.anchor} open={folderM.open} onClose={folderM.close} width={260}>
        <div className="mlbl">{t("na.folder")}</div>
        <button
          className="mi"
          type="button"
          onClick={() => {
            set({ folder: "" });
            folderM.close();
          }}
        >
          <span className="g">{t("na.noFolder")}</span>
          <span className="ck">{!f.folder.trim() && <Check size={14} />}</span>
        </button>
        {folders.map((x) => (
          <button
            key={x}
            className="mi"
            type="button"
            onClick={() => {
              set({ folder: x });
              folderM.close();
            }}
          >
            <Folder size={15} />
            <span className="g">{x}</span>
            <span className="ck">{f.folder.trim() === x && <Check size={14} />}</span>
          </button>
        ))}
        <hr />
        <form
          className="dirtype"
          onKeyDown={(e) => {
            if (isComposing(e) && e.key === "Enter") e.preventDefault();
          }}
          onSubmit={(e) => {
            e.preventDefault();
            const v = newFolder.trim();
            if (v) {
              set({ folder: v });
              setNewFolder("");
              folderM.close();
            }
          }}
        >
          <input className="fi" value={newFolder} maxLength={40} onChange={(e) => setNewFolder(e.target.value)} placeholder={t("na.newFolderPh")} />
          <button className="btn sm" type="submit" disabled={!newFolder.trim()}>
            {t("common.add")}
          </button>
        </form>
      </Popover>
      {importing && (
        <ImportRoleDialog
          onClose={() => setImporting(false)}
          options={{ mode: f.mode, color: f.color, shape: f.shape, folder: f.folder.trim() || undefined, modelRefs: modelRefs() }}
        />
      )}

      <Popover
        anchor={modelM.anchor}
        open={modelM.open}
        onClose={() => {
          modelM.close();
          setMq("");
        }}
        width={340}
      >
        <div className="mlbl">{t("na.model")}</div>
        {all.length + availLocal.length > 8 && (
          <label className="flsearch">
            <Search size={13} />
            <input autoFocus data-autofocus value={mq} onChange={(e) => setMq(e.target.value)} placeholder={t("comp.modelSearch")} aria-label={t("comp.modelSearch")} />
          </label>
        )}
        {shownLocal.length > 0 && <div className="mlbl">{t("la.group")}</div>}
        {shownLocal.map((la) => (
          <button
            key={`local/${la.id}`}
            className="mi"
            type="button"
            onClick={() => {
              set({
                localAgent: la.id,
                ...(!recipe && !f.avatar ? { avatar: "vendor", vendor: "" } : {}),
              });
              modelM.close();
            }}
          >
            <ProviderMark provider="local" model={la.id} size={16} />
            <span className="g">
              <span className="mp-h">
                <span className="mp-n">{la.name}</span>
                <span className="pill sm blue">{t("la.badge")}</span>
              </span>
              <span>{la.binary}</span>
            </span>
            <span className="ck">{effectiveLocal === la.id && <Check size={14} />}</span>
          </button>
        ))}
        {all.length === 0 && availLocal.length === 0 && <p className="small" style={{ margin: "4px 9px 8px" }}>{t("na.modelNone")}</p>}
        {shownModels.map((m, i) => {
          const warning = quotaWarning(models, m.ref);
          return (
          <Fragment key={refString(m.ref)}>
          {(i === 0 || shownModels[i - 1].provider.id !== m.provider.id) && <div className="mlbl">{providerName(m.provider.id)}</div>}
          <button
            className={"mi" + (warning ? " ex" : "")}
            type="button"
            title={warning?.title}
            onClick={() => {
              set({ localAgent: "", model: m.ref });
              modelM.close();
            }}
          >
            <ProviderMark provider={m.ref.provider} model={m.ref.model} size={16} />
            <span className="g">
              <span className="mp-h">
                <span className="mp-n">{m.info.name || m.info.id}</span>
                {warning && <span className="pill sm amber">{warning.label}</span>}
              </span>
              <span>
                {t(`kind.${m.provider.kind}` as Key)}
                {modelMeta(m.info) ? ` · ${modelMeta(m.info)}` : ""}
                {warning?.reset ? ` · ${warning.reset}` : ""}
              </span>
            </span>
            <span className="ck">{!effectiveLocal && sameRef(primary, m.ref) && <Check size={14} />}</span>
          </button>
          </Fragment>
          );
        })}
        {mq && shownModels.length === 0 && shownLocal.length === 0 && <p className="small" style={{ margin: "4px 9px 8px" }}>{t("list.noMatch")}</p>}
        {!effectiveLocal && primaryLevels.length > 0 && (
          <>
        <hr />
        <div className="mlbl">{t("comp.effort")}</div>
        <div className="seg">
          {primaryLevels.map((e) => (
            <button key={e} type="button" aria-pressed={(f.effort || "") === e} onClick={() => set({ effort: e })}>
              {e ? effortLabel(e) : t("effort.default")}
            </button>
          ))}
        </div>
          </>
        )}
      </Popover>
      <Popover anchor={modeM.anchor} open={modeM.open} onClose={modeM.close} width={320}>
        <div className="mlbl">{t("na.mode")}</div>
        {(["sandbox", "ask"] as const).map((m) => (
          <button
            key={m}
            className="mi"
            type="button"
            onClick={() => {
              set({ mode: m });
              modeM.close();
            }}
          >
            <Shield size={16} />
            <span className="g">
              {modeLabel(m)}
              <span>{t(`mode.${m}.desc` as Key)}</span>
            </span>
            <span className="ck">{f.mode === m && <Check size={14} />}</span>
          </button>
        ))}
        <p className="small" style={{ margin: "4px 9px 6px" }}>
          {t("na.modeNote")}
        </p>
      </Popover>
    </section>
  );
}

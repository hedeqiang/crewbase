import "../styles/08g-new-agent.css";
import { Fragment, useEffect, useEffectEvent, useMemo, useRef, useState } from "react";
import { leaveTo } from "../router";
import { Check, ChevronDown, Clock, Dices, FileUp, Folder, FolderOpen, Plus, RefreshCw, Search, Shield } from "lucide-react";
import { API, desktop, refString, type ModelRef } from "../api";
import { isComposing } from "../ime";
import { ImportRoleDialog } from "./ImportRole";
import { t, type Key } from "../i18n";
import { allModels, effortLabel, exhaustedHint, exhaustedLabel, findModel, isExhausted, modeLabel, modelMeta, providerName, sameRef, shortModel } from "../format";
import { openSession, refreshAgents, refreshSessions, setState, toast, useFolders, useStore, currentTeam, teamMode } from "../store";
import { AvatarRaw, COLORS, FACES, LookAvatar, SHAPES } from "./Avatar";
import { AvatarEditor } from "./AvatarEditor";
import { Popover, useMenu } from "./Popover";
import { ProviderMark } from "./ProviderMark";
import { effortsFor } from "./ModelPicker";
import { emptyDraft, usePreferredModel, type Draft } from "./agentDraft";
import { DirBrowser } from "./conversation/composerParts";
import { dirName, recentDirs, rememberDir, shortPath } from "./conversation/util";
import { errMsg } from "../lib/errors";

export { emptyDraft, usePreferredModel, type Draft };

export type TemplateKey =
  | "lead" | "researcher" | "translator" | "weekly" | "review" | "frontend" | "backend" | "tester" | "architect" | "techdocs" | "release" | "uiux" | "designqa" | "uxwriter" | "visual" | "pm" | "userresearch" | "watch" | "data" | "writer" | "social" | "seo" | "community" | "campaign" | "support" | "oncall" | "sre" | "cicd" | "security" | "incident" | "cost";

export type TemplateCat = "general" | "dev" | "design" | "product" | "growth" | "devops";
/** template areas, in the order the picker shows them */
export const TEMPLATE_CATS: TemplateCat[] = ["general", "dev", "design", "product", "growth", "devops"];

/** The template library, grouped by area (开发、设计、产品、运营、运维…);
 *  the welcome page shows three at a time and can shuffle. */
export const TEMPLATES: { key: TemplateKey; cat: TemplateCat; color: string; shape: string; face: string; mode: Draft["mode"]; instr?: boolean }[] = [
  // General
  { key: "lead", cat: "general", color: "#3b32c4", shape: "hex", face: "smile", mode: "sandbox", instr: true },
  { key: "researcher", cat: "general", color: "#6c6cf0", shape: "blob", face: "glasses", mode: "sandbox", instr: true },
  { key: "translator", cat: "general", color: "#1fb5a8", shape: "cloud", face: "dots", mode: "sandbox", instr: true },
  { key: "weekly", cat: "general", color: "#f2b33d", shape: "ticket", face: "eyes", mode: "sandbox", instr: true },
  // Engineering
  { key: "review", cat: "dev", color: "#24b07e", shape: "circle", face: "glasses", mode: "sandbox", instr: true },
  { key: "frontend", cat: "dev", color: "#3987e5", shape: "sq", face: "eyes", mode: "sandbox", instr: true },
  { key: "backend", cat: "dev", color: "#8b7cf6", shape: "oct", face: "visor", mode: "sandbox", instr: true },
  { key: "tester", cat: "dev", color: "#ef8a45", shape: "bean", face: "cyclops", mode: "sandbox", instr: true },
  { key: "architect", cat: "dev", color: "#3a4aa8", shape: "shield", face: "glasses", mode: "sandbox", instr: true },
  { key: "techdocs", cat: "dev", color: "#2db7f5", shape: "ticket", face: "sleepy", mode: "sandbox", instr: true },
  { key: "release", cat: "dev", color: "#5b8def", shape: "star", face: "smile", mode: "sandbox", instr: true },
  // Design
  { key: "uiux", cat: "design", color: "#d651c8", shape: "flower", face: "eyes", mode: "sandbox", instr: true },
  { key: "designqa", cat: "design", color: "#f07aa8", shape: "drop", face: "glasses", mode: "sandbox", instr: true },
  { key: "uxwriter", cat: "design", color: "#b8314f", shape: "pill", face: "smile", mode: "sandbox", instr: true },
  { key: "visual", cat: "design", color: "#ef8a45", shape: "spark", face: "dots", mode: "sandbox", instr: true },
  // Product
  { key: "pm", cat: "product", color: "#6c6cf0", shape: "tri", face: "smile", mode: "sandbox", instr: true },
  { key: "userresearch", cat: "product", color: "#24b07e", shape: "cat", face: "eyes", mode: "sandbox", instr: true },
  { key: "watch", cat: "product", color: "#8b7cf6", shape: "ghost", face: "cyclops", mode: "sandbox", instr: true },
  { key: "data", cat: "product", color: "#2db7f5", shape: "hex", face: "glasses", mode: "sandbox", instr: true },
  // Growth & ops
  { key: "writer", cat: "growth", color: "#d651c8", shape: "bean", face: "sleepy", mode: "sandbox", instr: true },
  { key: "social", cat: "growth", color: "#f07aa8", shape: "star", face: "dots", mode: "sandbox", instr: true },
  { key: "seo", cat: "growth", color: "#8bc34a", shape: "tri", face: "glasses", mode: "sandbox", instr: true },
  { key: "community", cat: "growth", color: "#1fb5a8", shape: "cat", face: "smile", mode: "sandbox", instr: true },
  { key: "campaign", cat: "growth", color: "#f2b33d", shape: "spark", face: "eyes", mode: "sandbox", instr: true },
  { key: "support", cat: "growth", color: "#ef8a45", shape: "cloud", face: "smile", mode: "sandbox", instr: true },
  // DevOps & SRE
  { key: "oncall", cat: "devops", color: "#e5484d", shape: "diamond", face: "cyclops", mode: "sandbox", instr: true },
  { key: "sre", cat: "devops", color: "#3a4aa8", shape: "oct", face: "visor", mode: "sandbox", instr: true },
  { key: "cicd", cat: "devops", color: "#1fb5a8", shape: "sq", face: "visor", mode: "sandbox", instr: true },
  { key: "security", cat: "devops", color: "#b8314f", shape: "shield", face: "sleepy", mode: "sandbox", instr: true },
  { key: "incident", cat: "devops", color: "#e5484d", shape: "ghost", face: "eyes", mode: "sandbox", instr: true },
  { key: "cost", cat: "devops", color: "#24b07e", shape: "circle", face: "dots", mode: "sandbox", instr: true },
];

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
  const [poke, setPoke] = useState(0);
  const folderM = useMenu();
  const [newFolder, setNewFolder] = useState("");
  // which start the form came from ("" = blank, null = edited by hand)
  // a template chosen before this page opened (the welcome page) is the
  // one already in the form: recognise it by its name, colour and shape
  const [picked, setPicked] = useState<string | null>(() => {
    const x = TEMPLATES.find((tp) => tp.color === f.color && tp.shape === f.shape && t(`tpl.${tp.key}.name` as Key) === f.name);
    return x ? x.key : f.name ? null : "";
  });
  const pickTemplate = (x: (typeof TEMPLATES)[number]) => {
    setErr(false);
    setPicked(x.key);
    set({
      name: t(`tpl.${x.key}.name` as Key),
      desc: t(`tpl.${x.key}.${x.instr ? "instr" : "desc"}` as Key),
      role: t(`tpl.${x.key}.role` as Key),
      color: x.color,
      shape: x.shape,
      face: x.face,
      mode: teamMode(x.mode),
    });
    nameRef.current?.focus();
  };
  const pickBlank = () => {
    setPicked("");
    setDraft({ ...emptyDraft(), folder: f.folder, model: f.model, effort: f.effort });
    nameRef.current?.focus();
  };
  const randomLook = () => {
    const other = <T,>(xs: readonly T[], cur: T) => {
      const rest = xs.filter((x) => x !== cur);
      return rest[Math.floor(Math.random() * rest.length)];
    };
    set({ color: other(COLORS, f.color), shape: other(SHAPES, f.shape as (typeof SHAPES)[number]), face: other(FACES, (f.face || "eyes") as (typeof FACES)[number]) });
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

  const create = async () => {
    if (busy) return;
    const name = f.name.trim();
    if (!name) {
      // said once, at the field (no toast on top of it)
      setErr(true);
      nameRef.current?.scrollIntoView({ block: "center", behavior: "smooth" });
      nameRef.current?.focus({ preventScroll: true });
      return;
    }
    setBusy(true);
    try {
      const refs = modelRefs();
      const a = await API.createAgent({
        name,
        role: f.role.trim() || undefined,
        instructions: f.desc.trim() || undefined,
        mode: f.mode,
        color: f.color,
        shape: f.shape,
        face: f.face,
        avatar: f.avatar || undefined,
        vendor: (f.avatar && f.vendor) || undefined,
        folder: f.folder.trim() || undefined,
        sharedWorkspace: f.sharedWorkspace.trim() || undefined,
        team: currentTeam(),
        modelRefs: refs.length ? refs : undefined,
        template: picked || undefined,
        greet: true,
      });
      if (f.sharedWorkspace.trim() && a.workspace) rememberDir(a.workspace);
      toast(t("na.created", { name }));
      setDraft(emptyDraft());
      await Promise.allSettled([refreshAgents(), refreshSessions()]);
      openSession(a.session);
    } catch (e) {
      toast(t("na.failed", { error: errMsg(e) }), "error");
    } finally {
      setBusy(false);
    }
  };

  return (
    <section className="main">
      <div className="na">
        <div className="na-grid">
          {/* left: where to start — blank or a template; picking one fills the form */}
          <aside className="na-side">
            <div className="na-sideh">{t("na.startFrom")}</div>
            <button type="button" className={"tpl" + (picked === "" ? " on" : "")} onClick={() => pickBlank()}>
              <span className="tplblank">
                <Plus size={18} />
              </span>
              <span className="g">
                <b>{t("na.blank")}</b>
                <span>{t("na.blankDesc")}</span>
              </span>
            </button>
            {TEMPLATE_CATS.map((c) => (
              <div className="tplgrp" key={c}>
                <div className="tplcat">{t(`tplcat.${c}` as Key)}</div>
                {TEMPLATES.filter((x) => x.cat === c).map((x) => (
                  <button key={x.key} type="button" className={"tpl" + (picked === x.key ? " on" : "")} onClick={() => pickTemplate(x)}>
                    <AvatarRaw color={x.color} shape={x.shape} face={x.face} size={34} name={t(`tpl.${x.key}.name` as Key)} />
                    <span className="g">
                      <b>{t(`tpl.${x.key}.name` as Key)}</b>
                      <span>{t(`tpl.${x.key}.desc` as Key)}</span>
                    </span>
                  </button>
                ))}
              </div>
            ))}
            <button type="button" className="tpl imp" onClick={() => setImporting(true)}>
              <span className="tplblank">
                <FileUp size={16} />
              </span>
              <span className="g">
                <b>{t("ir.title")}</b>
                <span>{t("ir.entryDesc")}</span>
              </span>
            </button>
          </aside>

          {/* right: the agent */}
          <div className="na-main">
            {/* who it is first: the avatar (click to change its look) beside
                its name and role; the look picker comes up only when asked */}
            <div className="na-card na-who">
              <div className="na-avwrap">
                <button
                  type="button"
                  className="na-heroav"
                  ref={lookM.ref}
                  key={f.color + f.shape + f.avatar + f.vendor + poke}
                  title={t("na.changeLook")}
                  aria-label={t("na.changeLook")}
                  aria-haspopup="dialog"
                  onClick={() => {
                    setPoke((n) => n + 1);
                    lookM.toggle();
                  }}
                >
                  <LookAvatar look={f} model={primary} size={64} name={f.name} />
                </button>
                {f.avatar !== "vendor" && (
                  <button type="button" className="btn sm ghost na-dice" onClick={randomLook} title={t("na.random")} aria-label={t("na.random")}>
                    <Dices size={13} />
                  </button>
                )}
              </div>
              <div className="na-two">
                <div>
                  <label className="fl" htmlFor="naName">
                    {t("na.name")} <i>*</i>
                  </label>
                  <input
                    ref={nameRef}
                    id="naName"
                    autoFocus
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
              <AvatarEditor
                look={f}
                name={f.name}
                live={primary}
                onChange={(p) => set(p as Partial<Draft>)}
                extra={
                  <button type="button" className="btn sm ghost na-dice" onClick={randomLook}>
                    <Dices size={13} />
                    {t("na.random")}
                  </button>
                }
              />
            </Popover>

            <div className="na-card rows">
              <button type="button" className="rowsel" ref={modelM.ref} onClick={modelM.toggle} aria-haspopup="menu">
                <span>{t("na.model")}</span>
                <span className="v">
                  {primary ? (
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

            <div className="na-acts">
              <button className="btn" type="button" onClick={() => leaveTo("chat")}>
                {t("common.cancel")}
              </button>
              <button className="btn pri" type="button" disabled={busy} onClick={create}>
                {busy ? t("na.creating") : t("na.create")}
              </button>
            </div>
          </div>
        </div>
      </div>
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
        {all.length > 8 && (
          <label className="flsearch">
            <Search size={13} />
            <input autoFocus value={mq} onChange={(e) => setMq(e.target.value)} placeholder={t("comp.modelSearch")} aria-label={t("comp.modelSearch")} />
          </label>
        )}
        {all.length === 0 && <p className="small" style={{ margin: "4px 9px 8px" }}>{t("na.modelNone")}</p>}
        {shownModels.map((m, i) => {
          const ex = isExhausted(models, m.ref);
          return (
          <Fragment key={refString(m.ref)}>
          {(i === 0 || shownModels[i - 1].provider.id !== m.provider.id) && <div className="mlbl">{providerName(m.provider.id)}</div>}
          <button
            className={"mi" + (ex ? " ex" : "")}
            type="button"
            title={ex ? `${exhaustedLabel(ex)}${ex.until ? " · " + exhaustedHint(ex) : ""}` : undefined}
            onClick={() => {
              set({ model: m.ref });
              modelM.close();
            }}
          >
            <ProviderMark provider={m.ref.provider} model={m.ref.model} size={16} />
            <span className="g">
              <span className="mp-h">
                <span className="mp-n">{m.info.name || m.info.id}</span>
                {ex && <span className="pill sm amber">{exhaustedLabel(ex)}</span>}
              </span>
              <span>
                {t(`kind.${m.provider.kind}` as Key)}
                {modelMeta(m.info) ? ` · ${modelMeta(m.info)}` : ""}
                {ex?.until ? ` · ${exhaustedHint(ex)}` : ""}
              </span>
            </span>
            <span className="ck">{sameRef(primary, m.ref) && <Check size={14} />}</span>
          </button>
          </Fragment>
          );
        })}
        {mq && shownModels.length === 0 && <p className="small" style={{ margin: "4px 9px 8px" }}>{t("list.noMatch")}</p>}
        {primaryLevels.length > 0 && (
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

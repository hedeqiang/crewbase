import type { CSSProperties } from "react";
import { ArrowRight, BookOpen, Check, ChevronRight, Clock, FileUp, Plus, Search, Sparkles, X } from "lucide-react";
import type { CharacterLook } from "../lib/avatarLooks";
import type { ConnectorInfo, ModelRef } from "../api";
import { t } from "../i18n";
import { describeTemplate, FEATURED, matchesTemplate, TEMPLATE_CATS, TEMPLATES, type Recipe, type Starter, type TemplateCat, type TemplateKey } from "../lib/agentTemplates";
import { openSettings } from "../store";
import { AvatarRaw, LookAvatar, type Look } from "./Avatar";

type Card = Recipe & CharacterLook;

function Stats({ x }: { x: Recipe }) {
  return (
    <span className="tm-stats">
      <span><BookOpen size={14} />{x.skills.length === 1 ? t("tm.skillOne") : t("tm.skillsN", { n: x.skills.length })}</span>
      {x.job && <span><Clock size={14} />{t("tm.job")}</span>}
    </span>
  );
}

// Three small illustrations in the template's own avatar colour.
function Illustration({ x }: { x: Card }) {
  return (
    <span className="tm-art" aria-hidden="true">
      <svg viewBox="0 0 116 94" fill="none" stroke="currentColor" strokeWidth="2.6" strokeLinejoin="round" strokeLinecap="round">
        {x.key === "project" ? (
          <g transform="rotate(13 72 42)">
            <rect x="47" y="12" width="52" height="64" rx="9" />
            {[26, 43, 60].map((y) => <path key={y} d={`M56 ${y}l3 3 6-7M72 ${y}h16`} />)}
          </g>
        ) : x.key === "sls" ? (
          <g transform="rotate(10 72 42)">
            <rect x="34" y="16" width="70" height="53" rx="8" />
            <path d="M35 29h68M43 23h2m5 0h2M51 51h10l6-10 7 17 7-21 6 14h10" />
          </g>
        ) : (
          <g transform="rotate(14 73 44)">
            <path d="M42 36 72 11l30 25v33H42z" />
            <path d="M51 42V23h42v19M60 31h23m-23 7h16M43 37l29 19 29-19M43 68l23-15m35 15L78 53" />
          </g>
        )}
      </svg>
      <AvatarRaw {...look(x)} size={61} />
    </span>
  );
}

function look(x: Card) {
  return { name: x.name, shape: x.shape, face: x.face, color: x.color };
}

function Tile({ x, featured, pick }: { x: Card; featured?: boolean; pick: (x: Card) => void }) {
  return (
    <button type="button" className={"tpl tm-tile" + (featured ? " tm-feature" : "")} style={{ "--ac": x.color } as CSSProperties}
      data-template={x.key} onClick={() => pick(x)}>
      {featured ? <Illustration x={x} /> : <AvatarRaw {...look(x)} size={40} />}
      <span className="tm-meta">
        <span className="tm-category">{x.category}</span>
        <strong>{x.name}</strong>
      </span>
      <span className="tm-summary">{x.summary}</span>
      <Stats x={x} />
      <span className="tm-next"><ArrowRight size={16} /></span>
    </button>
  );
}

export function TemplateMarket({ looks, pick, query, setQuery, cat, setCat, importFile, resume }: {
  looks: Record<TemplateKey, CharacterLook>;
  pick: (x?: Card) => void;
  query: string;
  setQuery: (q: string) => void;
  cat: TemplateCat | "";
  setCat: (c: TemplateCat | "") => void;
  importFile?: () => void;
  resume?: () => void;
}) {
  const recipes = TEMPLATES.map((x) => ({ ...describeTemplate(x, t), ...looks[x.key] }));
  const featured = !query.trim() && !cat;
  const items = recipes.filter((x) => featured ? !FEATURED.includes(x.key) : matchesTemplate(x, query, cat));
  return (
    <div className="tm-market">
      <div className="tm-head">
        <h1>{t("tm.title")}</h1>
        <div className="tm-actions">
          {resume && <button type="button" className="btn" onClick={resume}>{t("tm.draft")}</button>}
          {importFile && <button type="button" className="btn" onClick={importFile}><FileUp size={16} />{t("tm.import")}</button>}
          <button type="button" className="btn pri" onClick={() => pick()}><Plus size={16} />{t("tm.blank")}</button>
        </div>
      </div>
      <div className="tm-search">
        <Search size={18} />
        <input aria-label={t("tm.search")} placeholder={t("tm.search")} value={query} onChange={(e) => setQuery(e.target.value)} />
        {query && <button type="button" className="ib" aria-label={t("tm.clear")} onClick={() => setQuery("")}><X size={16} /></button>}
      </div>
      <div className="tm-filters" role="group" aria-label={t("tm.all")}>
        {(["", ...TEMPLATE_CATS] as const).map((c) => (
          <button key={c} type="button" aria-pressed={c === cat} onClick={() => setCat(c)}>
            {c ? t(`tplcat.${c}`) : t("tplcat.all")}
          </button>
        ))}
      </div>
      {featured && (
        <>
          <h2><Sparkles size={17} />{t("tm.featured")}</h2>
          <div className="tm-grid tm-picks">
            {FEATURED.map((key) => <Tile key={key} x={recipes.find((x) => x.key === key)!} featured pick={pick} />)}
          </div>
        </>
      )}
      <h2 aria-live="polite">
        {query.trim() ? t("tm.results") : cat ? t(`tplcat.${cat}`) : t("tm.more")}
        <span>{items.length}</span>
      </h2>
      {items.length ? (
        <div className="tm-grid">
          {items.map((x) => <Tile key={x.key} x={x} pick={pick} />)}
        </div>
      ) : (
        <div className="tm-empty">
          <Search size={26} />
          <b>{t("tm.noMatch")}</b>
          <button className="btn" onClick={() => { setCat(""); setQuery(""); }}>{t("tm.reset")}</button>
        </div>
      )}
    </div>
  );
}

function toggle(items: string[], value: string) {
  return items.includes(value) ? items.filter((v) => v !== value) : [...items, value];
}

export function TemplateDetails({ x, avatar, model, choice, update, inline, desktop, local, connectors }: {
  x: Recipe;
  avatar: Look;
  model: ModelRef | null;
  choice: Starter;
  update: (patch: Partial<Starter>) => void;
  inline: boolean;
  desktop: boolean;
  local: boolean;
  connectors: ConnectorInfo[] | null;
}) {
  return (
    <aside className="tm-detail" aria-label={t("tm.overview")}>
      <div className="tm-intro" style={{ "--ac": avatar.color } as CSSProperties}>
        <LookAvatar look={avatar} model={model} size={50} name={x.name} />
        <div><span>{x.category}</span><h2>{x.name}</h2></div>
        <p>{x.summary}</p>
      </div>
      <section>
        <h3>{t("tm.first")}</h3>
        <p>{x.first}</p>
        <h3>{t("tm.bounds")}</h3>
        <p>{x.boundary}</p>
      </section>
      <section>
        <h3>{t("tm.skills")}</h3>
        <small>{t(inline ? "tm.inline" : "tm.skillHint")}</small>
        {x.skills.map((skill) => (
          <div key={skill.name} className="tm-flow">
            <input type="checkbox" checked={choice.skills.includes(skill.name)}
              onChange={() => update({ skills: toggle(choice.skills, skill.name) })}
              aria-label={t("tm.skillChoice", { title: skill.title })} />
            <details>
              <summary>{skill.title}<ChevronRight size={15} /></summary>
              <p>{skill.steps}</p>
            </details>
          </div>
        ))}
      </section>
      {x.job && (
        <section>
          <div className="tm-line">
            <h3>{t("tm.job")}</h3>
            {desktop && <button type="button" role="switch" className="tg" aria-checked={choice.run}
              aria-label={t("tm.job")} onClick={() => update({ run: !choice.run })} />}
          </div>
          <p>{x.job}</p>
          {desktop && choice.run && (
            <div className="tm-schedule">
              <select className="fi" aria-label={t("tm.when")} value={choice.frequency}
                onChange={(e) => update({ frequency: e.target.value === "weekly" ? "weekly" : "daily" })}>
                <option value="daily">{t("tm.daily")}</option>
                <option value="weekly">{t("tm.weekly")}</option>
              </select>
              <input className="fi" type="time" required aria-label={t("tm.time")} value={choice.time}
                onChange={(e) => update({ time: e.target.value })} />
            </div>
          )}
          {desktop && <small>{t("tm.jobHint")}</small>}
        </section>
      )}
      <section>
        {x.apps.length > 0 && <><h3>{t("tm.suggested")}</h3><p>{x.apps.join(" · ")}</p></>}
        {x.key === "sls" && <p>{t("tm.slsAccess")}</p>}
        {x.cat === "data" && <p>{t("tm.dsAccess")}</p>}
        {desktop ? (
          <>
            <div className="tm-line">
              <h3>{t("tm.apps")}</h3>
              <button type="button" className="linkbtn" onClick={() => openSettings("market")}>{t("tm.manage")}</button>
            </div>
            <small>{t("tm.access")}</small>
            {connectors === null ? <p>{t("common.loading")}</p> : !connectors.length ? <p>{t("tm.none")}</p> : connectors.map((c) => (
              <label key={c.name} className="tm-app">
                <input type="checkbox" checked={choice.connectors.includes(c.name)}
                  onChange={() => update({ connectors: toggle(choice.connectors, c.name) })} />
                {c.label || c.name}
                <small>{t("ext.toolsN", { n: c.tools })}</small>
                {choice.connectors.includes(c.name) && <Check size={14} />}
              </label>
            ))}
          </>
        ) : <small>{t(local ? "tm.local" : "tm.desktop")}</small>}
      </section>
    </aside>
  );
}

import "../../styles/30-office.css";
import { useEffect, useMemo, useRef, useState, type ReactNode } from "react";
import {
  Armchair, Boxes, ChevronDown, ChevronRight, Coffee, Dumbbell, Focus, Gamepad2, IdCard,
  Layers, Maximize, MessageCircle, Minimize, Minus, Monitor, Moon, Mouse, Plus, Sun, Users, X,
} from "lucide-react";
import { t } from "../../i18n";
import { Logo } from "../Logo";
import { placeMembers, zones, type Member, type Zone, type View } from "./layout";
import { createStage } from "./stage";

const icons = { all: Boxes, work: Monitor, coffee: Coffee, rest: Armchair, gym: Dumbbell, play: Gamepad2 };
const views: View[] = ["all", ...zones];
const cast = [
  ["Nova", "dev", "#4289ff", "work"],
  ["Mochi", "design", "#ff8099", "work"],
  ["Latte", "writer", "#ffad26", "coffee"],
  ["Ollie", "research", "#47c9a7", "rest"],
  ["Bolt", "ops", "#ff7346", "gym"],
  ["Pixel", "data", "#9974f4", "play"],
] as const;

function Clock() {
  const [now, setNow] = useState(() => new Date());
  useEffect(() => {
    const timer = setInterval(() => setNow(new Date()), 10000);
    return () => clearInterval(timer);
  }, []);
  return <time>{String(now.getHours()).padStart(2, "0")}:{String(now.getMinutes()).padStart(2, "0")}</time>;
}

type Props = { members?: Member[]; onOpen?: (session: string) => void; sidebar?: ReactNode };

export function Office({ members, onOpen, sidebar }: Props) {
  const [preview, setPreview] = useState(false);
  const demo = !members?.length || preview;
  const canToggle = !!members?.length;
  const examples = useMemo<Member[]>(() => cast.map(([id, role, color]) => ({
    id, name: id, color, status: "idle", session: "", role: t(`office.${role}`),
  })), []);
  const visitors = demo ? examples : members;
  const shell = useRef<HTMLDivElement>(null);
  const canvas = useRef<HTMLCanvasElement>(null);
  const stage = useRef<ReturnType<typeof createStage> | null>(null);
  const labels = useRef(new Map<string, HTMLElement>());
  const [teamChoices, setTeamChoices] = useState(() => new Map<string, Zone>());
  const [demoChoices, setDemoChoices] = useState(() => new Map<string, Zone>(cast.map(([id, , , zone]) => [id, zone])));
  const choices = demo ? demoChoices : teamChoices;
  const [cycle, setCycle] = useState(0);
  const [floor, setFloor] = useState(0);
  const [error, setError] = useState(false);
  const [view, setView] = useState<View>("all");
  const [night, setNight] = useState(() => document.documentElement.dataset.theme === "dark");
  const [names, setNames] = useState(true);
  const [full, setFull] = useState(false);
  const [menu, setMenu] = useState<"mode" | "team" | null>(null);
  const [selected, setSelected] = useState<string | null>(null);
  const roster = useMemo(() => placeMembers(visitors, choices, demo, cycle), [visitors, choices, demo, cycle]);
  const active = roster.find((p) => p.id === selected);
  const floors = 1 + roster.reduce((n, p) => Math.max(n, p.floor), 0);
  const level = active?.floor ?? Math.min(floor, floors - 1);
  const visible = useMemo(() => roster.filter((p) => p.floor === level), [roster, level]);
  const canMove = demo || active?.status === "idle";
  const lightLabel = t(night ? "office.day" : "office.night");
  const fullLabel = t(full ? "office.exit" : "office.expand");

  function select(id: string | null) {
    setMenu(null);
    setSelected(id);
  }
  function focus(next: View) {
    select(null);
    setView(next);
    stage.current?.focus(next);
  }
  function change(next?: Zone) {
    if (!active || !canMove) return;
    const updated = new Map(choices);
    if (next) updated.set(active.id, next);
    else updated.delete(active.id);
    if (demo) setDemoChoices(updated);
    else setTeamChoices(updated);
    const dest = placeMembers(visitors, updated, demo, cycle).find((p) => p.id === active.id)!;
    setFloor(dest.floor);
    focus(dest.zone);
  }

  useEffect(() => {
    if (demo) return;
    const timer = setInterval(() => setCycle((v) => v + 1), 90000);
    return () => clearInterval(timer);
  }, [demo]);

  useEffect(() => {
    const el = canvas.current!;
    try {
      stage.current = createStage(el, select);
    } catch (err) {
      console.error(err);
      setError(true);
      return;
    }
    const lost = () => setError(true);
    const restored = () => setError(false);
    el.addEventListener("webglcontextlost", lost);
    el.addEventListener("webglcontextrestored", restored);
    return () => {
      el.removeEventListener("webglcontextlost", lost);
      el.removeEventListener("webglcontextrestored", restored);
      stage.current?.dispose();
      stage.current = null;
    };
  }, []);
  useEffect(() => stage.current?.lighting(night), [night]);
  useEffect(() => stage.current?.populate(visible, labels.current), [visible, error]);
  useEffect(() => {
    const key = (e: KeyboardEvent) => {
      if (e.key === "Escape" && (menu || selected)) {
        e.preventDefault();
        select(null);
      }
    };
    const screen = () => setFull(!!document.fullscreenElement);
    document.addEventListener("keydown", key, true);
    document.addEventListener("fullscreenchange", screen);
    return () => {
      document.removeEventListener("keydown", key, true);
      document.removeEventListener("fullscreenchange", screen);
    };
  }, [menu, selected]);

  return (
    <div className="center office" data-view={view} ref={shell} data-night={night}>
      <header className="of-header drag">
        {!full && sidebar}
        <Logo size={35} />
        <h1>{t("office.title")}</h1>
        <button type="button" className="of-mode nodrag" disabled={!canToggle} aria-expanded={menu === "mode"}
          onClick={() => { setSelected(null); setMenu(menu === "mode" ? null : "mode"); }}>
          <i />{t(demo ? "office.demo" : "office.live")}{canToggle && <ChevronDown size={13} />}
        </button>
        <div className="of-tools nodrag">
          <button className="of-light" title={lightLabel} aria-label={lightLabel} onClick={() => setNight(!night)}>
            {night ? <Moon size={19} /> : <Sun size={20} />}<Clock />
          </button>
          <button className="of-team" aria-expanded={menu === "team"} title={t("office.members")}
            onClick={() => { setSelected(null); setMenu(menu === "team" ? null : "team"); }}>
            <Users size={17} /><span>{t("office.members")}</span>{roster.length}
          </button>
          <button title={t("office.names")} aria-label={t("office.names")} aria-pressed={names} onClick={() => setNames(!names)}><IdCard size={18} /></button>
          {document.fullscreenEnabled && <button title={fullLabel} aria-label={fullLabel} onClick={() => {
            const action = full ? document.exitFullscreen() : shell.current?.requestFullscreen();
            void action?.catch(() => setFull(!!document.fullscreenElement));
          }}>{full ? <Minimize size={17} /> : <Maximize size={17} />}</button>}
        </div>
      </header>
      <div className="of-world">
        <canvas ref={canvas} aria-label={t("office.title")} />
        {error && <p className="of-error">{t("office.unsupported")}</p>}
        {visible.map((p) => {
          const Icon = icons[p.zone];
          return <button key={p.id} type="button" ref={(el) => { if (el) labels.current.set(p.id, el); else labels.current.delete(p.id); }}
            hidden={error || !names || (view !== "all" && p.zone !== view)} className="of-name" data-zone={p.zone}
            title={[p.name, demo ? "" : t(`status.${p.status}`), t(`office.${p.zone}`)].filter(Boolean).join(" · ")}
            aria-pressed={p.id === selected} onClick={() => select(p.id)}>
            <Icon size={14} /><span>{p.name}</span>{(p.status === "failed" || p.status === "waiting") && <b>!</b>}
          </button>;
        })}
      </div>
      <div className="of-hint"><Mouse size={16} /><span>{t("office.drag")} · {t("office.zoom")}</span><span>{t("office.touch")}</span></div>
      {floors > 1 && <button className="of-floor" onClick={() => { setFloor((level + 1) % floors); focus("all"); }}>
        <Layers size={16} />{level + 1}F / {floors}F
      </button>}
      <div className="of-zoom">
        <button aria-label={t("office.zoomIn")} title={t("office.zoomIn")} onClick={() => stage.current?.magnify(1.23)}><Plus size={18} /></button>
        <button aria-label={t("office.zoomOut")} title={t("office.zoomOut")} onClick={() => stage.current?.magnify(1 / 1.23)}><Minus size={18} /></button>
        <button aria-label={t("office.reset")} title={t("office.reset")} onClick={() => focus("all")}><Focus size={18} /></button>
      </div>
      <nav className="of-dock" aria-label={t("office.switch")}>
        {views.map((name) => {
          const Icon = icons[name];
          return <button key={name} data-zone={name} aria-pressed={view === name} onClick={() => focus(name)}>
            <Icon size={22} />{t(`office.${name}`)}
          </button>;
        })}
      </nav>
      {(menu || active) && <>
        <div className="of-dismiss" onClick={() => select(null)} />
        {menu === "mode" ? <div className="of-options">
          {(["live", "demo"] as const).map((id) => <button key={id} aria-pressed={demo === (id === "demo")}
            onClick={() => { setPreview(id === "demo"); setFloor(0); focus("all"); }}>{t(`office.${id}`)}</button>)}
        </div> : <aside className="of-card">
          <div className="of-cardhead">
            <strong>{active?.name ?? t("office.roster")}</strong>
            <button aria-label={t("common.close")} onClick={() => select(null)}><X size={16} /></button>
          </div>
          {active ? <>
            <p>{[active.role, !demo && t(`status.${active.status}`), t(`office.${active.zone}`)].filter(Boolean).join(" · ")}</p>
            {canMove && <>
              <div className="of-actions">
                {zones.map((zone) => {
                  const Icon = icons[zone];
                  return <button key={zone} data-zone={zone} aria-pressed={choices.get(active.id) === zone} onClick={() => change(zone)}><Icon size={16} />{t(`office.${zone}`)}</button>;
                })}
                {!demo && <button aria-pressed={!choices.has(active.id)} onClick={() => change()}>{t("office.auto")}</button>}
              </div>
              {!demo && <p>{t("office.visual")}</p>}
            </>}
            {!demo && <button className="of-open" onClick={() => onOpen?.(active.session)}><MessageCircle size={16} />{t("office.open")}</button>}
          </> : roster.map((p) => {
            const Icon = icons[p.zone];
            return <button key={p.id} className="of-person" data-zone={p.zone} onClick={() => {
              setFloor(p.floor); focus(p.zone); select(p.id);
            }}>
              <i style={{ background: p.color }} /><strong>{p.name}</strong>
              {!demo && <small>{t(`status.${p.status}`)}</small>}
              <Icon size={16} />{t(`office.${p.zone}`)}<ChevronRight size={13} />
            </button>;
          })}
        </aside>}
      </>}
    </div>
  );
}

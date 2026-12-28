import "../../styles/30-office.css";
import { useCallback, useEffect, useMemo, useRef, useState, type ReactNode } from "react";
import {
  AlertCircle, ArrowLeft, Check, ChevronDown, ChevronRight, Coffee, Crosshair, Focus, Gamepad2, Heart, IdCard,
  Hand, Pin, Layers, Utensils, Truck, AlarmClock, Smartphone, Maximize, MessageCircle, Minimize, Minus, Moon, PawPrint, Plus, Send, Sun, Sunset, Users, X,
} from "lucide-react";
import { t } from "../../i18n";
import { onTurnCompleted } from "../../lib/turnCompletions";
import { AvatarRaw } from "../Avatar";
import { savedView, type WindowControls } from "./studio";
import { Logo } from "../Logo";
import { needsAttention, placeMembers, seats, zones, type Area, type Drink, type Member, type Zone, type View, type SeatHint, type Occupant } from "./layout";
import { CatCorner, DeskNap, CoffeeBar, catMessages, type CoffeeControls } from "./Breaks";
import type { CatEvent } from "./cat";
import { daylight, homeRoster, type Light as DayLight } from "./life";
import { useOfficeDay } from "./useOfficeDay";
import { Arcade, icons, Status, TaskForm } from "./activities";
import { cameras, exampleCast, sceneChoices, scenes, type Scene } from "./scenarios";

const views: Area[] = ["all", ...zones];
const lights = { day: Sun, sunset: Sunset, night: Moon };
type Menu = "mode" | "team" | "attention" | "work" | "task" | "guide";
export type StageFactory = typeof import("./stage").createStage;
type Props = {
  createStage: StageFactory;
  controls?: WindowControls;
  completed?: { id: string };
  members: Member[]; connected?: boolean; sidebar: ReactNode; onExit?: () => void; onCreate?: () => void;
  onOpen: (session: string) => void; onDraft: (session: string, text: string) => void;
};

function currentSeats(roster: Occupant[]) {
  return new Map<string, SeatHint>(roster.map(({ id, zone, floor, seat }) => [id, { zone, floor, seat }]));
}

function useClock() {
  const [now, setNow] = useState(() => new Date());
  useEffect(() => {
    const timer = setInterval(() => setNow(new Date()), 10000);
    return () => clearInterval(timer);
  }, []);
  return now;
}

export function Office({ createStage, members, connected = true, onOpen, onDraft, onCreate, sidebar, onExit, controls, completed }: Props) {
  const [preview, setPreview] = useState(false);
  const [scene, setScene] = useState<Scene>("lunch");
  const [take, setTake] = useState(0);
  const demo = !members.length || preview;
  const examples = useMemo(exampleCast, []);
  const visitors = demo ? examples : members;
  const shell = useRef<HTMLDivElement>(null);
  const canvas = useRef<HTMLCanvasElement>(null);
  const tapBar = useRef<CoffeeControls>(null);
  const stage = useRef<ReturnType<typeof createStage> | null>(null);
  const labels = useRef(new Map<string, HTMLElement>());
  const [teamChoices, setTeamChoices] = useState(() => new Map<string, Zone>());
  const [demoChoices, setDemoChoices] = useState(() => sceneChoices("lunch"));
  const preferences = demo ? demoChoices : teamChoices;
  const [handsOn, setHandsOn] = useState(false);
  const [floor, setFloor] = useState(0);
  const [error, setError] = useState(false);
  const [initial] = useState(() => savedView(controls?.view));
  const [view, setView] = useState<View>(initial);
  const pinLabel = t(controls?.pinned ? "office.unpin" : "office.pin");
  const [following, setFollowing] = useState(false);
  const now = useClock();
  const [override, setOverride] = useState<DayLight>();
  const light = override ?? daylight(now.getHours());
  const [names, setNames] = useState(true);
  const [full, setFull] = useState(false);
  const [menu, setMenu] = useState<Menu | null>(null);
  const [selected, setSelected] = useState<string | null>(null);
  const [cat, setCat] = useState<CatEvent | null>(null);
  const [bond, setBond] = useState(0);
  const [order, setOrder] = useState<string>();
  const [served, setServed] = useState<{ id: string; drink: Drink; demo: boolean }>();
  const closeup = view === "cat" || view === "bar" || view === "nap" || view === "cabinet";
  const takingBreak = served?.demo === demo && visitors.some(p => p.id === served.id && p.status === "idle");
  const choices = useMemo(() => takingBreak && served
    ? new Map(preferences).set(served.id, "coffee" as const) : preferences, [takingBreak, served, preferences]);
  const [seatHints, setSeatHints] = useState<Map<string, SeatHint>>();
  const base = useMemo(() => handsOn ? placeMembers(visitors, choices, demo, 0, seatHints)
    : homeRoster(visitors, demo, scene, choices),
    [visitors, choices, demo, seatHints, handsOn, scene]);
  const floors = 1 + base.reduce((n, p) => Math.max(n, p.floor), 0);
  const level = base.find(p => p.id === selected)?.floor ?? Math.min(floor, floors - 1);
  const ambient = !handsOn && !error && (demo || connected);
  const scope = [demo ? scene : "team", handsOn, level, ambient, take].join("/");
  const rhythm = !demo ? "team" : scene === "everyday" || scene === "lunch" ? scene : "off";
  const { people: roster, invite, lunch, elapsed, phase } = useOfficeDay(base, scope, level, light, ambient, rhythm);
  const PhaseIcon = phase === "ordering" ? Smartphone : phase === "arriving" ? Truck : phase === "eating" ? Utensils
    : phase === "dozingAtDesk" ? Moon : phase === "stretching" ? AlarmClock : Coffee;
  const dining = phase === "eating";
  const active = roster.find((p) => p.id === selected);
  const visible = useMemo(() => roster.filter(p => p.floor === level).map(p =>
    served?.demo === demo && p.id === served.id && p.zone === "coffee" ? { ...p, drink: served.drink } : p
  ), [roster, level, demo, served]);
  const drinking = visible.find(p => p.drink);
  const attention = roster.filter(needsAttention);
  const working = roster.filter(p => p.status === "running");
  const canMove = handsOn && (demo || active?.status === "idle");
  const fullLabel = t(full ? "office.exit" : "office.expand");
  const Light = lights[light];
  const lightLabel = t(override ? "office.light" : "office.localLight") + " · " + t(`office.${light}`);

  function select(id: string | null) {
    if (id) setFollowing(false);
    setMenu(null);
    setSelected(id);
  }
  function toggle(next: Menu) {
    setSelected(null);
    setMenu(menu === next ? null : next);
  }
  const focus = useCallback((next: View) => {
    select(null);
    setFollowing(false);
    setView(next);
    setOrder(undefined);
    setCat(null);
    stage.current?.focus(next);
  }, []);
  function serve(person: Member, drink: Drink) {
    if (person.status !== "idle") return;
    const hints = currentSeats(roster);
    setSeatHints(hints);
    setServed({ id: person.id, drink, demo });
    const atBar = new Map(preferences).set(person.id, "coffee" as const);
    const dest = placeMembers(visitors, atBar, demo, 0, hints).find(p => p.id === person.id)!;
    setFloor(dest.floor);
    focus("coffee");
  }
  const drop = useCallback((id: string, zone: Zone, seat: number) => {
    const member = visible.find(p => p.id === id);
    if (!member || member.status !== "idle") return;
    const hints = currentSeats(roster);
    hints.set(id, { zone, seat, floor: member.floor });
    setSeatHints(hints);
    if (served?.id === id) setServed(undefined);
    const updated = new Map(preferences).set(id, zone);
    if (demo) setDemoChoices(updated);
    else setTeamChoices(updated);
    const dest = placeMembers(visitors, updated, demo, 0, hints).find(p => p.id === id);
    if (dest) setFloor(dest.floor);
  }, [visible, roster, served, preferences, visitors, demo]);

  function change(next?: Zone) {
    if (!active || !canMove) return;
    const hints = currentSeats(roster);
    hints.delete(active.id);
    setSeatHints(hints);
    setServed(undefined);
    const updated = new Map(preferences);
    if (next) updated.set(active.id, next);
    else updated.delete(active.id);
    if (demo) setDemoChoices(updated);
    else setTeamChoices(updated);
    const dest = placeMembers(visitors, updated, demo, 0, hints).find((p) => p.id === active.id)!;
    setFloor(dest.floor);
    focus(dest.zone);
  }
  function showScene(next?: Scene) {
    setPreview(!!next);
    setSeatHints(undefined);
    setServed(undefined);
    setFloor(0);
    if (next) {
      if (next === "lunch") {
        setHandsOn(false);
        setTake(n => n + 1);
      }
      setScene(next);
      setDemoChoices(sceneChoices(next));
    }
    focus(next ? cameras[next] : "all");
  }

  // A coffee invitation lasts one break. Preserve the member’s idle preference,
  // and end the invitation as soon as a live task takes over.
  useEffect(() => {
    if (!served) return;
    if (!takingBreak) {
      setServed(undefined);
      return;
    }
    const timer = setTimeout(() => setServed(undefined), 30000);
    return () => clearTimeout(timer);
  }, [served, takingBreak]);

  useEffect(() => {
    if (!cat || view === "cat" || view === "nap" || cat === "coming") return;
    const timer = setTimeout(() => setCat(null), 2600);
    return () => clearTimeout(timer);
  }, [cat, view]);

  useEffect(() => {
    const el = canvas.current!;
    try {
      stage.current = createStage(el, select, event => {
        setCat(event);
        if (event === "pet" || event === "purring" || event === "feed" || event === "toy") setBond(n => n + 1);
      }, focus, () => tapBar.current, () => setFollowing(false));
      if (initial !== "all") stage.current.focus(initial);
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
  }, [focus, createStage, initial]);
  useEffect(() => {
    if (window.crewbaseStudio || demo || !ambient) return;
    return onTurnCompleted(id => {
      if (!document.hidden) stage.current?.completed(id);
    });
  }, [demo, ambient]);
  useEffect(() => {
    if (completed && !demo && ambient && !document.hidden) stage.current?.completed(completed.id);
  }, [completed, demo, ambient]);
  const remember = controls?.remember;
  useEffect(() => { if (!closeup) remember?.(view); }, [view, remember, closeup]);
  useEffect(() => stage.current?.suspend(!!controls?.suspended), [controls?.suspended, error]);
  useEffect(() => stage.current?.lighting(light === "night", light === "sunset"), [light, error]);
  useEffect(() => stage.current?.populate(visible, labels.current, drop, scope, handsOn, invite, lunch, elapsed), [visible, error, drop, scope, handsOn, invite, lunch, elapsed]);
  useEffect(() => {
    if (!following) {
      stage.current?.follow();
      return;
    }
    if (!phase) {
      focus("all");
      return;
    }
    const next = phase === "eating" ? "meet" : phase === "returning" ? "all" : "work";
    setView(next);
    stage.current?.focus(next);
    stage.current?.follow(phase);
  }, [following, phase, focus]);
  useEffect(() => {
    const key = (e: KeyboardEvent) => {
      if (e.key !== "Escape" || (!menu && !selected && view === "all" && !following)) return;
      e.preventDefault();
      e.stopPropagation();
      if (menu || selected) select(null);
      else focus(view === "cabinet" ? "play" : "all");
    };
    const screen = () => setFull(document.fullscreenElement === shell.current);
    document.addEventListener("keydown", key, true);
    document.addEventListener("fullscreenchange", screen);
    return () => {
      document.removeEventListener("keydown", key, true);
      document.removeEventListener("fullscreenchange", screen);
    };
  }, [menu, selected, view, focus, following]);

  const shellTitle = menu === "task" ? t("office.todo")
    : menu === "guide" ? t("office.fun") : active?.name ?? t("office.roster");
  const list = menu === "attention" ? attention : menu === "work" ? working : roster;

  return (
    <div className="center office" data-window={controls ? "" : undefined} data-view={view} ref={shell} data-light={light} data-ambient={!handsOn ? "" : undefined}>
      <header className="of-header drag">
        {!full && sidebar}
        <Logo size={controls ? 28 : 35} />
        <h1>{t("office.title")}</h1>
        <button type="button" className="of-mode nodrag" data-demo={demo} data-offline={!!controls && !connected && !demo} aria-expanded={menu === "mode"}
          onClick={() => toggle("mode")}>
          <i />{demo ? t("office.demo") : t(controls && !connected ? "office.disconnected" : "office.live")}
          {demo && <span>· {t(`office.${scene}`)}</span>}<ChevronDown size={13} />
        </button>
        <div className="of-tools nodrag">
          <button className="of-light" title={lightLabel} aria-label={lightLabel}
            onClick={() => setOverride(override === "night" ? undefined : override === "sunset" ? "night" :
              override === "day" || (!override && light === "day") ? "sunset" : "day")}>
            <Light size={19} /><time>{String(now.getHours()).padStart(2, "0")}:{String(now.getMinutes()).padStart(2, "0")}</time>
          </button>
          <button title={t("office.names")} aria-label={t("office.names")} aria-pressed={names} onClick={() => setNames(!names)}><IdCard size={18} /></button>
          {handsOn && <button className="of-guide" title={t("office.guide")} aria-label={t("office.fun")} aria-expanded={menu === "guide"} onClick={() => toggle("guide")}>
            <Gamepad2 size={18} /><span>{t("office.fun")}</span>
          </button>}
          {controls && <button type="button" title={pinLabel} aria-label={pinLabel} aria-pressed={controls.pinned} onClick={controls.togglePin}>
            <Pin size={17} fill={controls.pinned ? "currentColor" : "none"} />
          </button>}
          {!controls && document.fullscreenEnabled && <button title={fullLabel} aria-label={fullLabel} onClick={() => {
            const action = full ? document.exitFullscreen() : shell.current?.requestFullscreen();
            void action?.catch(() => setFull(!!document.fullscreenElement));
          }}>{full ? <Minimize size={17} /> : <Maximize size={17} />}</button>}
          {!full && onExit && <button title={t("office.closeStudio")} aria-label={t("office.closeStudio")} onClick={onExit}><X size={18} /></button>}
        </div>
        {!demo && <button className="of-primary nodrag" onClick={() => toggle("task")}><Plus size={17} />{t("office.todo")}</button>}
        <div className="of-summary nodrag">
          <button className="of-team" aria-expanded={menu === "team"} onClick={() => toggle("team")}>
            {controls ? <span className="of-faces" aria-hidden="true">
              {roster.slice(0, 3).map(p => <AvatarRaw key={p.id} color={p.color} name={p.name} size={24} animated={false}
                shape={p.agent?.shape} face={p.agent?.face} activity={p.activity} />)}
            </span> : <Users size={15} />}{t("office.members")}<b>{roster.length}</b><ChevronRight size={12} />
          </button>
          {!demo && <>
            <button disabled={!working.length} onClick={() => toggle("work")}><i />{t("office.working", { n: working.length })}</button>
            <button data-alert={!!attention.length} disabled={!attention.length} onClick={() => toggle("attention")}>
              {attention.length ? <AlertCircle size={14} /> : <i />}{t("office.attention", { n: attention.length })}
            </button>
          </>}
          <button className="of-occupancy" onClick={() => focus("work")}>
            {t("office.deskCount", { taken: visible.filter(p => p.zone === "work").length, total: seats.work.length })}
          </button>
          {(demo || controls) && phase && !closeup && <button className="of-noon" data-phase={phase}
            aria-pressed={following} title={t(following ? "office.stopTracking" : "office.track")}
            aria-label={t(following ? "office.stopTracking" : "office.track") + " · " + t(`office.${phase}`)}
            onClick={() => setFollowing(!following)}>
            <PhaseIcon size={14} />{t(`office.${phase}`)}{following ? <X size={12} /> : <ChevronRight size={13} />}
          </button>}
          {floors > 1 && <button title={t("office.floor")} onClick={() => { setFloor((level + 1) % floors); focus("all"); }}>
            <Layers size={14} />{t("office.areaPage", { n: level + 1, total: floors })}
          </button>}
        </div>
      </header>
      <div className="of-world">
        <canvas ref={canvas} aria-label={t("office.title")} />
        {error && <div className="of-error"><p>{t("office.unsupported")}</p>
          <button className="of-primary" onClick={() => toggle("team")}><Users size={16} />{t("office.roster")}</button>
        </div>}
        {visible.map((p) => {
          const atLunch = dining && p.zone === "meet";
          const background = following && (phase === "arriving" || !lunch?.guests.some(g => g.id === p.id));
          const Icon = needsAttention(p) ? AlertCircle : atLunch ? Utensils : icons[p.zone];
          const caption = [p.name, demo ? "" : t(`status.${p.status}`), atLunch ? t("office.table") : t(`office.${p.zone}`)].filter(Boolean).join(" · ");
          return <button key={p.id} type="button" ref={(el) => { if (el) labels.current.set(p.id, el); else labels.current.delete(p.id); }}
            data-concealed={error || !names || background || (view !== "all" && p.zone !== view) ? "" : undefined} className="of-name" data-zone={p.zone} data-status={p.status}
            title={caption} aria-label={caption} data-below={p.zone === "work" && p.seat >= seats.work.length / 2 ? "" : undefined}
            aria-pressed={p.id === selected} onClick={() => select(p.id)}>
            <Icon size={13} /><span>{p.name}</span>{needsAttention(p) && <b>{t(`status.${p.status}`)}</b>}
          </button>;
        })}
      </div>
      {!error && <>
        {view === "cabinet" ? <div className="of-cabinet">
          <Arcade close={() => focus("play")} />
        </div> : !handsOn ? closeup && <button className="of-primary of-start" onClick={() => focus("all")}>
          <ArrowLeft size={16} />{t("office.all")}
        </button> : view === "cat" ? <CatCorner event={cat} count={bond} onAction={kind => stage.current?.interact(kind)} close={() => focus("all")} />
          : view === "nap" ? <DeskNap event={cat} count={bond} pet={() => stage.current?.interact("pet")}
              move={() => stage.current?.switchDesk()} close={() => focus("work")} />
          : view === "bar" ? <CoffeeBar ref={tapBar} people={visitors} initial={order} close={() => focus("coffee")} serve={serve}
              run={(action, drink, done) => stage.current?.coffee(action, drink, done)} />
          : <div className="of-pet">
            {cat && (cat !== "dozing" || view === "all" || view === "work") &&
              <span role="status">{cat === "dozing" ? <Moon size={13} /> : <Heart size={13} />}{t(catMessages[cat])}</span>}
            <button title={t("office.catHint")} aria-label={t("office.call")} onClick={() => stage.current?.callCat()}>
              <PawPrint size={19} /><span>{t("office.call")}</span>
            </button>
            <button title={t("office.cat")} aria-label={t("office.cat")} onClick={() => focus("cat")}>
              <Heart size={17} /><span>{t("office.closeup")}</span>
            </button>
          </div>}
        {view !== "cabinet" && <div className="of-zoom">
          <button aria-label={t("office.zoomIn")} title={t("office.zoomIn")} onClick={() => stage.current?.magnify(1.23)}><Plus size={17} /></button>
          <button aria-label={t("office.zoomOut")} title={t("office.zoomOut")} onClick={() => stage.current?.magnify(1 / 1.23)}><Minus size={17} /></button>
          <button aria-label={t("office.reset")} title={t("office.reset")} onClick={() => focus("all")}><Focus size={17} /></button>
        </div>}
        {!closeup && <nav className="of-dock" aria-label={t("office.switch")}>
          {views.map((name) => {
            const shared = dining && name === "meet";
            const Icon = shared ? Utensils : icons[name];
            return <button key={name} data-zone={name} aria-pressed={view === name} onClick={() => focus(name)}>
              <span><Icon size={21} /></span>{shared ? t("office.table") : t(`office.${name}`)}
            </button>;
          })}
        </nav>}
        {handsOn && view === "coffee" && <div className="of-start">
          {drinking?.drink && <span role="status">{t("office.served", { name: drinking.name, drink: t(`office.${drinking.drink}`) })}</span>}
          <button className="of-primary" onClick={() => focus("bar")}><Coffee size={17} />{t("office.bar")}</button>
        </div>}
        {handsOn && view === "play" && <button className="of-primary of-start" onClick={() => focus("cabinet")}>
          <Gamepad2 size={17} />{t("office.start")}
        </button>}
        {handsOn && view === "work" && <button className="of-primary of-start" onClick={() => focus("nap")}>
          <Moon size={16} />{t("office.nap")}
        </button>}
      </>}
      {(menu || active) && <>
        <div className="of-dismiss" onClick={() => select(null)} />
        {menu === "mode" ? <div className="of-options">
          {members.length ? <button aria-pressed={!demo} onClick={() => showScene()}>
            <Users size={16} />{t("office.live")}{!demo && <Check size={15} />}
          </button> : onCreate && <button onClick={onCreate}><Plus size={16} />{t("list.newAgent")}</button>}
          <strong>{t("office.demo")}</strong>
          {scenes.map(id => <button key={id} aria-pressed={demo && scene === id} onClick={() => showScene(id)}>
            <SceneIcon scene={id} />{t(`office.${id}`)}{demo && scene === id && <Check size={15} />}
          </button>)}
          <p>{t("office.demoHint")}</p>
          <button className="of-manual" aria-pressed={handsOn} onClick={() => {
            setHandsOn(!handsOn);
            setTeamChoices(new Map());
            setDemoChoices(sceneChoices(scene));
            setSeatHints(undefined);
            setServed(undefined);
            focus("all");
          }}>
            <Hand size={16} />{t("office.handsOn")}{handsOn && <Check size={15} />}
          </button>
          <p>{t(handsOn ? "office.handsOnHint" : "office.ambientHint")}</p>
        </div> : <aside className="of-card" aria-label={shellTitle}>
          <div className="of-cardhead">
            {active && !menu && <i style={{ background: active.color }} />}
            <strong>{shellTitle}</strong>
            <button aria-label={t("common.close")} onClick={() => select(null)}><X size={16} /></button>
          </div>
          {menu === "task" && !demo ? <TaskForm people={members} initial={active?.id} view={view} onDraft={onDraft} />
            : menu === "guide" ? <>
              <p>{t("office.guide")}</p>
              <button className="of-person" data-zone="play" onClick={() => focus("cabinet")}>
                <Gamepad2 size={17} /><strong>{t("office.arcade")}</strong><ChevronRight size={14} />
              </button>
              {!error && <>
                <button className="of-person" data-zone="work" onClick={() => focus("nap")}>
                  <Moon size={17} /><strong>{t("office.nap")}</strong><ChevronRight size={14} />
                </button>
                <button className="of-person" data-zone="coffee" onClick={() => focus("cat")}>
                  <PawPrint size={17} /><strong>{t("office.cat")}</strong>{t("office.feed")} · {t("office.pet")}<ChevronRight size={14} />
                </button>
                <button className="of-person" data-zone="coffee" onClick={() => focus("bar")}>
                  <Coffee size={17} /><strong>{t("office.bar")}</strong><ChevronRight size={14} />
                </button>
              </>}
              <button className="of-person" data-zone="meet" onClick={() => toggle("mode")}>
                <Users size={17} /><strong>{t("office.demo")}</strong><ChevronRight size={14} />
              </button>
              <p>{t("office.demoHint")}</p>
            </>
            : active ? <>
              <p>{[active.role, t(`office.${active.zone}`)].filter(Boolean).join(" · ")}</p>
              {!demo && <Status person={active} />}
              {!handsOn && active.status === "idle" && <p>{t("office.idleHint")}</p>}
              {canMove && <>
                <h2>{t("office.move")}</h2>
                <div className="of-actions">
                  {zones.map((zone) => {
                    const Icon = icons[zone];
                    return <button key={zone} data-zone={zone} aria-pressed={choices.get(active.id) === zone}
                      onClick={() => change(zone)}><Icon size={15} />{t(`office.${zone}`)}</button>;
                  })}
                  {!demo && <button aria-pressed={!choices.has(active.id)} onClick={() => change()}>{t("office.auto")}</button>}
                </div>
                {!demo && <p>{t("office.visual")}</p>}
              </>}
              <div className="of-row">
                {!error && <button onClick={() => { setFloor(active.floor); focus(active.zone); }}><Crosshair size={15} />{t("office.go")}</button>}
                {!error && canMove && <button onClick={() => { focus("bar"); setOrder(active.id); }}><Coffee size={15} />{t("office.order")}</button>}
                {!demo && <button onClick={() => setMenu("task")}><Send size={14} />{t("office.todo")}</button>}
              </div>
              {!demo && <button className="of-open" onClick={() => onOpen(active.session)}><MessageCircle size={16} />{t("office.open")}</button>}
            </> : <>
              {(menu === "attention" || menu === "work") && <button className="of-back" onClick={() => toggle("team")}>{t("office.filter")}</button>}
              {!list.length && <p>{t("office.noMatch")}</p>}
              {list.map((p) => {
                const Icon = icons[p.zone];
                return <button key={p.id} className="of-person" data-zone={p.zone} onClick={() => {
                  setFloor(p.floor); focus(p.zone); select(p.id);
                }}>
                  <i style={{ background: p.color }} /><strong>{p.name}</strong>
                  {!demo && <Status person={p} />}
                  <Icon size={15} />{t(`office.${p.zone}`)}<ChevronRight size={13} />
                </button>;
              })}
            </>}
        </aside>}
      </>}
    </div>
  );
}

function SceneIcon({ scene }: { scene: Scene }) {
  const Icon = scene === "lunch" ? Utensils : icons[scene === "break" ? "coffee" : cameras[scene]];
  return <Icon size={16} />;
}

import {
  AlarmClock, Anchor, ArrowBigUpDash, BellOff, BellRing, Bird, Blocks, BookMarked, BookOpen, Bot, Brain, Braces, Cable,
  CalendarDays, Clapperboard, Clock, Code2, Cog, Compass, Cpu, Crosshair, DatabaseZap, Dices, Diff, DoorOpen, Dumbbell,
  Earth, Eraser, Eye, Feather, FilePlus2, FileText, Flag, Flame, FlipVertical2, FolderGit2, FolderTree, Gamepad2, Gauge,
  GitCommitHorizontal, GitFork, GitMerge, GitPullRequest, Globe, Hammer, HandHeart, Handshake, Hash, HeartPulse,
  History, Hourglass, Image, Infinity as InfinityIcon, KeyRound, Library, LifeBuoy, ListChecks, ListOrdered, ListTree,
  Lock, Map as MapIcon, Medal, Megaphone, MessageCircleQuestion, MessageSquarePlus, MessageSquareQuote, MessagesSquare,
  Monitor, Moon, MousePointerClick, Music, Network, Newspaper, NotebookPen, Palette, PartyPopper, PenTool, PiggyBank,
  Pin, Plug, Rabbit, Radar, Radio, Repeat, Rocket, RotateCcw, ScanSearch, ScanText, Scissors, ScrollText, SearchCode,
  Send, Shapes, ShieldCheck, Siren, SlidersHorizontal, Smartphone, SmilePlus, Sparkle, Sparkles, Sprout, SquareSlash,
  SquareTerminal, Sunrise, Swords, Target, Telescope, Theater, Timer, Tornado, TrafficCone, TreeDeciduous, Trophy,
  Users, UsersRound, WandSparkles, Webhook, Wind, Workflow, Wrench, Zap, type LucideIcon,
} from "lucide-react";
import type { AchievementCategory } from "../../api";

/** Background pattern engraved into a badge's enamel field. */
export type Motif =
  | "rays" | "rings" | "grid" | "waves" | "dots" | "chevrons" | "circuit"
  | "stars" | "petals" | "diagonal" | "orbit" | "hexes" | "bars" | "spiral";

/** A badge's hand-picked signature: center glyph, engraved motif and enamel hue. */
export interface BadgeArt {
  icon: LucideIcon;
  motif: Motif;
  hue: number;
}

const a = (icon: LucideIcon, motif: Motif, hue: number): BadgeArt => ({ icon, motif, hue });

/** Every one of the 120 badges, hand-tuned so no two share icon + motif + hue. */
export const BADGE_ART: Record<string, BadgeArt> = {
  // Core — sapphire & indigo, round sealed coins
  dialogue_marathon: a(MessagesSquare, "waves", 215),
  token_voyager: a(Compass, "stars", 232),
  tool_virtuoso: a(Wrench, "chevrons", 200),
  polymath_agent: a(Shapes, "hexes", 246),
  context_compressor: a(Hourglass, "bars", 206),
  branch_explorer: a(GitFork, "circuit", 224),
  slash_commander: a(SquareSlash, "diagonal", 210),
  session_starter: a(MessageSquarePlus, "dots", 194),
  wordsmith: a(PenTool, "spiral", 238),
  cache_whisperer: a(DatabaseZap, "grid", 252),
  thread_weaver: a(MessageSquareQuote, "orbit", 220),
  toolbox_explorer: a(Blocks, "petals", 242),

  // Code & terminal — teal hex nuts
  code_sculptor: a(Code2, "circuit", 175),
  code_detective: a(SearchCode, "rings", 186),
  shell_smith: a(Hammer, "rays", 170),
  pty_pilot: a(SquareTerminal, "bars", 192),
  file_founder: a(FilePlus2, "grid", 164),
  tidy_janitor: a(Eraser, "diagonal", 180),
  cartographer: a(FolderTree, "dots", 158),
  job_wrangler: a(Gauge, "orbit", 196),
  ocr_reader: a(ScanText, "waves", 172),
  bounce_back: a(LifeBuoy, "petals", 166),
  refactor_storm: a(Tornado, "spiral", 183),
  language_polyglot: a(Braces, "hexes", 189),

  // Git & review — ember orange shields
  git_committer: a(GitCommitHorizontal, "circuit", 24),
  git_pr_merger: a(GitMerge, "chevrons", 17),
  worktree_architect: a(FolderGit2, "grid", 30),
  launch_control: a(Rocket, "rays", 11),
  diff_whisperer: a(Diff, "bars", 27),
  peacemaker: a(Handshake, "petals", 35),
  critics_eye: a(Eye, "rings", 7),
  pr_scout: a(GitPullRequest, "dots", 21),
  hunk_surgeon: a(Scissors, "diagonal", 14),
  lock_keeper: a(Lock, "hexes", 32),
  green_squares: a(CalendarDays, "grid", 134),
  merge_captain: a(Anchor, "waves", 19),

  // Planning & goals — citrine compass roses
  plan_strategist: a(MapIcon, "grid", 46),
  goal_finisher: a(Target, "rings", 54),
  checkpoint_keeper: a(Flag, "chevrons", 62),
  taskboard_cleared: a(ListChecks, "bars", 44),
  precision_planner: a(ListTree, "circuit", 58),
  clarification_pro: a(MessageCircleQuestion, "dots", 51),
  rewind_master: a(RotateCcw, "spiral", 66),
  north_star: a(Sparkle, "rays", 49),
  honest_signal: a(TrafficCone, "diagonal", 38),
  promise_keeper: a(BellRing, "waves", 60),
  gear_shifter: a(SlidersHorizontal, "orbit", 69),
  line_up: a(ListOrdered, "hexes", 56),

  // Knowledge — amethyst arched tablets
  memory_keeper: a(Brain, "petals", 270),
  memory_recaller: a(History, "spiral", 281),
  team_chronicler: a(BookMarked, "bars", 262),
  library_curator: a(Library, "grid", 288),
  library_scholar: a(BookOpen, "rays", 275),
  working_note_scribe: a(Feather, "waves", 266),
  memory_gardener: a(Sprout, "dots", 294),
  web_scout: a(Radar, "rings", 257),
  web_reader: a(Newspaper, "diagonal", 284),
  wiki_diver: a(Telescope, "stars", 268),
  tool_scout: a(ScanSearch, "hexes", 278),
  rabbit_hole: a(Rabbit, "orbit", 291),

  // Automation — jade gears
  routine_runner: a(Repeat, "orbit", 141),
  workflow_conductor: a(Workflow, "circuit", 151),
  cron_clockmaker: a(AlarmClock, "rays", 130),
  hook_guardian: a(Webhook, "hexes", 156),
  heartbeat_watcher: a(HeartPulse, "waves", 125),
  webhook_weaver: a(Radio, "rings", 161),
  zero_intervention_ops: a(Bot, "stars", 146),
  all_quiet: a(BellOff, "dots", 135),
  watchful_eye: a(Siren, "chevrons", 120),
  second_wind: a(Wind, "spiral", 158),
  orchestra: a(Music, "bars", 148),
  clockwork_menagerie: a(Cog, "petals", 138),

  // Crew & connectors — orchid quatrefoils
  crew_builder: a(Users, "petals", 320),
  subagent_delegator: a(Network, "circuit", 310),
  channel_maestro: a(Hash, "grid", 330),
  arena_gladiator: a(Swords, "chevrons", 341),
  im_bridge_envoy: a(Send, "diagonal", 304),
  mcp_integrator: a(Plug, "bars", 315),
  skill_collector: a(Sparkles, "stars", 325),
  connector_collector: a(Cable, "orbit", 300),
  town_crier: a(Megaphone, "rays", 335),
  arena_host: a(Theater, "rings", 346),
  keymaster: a(KeyRound, "hexes", 312),
  full_house: a(UsersRound, "dots", 328),

  // Craft — a jeweller's rainbow of cut gems
  browser_navigator: a(Globe, "rings", 196),
  desktop_operator: a(Monitor, "grid", 212),
  artifact_artisan: a(WandSparkles, "stars", 280),
  media_alchemist: a(Palette, "petals", 328),
  doc_architect: a(FileText, "bars", 40),
  reaction_curator: a(SmilePlus, "dots", 50),
  multi_device_nomad: a(Smartphone, "orbit", 168),
  film_director: a(Clapperboard, "diagonal", 354),
  show_dont_tell: a(Image, "waves", 22),
  co_pilot: a(MousePointerClick, "chevrons", 226),
  hall_of_fame: a(Pin, "rays", 2),
  grand_opus: a(ScrollText, "spiral", 258),

  // Habits & economy — crimson & gold pennants
  streak_flame: a(Flame, "rays", 8),
  clean_approval_streak: a(ShieldCheck, "hexes", 350),
  frugal_local_hero: a(PiggyBank, "dots", 44),
  model_polyglot: a(Cpu, "circuit", 356),
  deep_diver: a(InfinityIcon, "spiral", 344),
  daily_sprint: a(Timer, "chevrons", 4),
  old_hand: a(Medal, "rings", 38),
  around_the_clock: a(Clock, "orbit", 352),
  globetrotter: a(Earth, "waves", 12),
  gatekeeper: a(DoorOpen, "grid", 341),
  seasoned: a(TreeDeciduous, "petals", 30),
  bounty_hunter: a(Crosshair, "stars", 0),

  // Secrets — midnight starbursts
  night_owl: a(Moon, "stars", 238),
  early_bird: a(Sunrise, "rays", 34),
  weekend_hacker: a(Gamepad2, "dots", 284),
  phoenix_failover: a(Bird, "petals", 14),
  zero_error_combo: a(Zap, "chevrons", 50),
  friday_daredevil: a(Dices, "diagonal", 356),
  festival_spirit: a(PartyPopper, "orbit", 318),
  good_manners: a(HandHeart, "waves", 338),
  mirror_hour: a(FlipVertical2, "rings", 198),
  iron_session: a(Dumbbell, "bars", 222),
  caps_lock_fury: a(ArrowBigUpDash, "hexes", 6),
  the_essayist: a(NotebookPen, "spiral", 266),
};

/** Legacy apf profile ids → current badge ids. */
export const LEGACY_IDS: Record<string, string> = {
  "turns-50": "dialogue_marathon",
  "tools-100": "tool_virtuoso",
  versatile: "polymath_agent",
  "first-pr": "git_pr_merger",
  "first-memory": "memory_keeper",
  "streak-7": "streak_flame",
  "clean-week": "clean_approval_streak",
};

export const FALLBACK_ART: BadgeArt = a(Trophy, "rays", 45);

/** Resolve a badge (or legacy alias) to its art. */
export function badgeArt(id: string): BadgeArt {
  return BADGE_ART[id] ?? BADGE_ART[LEGACY_IDS[id] ?? ""] ?? FALLBACK_ART;
}

/** Category of a badge, from the art table order (for crests rendered without API data). */
const CAT_OF: Record<string, AchievementCategory> = (() => {
  const cats: AchievementCategory[] = ["core", "engineering", "git", "planning", "knowledge", "automation", "collaboration", "craft", "legacy", "secret"];
  const out: Record<string, AchievementCategory> = {};
  Object.keys(BADGE_ART).forEach((id, i) => {
    out[id] = cats[Math.floor(i / 12)];
  });
  return out;
})();

export function badgeCategory(id: string): AchievementCategory {
  return CAT_OF[id] ?? CAT_OF[LEGACY_IDS[id] ?? ""] ?? "core";
}

/** Category emblem and signature hue, used for section headers and frames. */
export const CATEGORY_ART: Record<AchievementCategory, { icon: LucideIcon; hue: number }> = {
  core: { icon: MessagesSquare, hue: 222 },
  engineering: { icon: SquareTerminal, hue: 178 },
  git: { icon: GitMerge, hue: 22 },
  planning: { icon: MapIcon, hue: 50 },
  knowledge: { icon: Library, hue: 274 },
  automation: { icon: Workflow, hue: 144 },
  collaboration: { icon: Users, hue: 322 },
  craft: { icon: Palette, hue: 196 },
  legacy: { icon: Flame, hue: 356 },
  secret: { icon: Sparkles, hue: 252 },
};

/** Constellation sigils. */
export const SET_ART: Record<string, { icon: LucideIcon; hue: number }> = {
  full_stack: { icon: Code2, hue: 178 },
  ship_it: { icon: Rocket, hue: 18 },
  grand_architect: { icon: MapIcon, hue: 50 },
  grand_library: { icon: Library, hue: 274 },
  field_researcher: { icon: Telescope, hue: 262 },
  autopilot: { icon: Bot, hue: 144 },
  fleet_admiral: { icon: Anchor, hue: 214 },
  switchboard: { icon: Plug, hue: 318 },
  atelier: { icon: Palette, hue: 330 },
  connoisseur: { icon: Cpu, hue: 236 },
  iron_will: { icon: Flame, hue: 6 },
  remote_hands: { icon: MousePointerClick, hue: 200 },
  guardian: { icon: ShieldCheck, hue: 160 },
  time_lord: { icon: Hourglass, hue: 42 },
  night_shift: { icon: Moon, hue: 240 },
  trickster: { icon: Dices, hue: 300 },
};

// ---- Frame geometry (100×100 viewBox, centred on 50,50) ----

const f = (n: number) => n.toFixed(2);

function polar(r: (t: number) => number, samples = 144): string {
  const pts: string[] = [];
  for (let i = 0; i < samples; i++) {
    const t = (i / samples) * Math.PI * 2;
    const rr = r(t);
    pts.push(`${f(50 + rr * Math.cos(t))},${f(50 + rr * Math.sin(t))}`);
  }
  return `M${pts.join("L")}Z`;
}

function poly(n: number, r: number, rot = 0): string {
  const pts: string[] = [];
  for (let i = 0; i < n; i++) {
    const t = rot + (i / n) * Math.PI * 2;
    pts.push(`${f(50 + r * Math.cos(t))},${f(50 + r * Math.sin(t))}`);
  }
  return `M${pts.join("L")}Z`;
}

function star(n: number, ro: number, ri: number, rot = -Math.PI / 2): string {
  const pts: string[] = [];
  for (let i = 0; i < n * 2; i++) {
    const t = rot + (i / (n * 2)) * Math.PI * 2;
    const r = i % 2 === 0 ? ro : ri;
    pts.push(`${f(50 + r * Math.cos(t))},${f(50 + r * Math.sin(t))}`);
  }
  return `M${pts.join("L")}Z`;
}

function gear(teeth: number, ro: number, ri: number): string {
  const pts: string[] = [];
  const step = (Math.PI * 2) / teeth;
  for (let i = 0; i < teeth; i++) {
    const t = i * step - Math.PI / 2;
    const ang = [t - step * 0.32, t - step * 0.2, t + step * 0.2, t + step * 0.32];
    const rad = [ri, ro, ro, ri];
    ang.forEach((g, k) => pts.push(`${f(50 + rad[k] * Math.cos(g))},${f(50 + rad[k] * Math.sin(g))}`));
  }
  return `M${pts.join("L")}Z`;
}

const circle = (r: number) => `M${50 - r},50a${r},${r} 0 1,0 ${r * 2},0a${r},${r} 0 1,0 ${-r * 2},0Z`;

export interface FrameShape {
  outer: string;
  /** Enamel field. */
  inner: string;
  /** Vertical centre of the enamel field, in viewBox units (icon anchor). */
  cy: number;
  /** Vertical centres [top, bottom] for Lv.2+ metal rim rivets. */
  rivets: [number, number];
}

/** Each category has its own silhouette so a badge's family reads at a glance. */
export const FRAMES: Record<AchievementCategory, FrameShape> = {
  // scalloped seal coin
  core: { outer: polar((t) => 39 + 2.4 * Math.cos(16 * t)), inner: circle(28), cy: 50, rivets: [16.5, 83.5] },
  // hex nut with a round bore
  engineering: { outer: poly(6, 41, 0), inner: circle(27), cy: 50, rivets: [18.8, 81.2] },
  // heater shield
  git: {
    outer: "M50 10 L84 19 V47 C84 70 68 82 50 91 C32 82 16 70 16 47 V19 Z",
    inner: "M50 19.5 L75.5 26.5 V47.5 C75.5 64.5 63.5 74 50 81 C36.5 74 24.5 64.5 24.5 47.5 V26.5 Z",
    cy: 48,
    rivets: [15, 85.5],
  },
  // eight-point compass rose
  planning: { outer: star(8, 43, 34), inner: circle(27), cy: 50, rivets: [15, 85] },
  // arched library tablet
  knowledge: {
    outer: "M17 88 V45 A33 33 0 0 1 83 45 V88 Z",
    inner: "M25.5 80.5 V46 A24.5 24.5 0 0 1 74.5 46 V80.5 Z",
    cy: 54,
    rivets: [17, 84.2],
  },
  // ten-tooth gear
  automation: { outer: gear(10, 43, 35.5), inner: circle(27), cy: 50, rivets: [16, 84] },
  // four-lobed quatrefoil
  collaboration: { outer: polar((t) => 33.5 + 8 * Math.abs(Math.cos(2 * t + Math.PI / 4)) ** 0.8), inner: circle(26), cy: 50, rivets: [20, 80] },
  // brilliant-cut gem
  craft: {
    outer: "M31 12 H69 L89 37 L50 91 L11 37 Z",
    inner: "M35 20 H65 L79 38 L50 78 L21 38 Z",
    cy: 42,
    rivets: [16, 84],
  },
  // swallow-tail pennant
  legacy: {
    outer: "M17 10 H83 V76 L50 92 L17 76 Z",
    inner: "M25 18 H75 V70 L50 82 L25 70 Z",
    cy: 47,
    rivets: [14.2, 86.5],
  },
  // twelve-point starburst
  secret: { outer: star(12, 44, 36), inner: circle(27), cy: 50, rivets: [15, 85] },
};

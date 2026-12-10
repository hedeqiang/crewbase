import { useRef, type CSSProperties, type MouseEvent, type ReactNode } from "react";
import {
  Activity,
  Award,
  BookOpen,
  BookMarked,
  Bot,
  Brain,
  CheckSquare,
  Clock,
  Code2,
  Coins,
  Compass,
  Cpu,
  Crosshair,
  Crown,
  Feather,
  FileCode2,
  Flame,
  Flag,
  FolderGit2,
  GitCommitHorizontal,
  GitFork,
  GitMerge,
  Globe,
  Hammer,
  Heart,
  HelpCircle,
  History,
  Hourglass,
  Layers,
  Library,
  ListTree,
  Map as MapIcon,
  MessageCircleQuestion,
  MessagesSquare,
  Monitor,
  Moon,
  Palette,
  Pin,
  Plug,
  Radio,
  Repeat,
  RotateCcw,
  Scissors,
  Search,
  Send,
  Shapes,
  ShieldCheck,
  Smartphone,
  Sparkles,
  Sun,
  Swords,
  Terminal,
  TerminalSquare,
  Trophy,
  Users,
  Wand2,
  Webhook,
  Workflow,
  Wrench,
  Zap,
} from "lucide-react";

/** Maps every one of the 60 achievements (plus legacy apf aliases) to a crisp semantic center icon. */
export function badgeCenterIcon(id: string, size: number): ReactNode {
  const s = size;
  switch (id) {
    // 1. Core
    case "dialogue_marathon":
    case "turns-50":
      return <MessagesSquare size={s} />;
    case "token_voyager":
      return <Compass size={s} />;
    case "tool_virtuoso":
    case "tools-100":
      return <Wrench size={s} />;
    case "polymath_agent":
    case "versatile":
      return <Shapes size={s} />;
    case "context_compressor":
      return <Hourglass size={s} />;
    case "branch_explorer":
      return <GitFork size={s} />;
    case "slash_commander":
      return <Zap size={s} />;

    // 2. Engineering
    case "code_sculptor":
      return <Code2 size={s} />;
    case "code_detective":
      return <Search size={s} />;
    case "shell_smith":
      return <Hammer size={s} />;
    case "pty_pilot":
      return <TerminalSquare size={s} />;
    case "git_committer":
      return <GitCommitHorizontal size={s} />;
    case "git_pr_merger":
    case "first-pr":
      return <GitMerge size={s} />;
    case "worktree_architect":
      return <FolderGit2 size={s} />;

    // 3. Planning
    case "plan_strategist":
      return <MapIcon size={s} />;
    case "goal_finisher":
      return <Crosshair size={s} />;
    case "checkpoint_keeper":
      return <Flag size={s} />;
    case "taskboard_cleared":
      return <CheckSquare size={s} />;
    case "precision_planner":
      return <ListTree size={s} />;
    case "clarification_pro":
      return <MessageCircleQuestion size={s} />;
    case "rewind_master":
      return <RotateCcw size={s} />;

    // 4. Knowledge
    case "memory_keeper":
    case "first-memory":
      return <Brain size={s} />;
    case "memory_recaller":
      return <History size={s} />;
    case "team_chronicler":
      return <BookMarked size={s} />;
    case "library_curator":
      return <Library size={s} />;
    case "library_scholar":
      return <BookOpen size={s} />;
    case "working_note_scribe":
      return <Feather size={s} />;
    case "memory_gardener":
      return <Scissors size={s} />;

    // 5. Automation
    case "routine_runner":
      return <Repeat size={s} />;
    case "workflow_conductor":
      return <Workflow size={s} />;
    case "cron_clockmaker":
      return <Clock size={s} />;
    case "hook_guardian":
      return <Webhook size={s} />;
    case "heartbeat_watcher":
      return <Activity size={s} />;
    case "webhook_weaver":
      return <Radio size={s} />;
    case "zero_intervention_ops":
      return <Bot size={s} />;

    // 6. Collaboration
    case "crew_builder":
      return <Users size={s} />;
    case "subagent_delegator":
      return <Layers size={s} />;
    case "channel_maestro":
      return <Terminal size={s} />;
    case "arena_gladiator":
      return <Swords size={s} />;
    case "im_bridge_envoy":
      return <Send size={s} />;
    case "mcp_integrator":
      return <Plug size={s} />;
    case "skill_collector":
      return <Sparkles size={s} />;

    // 7. Craft
    case "browser_navigator":
      return <Globe size={s} />;
    case "desktop_operator":
      return <Monitor size={s} />;
    case "artifact_artisan":
      return <Wand2 size={s} />;
    case "media_alchemist":
      return <Palette size={s} />;
    case "doc_architect":
      return <FileCode2 size={s} />;
    case "reaction_curator":
      return <Pin size={s} />;
    case "multi_device_nomad":
      return <Smartphone size={s} />;

    // 8. Legacy & Secret Easter Eggs
    case "streak_flame":
    case "streak-7":
      return <Flame size={s} />;
    case "clean_approval_streak":
    case "clean-week":
      return <ShieldCheck size={s} />;
    case "frugal_local_hero":
      return <Coins size={s} />;
    case "model_polyglot":
      return <Cpu size={s} />;
    case "deep_diver":
      return <Heart size={s} />;
    case "daily_sprint":
      return <Trophy size={s} />;
    case "night_owl":
      return <Moon size={s} />;
    case "early_bird":
      return <Sun size={s} />;
    case "weekend_hacker":
      return <Award size={s} />;
    case "phoenix_failover":
      return <Crown size={s} />;
    case "zero_error_combo":
      return <Zap size={s} />;
    default:
      return <Trophy size={s} />;
  }
}

export interface BadgeCrestProps {
  id: string;
  tier: number; // 0..5
  size?: number;
  hiddenLocked?: boolean;
  interactive?: boolean;
  showPips?: boolean;
  className?: string;
}

/**
 * Precision Enamel & Heraldry 5-tier SVG badge crest.
 * Every tier has a distinct silhouette, metallic/prism gradient, decorative ornaments, and pips:
 *  - Lv.0 Locked: dashed recessed hex
 *  - Lv.1 Bronze: warm copper Rounded Shield + 1 pip
 *  - Lv.2 Silver: brushed titanium Chamfered Octagon + double ring + ticks + 2 diamonds
 *  - Lv.3 Gold: Crested Hexagon + twin laurel arcs + star finial + 3 gold stars
 *  - Lv.4 Platinum: Starburst Diamond Shield + outstretched wings + 4 corner rivets + 4 star diamonds
 *  - Lv.5 Prism: Grand Sovereign Medallion + crown + orbital ring + holographic prism sheen + 5 stars
 */
export function BadgeCrest({ id, tier, size = 56, hiddenLocked = false, interactive = false, showPips = true, className = "" }: BadgeCrestProps) {
  const clamped = Math.max(0, Math.min(5, Math.round(tier)));
  const ref = useRef<HTMLDivElement>(null);
  const iconSize = Math.max(11, Math.round(size * (clamped >= 4 ? 0.34 : 0.37)));

  const onMove = (e: MouseEvent<HTMLDivElement>) => {
    if (!interactive || !ref.current) return;
    const r = ref.current.getBoundingClientRect();
    const x = (e.clientX - r.left) / r.width;
    const y = (e.clientY - r.top) / r.height;
    ref.current.style.setProperty("--px", `${(x * 100).toFixed(1)}%`);
    ref.current.style.setProperty("--py", `${(y * 100).toFixed(1)}%`);
    ref.current.style.transform = `perspective(420px) rotateX(${((0.5 - y) * 14).toFixed(1)}deg) rotateY(${((x - 0.5) * 14).toFixed(1)}deg) scale(1.03)`;
  };
  const onLeave = () => {
    if (!interactive || !ref.current) return;
    ref.current.style.transform = "";
  };

  // Unique gradient IDs scoped per crest instance + tier so multiple crests on one page never collide
  const gid = `bc-${id.replace(/[^a-z0-9]/gi, "")}-${clamped}-${size}`;

  return (
    <div
      ref={ref}
      className={`bcrest t-${clamped}${interactive ? " interactive" : ""}${hiddenLocked ? " hidden-locked" : ""}${className ? " " + className : ""}`}
      style={{ "--s": `${size}px` } as CSSProperties}
      onMouseMove={interactive ? onMove : undefined}
      onMouseLeave={interactive ? onLeave : undefined}
    >
      <svg className="bcrest-svg" viewBox="0 0 100 100" width={size} height={size} aria-hidden>
        <defs>
          {clamped === 1 && (
            <linearGradient id={`${gid}-g`} x1="12%" y1="8%" x2="88%" y2="92%">
              <stop offset="0%" stopColor="#f6e0cc" />
              <stop offset="48%" stopColor="#d49363" />
              <stop offset="100%" stopColor="#8d4d24" />
            </linearGradient>
          )}
          {clamped === 2 && (
            <linearGradient id={`${gid}-g`} x1="10%" y1="6%" x2="90%" y2="94%">
              <stop offset="0%" stopColor="#f8fafc" />
              <stop offset="46%" stopColor="#cbd5e1" />
              <stop offset="100%" stopColor="#7a8799" />
            </linearGradient>
          )}
          {clamped === 3 && (
            <linearGradient id={`${gid}-g`} x1="10%" y1="5%" x2="90%" y2="95%">
              <stop offset="0%" stopColor="#fff6cc" />
              <stop offset="45%" stopColor="#f4bc3c" />
              <stop offset="100%" stopColor="#a86806" />
            </linearGradient>
          )}
          {clamped === 4 && (
            <linearGradient id={`${gid}-g`} x1="10%" y1="5%" x2="90%" y2="95%">
              <stop offset="0%" stopColor="#e8f5ff" />
              <stop offset="42%" stopColor="#78bfff" />
              <stop offset="76%" stopColor="#5673f8" />
              <stop offset="100%" stopColor="#3542b8" />
            </linearGradient>
          )}
          {clamped === 5 && (
            <>
              <linearGradient id={`${gid}-g`} x1="0%" y1="0%" x2="100%" y2="100%">
                <stop offset="0%" stopColor="#38bdf8" />
                <stop offset="28%" stopColor="#818cf8" />
                <stop offset="56%" stopColor="#e879f9" />
                <stop offset="82%" stopColor="#fbbf24" />
                <stop offset="100%" stopColor="#34d399" />
              </linearGradient>
              <linearGradient id={`${gid}-core`} x1="15%" y1="10%" x2="85%" y2="90%">
                <stop offset="0%" stopColor="#1e1b3a" />
                <stop offset="55%" stopColor="#2c2150" />
                <stop offset="100%" stopColor="#15263d" />
              </linearGradient>
            </>
          )}
          <linearGradient id={`${gid}-sheen`} x1="0%" y1="0%" x2="100%" y2="100%">
            <stop offset="0%" stopColor="#ffffff" stopOpacity="0.48" />
            <stop offset="45%" stopColor="#ffffff" stopOpacity="0.06" />
            <stop offset="100%" stopColor="#ffffff" stopOpacity="0" />
          </linearGradient>
        </defs>

        {/* Lv.0: Dashed Hex Silhouette */}
        {clamped === 0 && (
          <path
            d="M50 10 L83 29 L83 71 L50 90 L17 71 L17 29 Z"
            fill="var(--sunken)"
            stroke="var(--border2)"
            strokeWidth="2.5"
            strokeDasharray="4 3"
            strokeLinejoin="round"
          />
        )}

        {/* Lv.1 Bronze: Clean Rounded Heraldic Shield */}
        {clamped === 1 && (
          <>
            <path
              d="M50 11 L82 22 V52 C82 72 67 84 50 90 C33 84 18 72 18 52 V22 Z"
              fill={`url(#${gid}-g)`}
              stroke="#8c4e25"
              strokeWidth="2.2"
              strokeLinejoin="round"
            />
            <path
              d="M50 17 L76 26 V51 C76 68 63 78 50 83 C37 78 24 68 24 51 V26 Z"
              fill="none"
              stroke="#fff4e8"
              strokeOpacity="0.52"
              strokeWidth="1.5"
              strokeLinejoin="round"
            />
            <path d="M50 11 L82 22 V44 C64 40 36 40 18 44 V22 Z" fill={`url(#${gid}-sheen)`} />
          </>
        )}

        {/* Lv.2 Silver: Precision Chamfered Octagon + Concentric Ring + Side Ticks */}
        {clamped === 2 && (
          <>
            <polygon
              points="33,11 67,11 89,33 89,67 67,89 33,89 11,67 11,33"
              fill={`url(#${gid}-g)`}
              stroke="#64748b"
              strokeWidth="2.2"
              strokeLinejoin="round"
            />
            <polygon
              points="36,17 64,17 83,36 83,64 64,83 36,83 17,64 17,36"
              fill="none"
              stroke="#ffffff"
              strokeOpacity="0.62"
              strokeWidth="1.5"
              strokeLinejoin="round"
            />
            <circle cx="50" cy="50" r="27" fill="none" stroke="#475569" strokeOpacity="0.28" strokeWidth="1.2" />
            <line x1="15" y1="50" x2="21" y2="50" stroke="#ffffff" strokeOpacity="0.7" strokeWidth="1.6" strokeLinecap="round" />
            <line x1="79" y1="50" x2="85" y2="50" stroke="#ffffff" strokeOpacity="0.7" strokeWidth="1.6" strokeLinecap="round" />
            <polygon points="33,11 67,11 89,33 11,33" fill={`url(#${gid}-sheen)`} />
          </>
        )}

        {/* Lv.3 Gold: Crested Hexagon + Twin Laurel Arcs + Top Star Finial */}
        {clamped === 3 && (
          <>
            {/* Twin laurel arcs */}
            <path d="M18 68 C8 54 10 34 22 22" fill="none" stroke="#e2a522" strokeWidth="3" strokeLinecap="round" />
            <path d="M82 68 C92 54 90 34 78 22" fill="none" stroke="#e2a522" strokeWidth="3" strokeLinecap="round" />
            <circle cx="13" cy="46" r="2.3" fill="#ffd970" />
            <circle cx="15" cy="34" r="2" fill="#f2b52b" />
            <circle cx="87" cy="46" r="2.3" fill="#ffd970" />
            <circle cx="85" cy="34" r="2" fill="#f2b52b" />
            {/* Hex body */}
            <path
              d="M50 13 L81 30 L81 69 L50 87 L19 69 L19 30 Z"
              fill={`url(#${gid}-g)`}
              stroke="#9a5c05"
              strokeWidth="2.3"
              strokeLinejoin="round"
            />
            <path
              d="M50 19 L75 33 L75 66 L50 80 L25 66 L25 33 Z"
              fill="none"
              stroke="#fffbeb"
              strokeOpacity="0.65"
              strokeWidth="1.6"
              strokeLinejoin="round"
            />
            {/* Top star finial */}
            <polygon points="50,3 52.3,8.5 58,9 53.6,12.5 55,18 50,15 45,18 46.4,12.5 42,9 47.7,8.5" fill="#ffe580" stroke="#a86806" strokeWidth="1" />
            <path d="M50 13 L81 30 L50 48 L19 30 Z" fill={`url(#${gid}-sheen)`} />
          </>
        )}

        {/* Lv.4 Platinum: Winged Starburst Diamond Shield + 4 Rivets */}
        {clamped === 4 && (
          <>
            {/* Outstretched twin wings */}
            <path d="M19 37 L5 31 L10 43 L4 49 L14 55 L19 61" fill="#7ec2ff" fillOpacity="0.45" stroke="#4f82f7" strokeWidth="1.6" strokeLinejoin="round" />
            <path d="M81 37 L95 31 L90 43 L96 49 L86 55 L81 61" fill="#7ec2ff" fillOpacity="0.45" stroke="#4f82f7" strokeWidth="1.6" strokeLinejoin="round" />
            {/* Diamond starburst shield */}
            <path
              d="M50 8 L84 26 L78 72 L50 92 L22 72 L16 26 Z"
              fill={`url(#${gid}-g)`}
              stroke="#2d48b8"
              strokeWidth="2.3"
              strokeLinejoin="round"
            />
            <path
              d="M50 15 L77 30 L72 68 L50 84 L28 68 L23 30 Z"
              fill="none"
              stroke="#ffffff"
              strokeOpacity="0.72"
              strokeWidth="1.6"
              strokeLinejoin="round"
            />
            {/* 4 diamond corner rivets */}
            <polygon points="50,11 53,14 50,17 47,14" fill="#ffffff" />
            <polygon points="79,28 82,31 79,34 76,31" fill="#e0f2fe" />
            <polygon points="21,28 24,31 21,34 18,31" fill="#e0f2fe" />
            <polygon points="50,83 53,86 50,89 47,86" fill="#bae6fd" />
            <path d="M50 8 L84 26 L50 48 L16 26 Z" fill={`url(#${gid}-sheen)`} />
          </>
        )}

        {/* Lv.5 Prism: Grand Sovereign Medallion + Floating Crown + Orbital Star Ring */}
        {clamped === 5 && (
          <>
            {/* Outer orbital star ring */}
            <circle cx="50" cy="52" r="43" fill="none" stroke={`url(#${gid}-g)`} strokeWidth="1.8" strokeDasharray="6 4" strokeOpacity="0.85" />
            <circle cx="11" cy="36" r="2.2" fill="#38bdf8" />
            <circle cx="89" cy="36" r="2.2" fill="#e879f9" />
            <circle cx="14" cy="70" r="2" fill="#34d399" />
            <circle cx="86" cy="70" r="2" fill="#fbbf24" />
            {/* Radiant prism bevel frame */}
            <path
              d="M50 15 L63 20 L76 23 L82 36 L88 49 L82 63 L76 76 L63 80 L50 88 L37 80 L24 76 L18 63 L12 49 L18 36 L24 23 L37 20 Z"
              fill={`url(#${gid}-g)`}
              stroke="#ffffff"
              strokeOpacity="0.65"
              strokeWidth="1.6"
              strokeLinejoin="round"
            />
            {/* Deep cosmic enamel core for vivid jewel contrast */}
            <circle cx="50" cy="51.5" r="29" fill={`url(#${gid}-core)`} stroke={`url(#${gid}-g)`} strokeWidth="2.4" />
            <circle cx="50" cy="51.5" r="24.5" fill="none" stroke="#ffffff" strokeOpacity="0.22" strokeWidth="1" />
            {/* Sovereign crown finial */}
            <path
              d="M36 16 L39 6 L45 12 L50 4 L55 12 L61 6 L64 16 Z"
              fill={`url(#${gid}-g)`}
              stroke="#ffffff"
              strokeOpacity="0.8"
              strokeWidth="1.1"
              strokeLinejoin="round"
            />
            <path d="M26 36 C38 24 62 24 74 36 C60 32 40 32 26 36 Z" fill={`url(#${gid}-sheen)`} />
          </>
        )}
      </svg>

      <span className="bcrest-ic" aria-hidden>
        {hiddenLocked ? <HelpCircle size={iconSize} /> : badgeCenterIcon(id, iconSize)}
      </span>

      {clamped >= 2 && <span className="bcrest-sheen" aria-hidden />}

      {showPips && clamped > 0 && size >= 40 && (
        <span className="bcrest-pips" aria-hidden>
          {Array.from({ length: clamped }, (_, i) => (
            <i key={i} />
          ))}
        </span>
      )}
    </div>
  );
}

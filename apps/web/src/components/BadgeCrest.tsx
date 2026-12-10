import { useId, useRef, type CSSProperties, type MouseEvent, type ReactNode } from "react";
import { HelpCircle } from "lucide-react";
import type { AchievementCategory } from "../api";
import { badgeArt, badgeCategory, FRAMES, type Motif } from "./achievements/art";

/** The badge's own glyph at a given pixel size (used by compact chips). */
export function badgeCenterIcon(id: string, size: number): ReactNode {
  const Icon = badgeArt(id).icon;
  return <Icon size={size} />;
}

export interface BadgeCrestProps {
  id: string;
  tier: number; // 0..5
  size?: number;
  hiddenLocked?: boolean;
  interactive?: boolean;
  /** Show the tier ribbon (roman numeral) under the crest. */
  showPips?: boolean;
  /** Override the frame family (defaults to the badge's own category). */
  category?: AchievementCategory;
  className?: string;
}

// Metal for the frame at each tier: highlight → body → shadow, plus edge ink.
const METAL: Record<number, { stops: string[]; edge: string }> = {
  1: { stops: ["#f8e1cb", "#d0905f", "#8a4a22"], edge: "#6b3716" },
  2: { stops: ["#ffffff", "#cdd5df", "#7a8798"], edge: "#4f5b6b" },
  3: { stops: ["#fff4bf", "#f3bb36", "#9c6006"], edge: "#7a4902" },
  4: { stops: ["#f1fbff", "#9fd8ff", "#5a83f2", "#3240aa"], edge: "#222f8a" },
  5: { stops: ["#38bdf8", "#818cf8", "#e879f9", "#fbbf24", "#34d399"], edge: "#ffffff" },
};
const ENAMEL_SAT = [0, 36, 46, 60, 68, 76];
const ROMAN = ["", "I", "II", "III", "IV", "V"];

/** Engraved background patterns, drawn in white and clipped to the enamel field. */
function MotifArt({ motif }: { motif: Motif }) {
  const els: ReactNode[] = [];
  switch (motif) {
    case "rays":
      for (let i = 0; i < 18; i++) {
        const t = (i / 18) * Math.PI * 2;
        els.push(<path key={i} d={`M50 50 L${50 + 48 * Math.cos(t - 0.06)} ${50 + 48 * Math.sin(t - 0.06)} L${50 + 48 * Math.cos(t + 0.06)} ${50 + 48 * Math.sin(t + 0.06)}Z`} fill="#fff" stroke="none" />);
      }
      break;
    case "rings":
      for (let r = 6; r <= 40; r += 6) els.push(<circle key={r} cx="50" cy="50" r={r} />);
      break;
    case "grid":
      for (let x = 14; x <= 86; x += 8) {
        els.push(<line key={`v${x}`} x1={x} y1="8" x2={x} y2="92" />);
        els.push(<line key={`h${x}`} x1="8" y1={x} x2="92" y2={x} />);
      }
      break;
    case "waves":
      for (let y = 22; y <= 84; y += 8)
        els.push(<path key={y} d={`M8 ${y} q 7 -5 14 0 t 14 0 t 14 0 t 14 0 t 14 0 t 14 0`} />);
      break;
    case "dots":
      for (let x = 14; x <= 86; x += 7)
        for (let y = 14; y <= 86; y += 7)
          els.push(<circle key={`${x}-${y}`} cx={x + ((y / 7) % 2) * 3.5} cy={y} r="1.1" fill="#fff" stroke="none" />);
      break;
    case "chevrons":
      for (let y = 10; y <= 96; y += 9) els.push(<path key={y} d={`M10 ${y + 8} L50 ${y} L90 ${y + 8}`} />);
      break;
    case "circuit":
      els.push(
        <path key="c1" d="M14 34 H34 L42 26 H60" />,
        <path key="c2" d="M86 40 H70 L62 48 V64 L54 72 H30" />,
        <path key="c3" d="M20 62 H36 L44 54" />,
        <path key="c4" d="M66 20 V30 L74 38 H88" />,
        <path key="c5" d="M40 86 V78 L48 70" />,
        <path key="c6" d="M72 80 L80 72 H90" />,
      );
      for (const [x, y] of [[60, 26], [30, 72], [44, 54], [88, 38], [48, 70], [14, 34], [66, 20], [90, 72], [20, 62]])
        els.push(<circle key={`n${x}${y}`} cx={x} cy={y} r="2" fill="#fff" stroke="none" />);
      break;
    case "stars":
      for (const [x, y, s] of [[24, 28, 4], [70, 22, 3], [80, 58, 4.5], [30, 72, 3.2], [56, 80, 2.6], [16, 50, 2.4], [62, 40, 2], [42, 18, 2.2], [86, 36, 2]])
        els.push(<path key={`${x}${y}`} d={`M${x} ${y - s} Q${x} ${y} ${x + s} ${y} Q${x} ${y} ${x} ${y + s} Q${x} ${y} ${x - s} ${y} Q${x} ${y} ${x} ${y - s}Z`} fill="#fff" stroke="none" />);
      break;
    case "petals":
      for (let i = 0; i < 8; i++)
        els.push(<ellipse key={i} cx="50" cy="30" rx="7" ry="17" transform={`rotate(${i * 45} 50 50)`} />);
      break;
    case "diagonal":
      for (let x = -40; x <= 100; x += 8) els.push(<line key={x} x1={x} y1="100" x2={x + 100} y2="0" />);
      break;
    case "orbit":
      for (let i = 0; i < 3; i++) els.push(<ellipse key={i} cx="50" cy="50" rx="38" ry="13" transform={`rotate(${i * 60 + 20} 50 50)`} />);
      els.push(<circle key="p1" cx="84" cy="38" r="2.4" fill="#fff" stroke="none" />, <circle key="p2" cx="22" cy="72" r="1.8" fill="#fff" stroke="none" />);
      break;
    case "hexes": {
      const h = (cx: number, cy: number) => {
        const r = 7;
        const pts = Array.from({ length: 6 }, (_, k) => `${cx + r * Math.cos((k * Math.PI) / 3)},${cy + r * Math.sin((k * Math.PI) / 3)}`);
        return `M${pts.join("L")}Z`;
      };
      for (let col = 0; col < 8; col++)
        for (let row = 0; row < 8; row++) {
          const cx = 10 + col * 10.5;
          const cy = 8 + row * 12.2 + (col % 2) * 6.1;
          els.push(<path key={`${col}-${row}`} d={h(cx, cy)} />);
        }
      break;
    }
    case "bars":
      [26, 44, 34, 58, 40, 64, 30, 50, 38].forEach((hgt, i) =>
        els.push(<rect key={i} x={13 + i * 8.4} y={86 - hgt} width="4.4" height={hgt} rx="1.4" fill="#fff" stroke="none" />),
      );
      break;
    case "spiral": {
      const pts: string[] = [];
      for (let i = 0; i <= 260; i++) {
        const t = i * 0.085;
        const r = 1.5 * t + 1;
        pts.push(`${(50 + r * Math.cos(t)).toFixed(2)},${(50 + r * Math.sin(t)).toFixed(2)}`);
      }
      els.push(<path key="s" d={`M${pts.join("L")}`} />);
      break;
    }
  }
  return (
    <g fill="none" stroke="#fff" strokeWidth="1.3" strokeLinecap="round" strokeLinejoin="round">
      {els}
    </g>
  );
}

/** Ornaments that grow with the tier: rivets, laurels, wings, crown and halo. */
function Ornaments({ tier, gid }: { tier: number; gid: string }) {
  const metal = `url(#${gid}-m)`;
  const edge = METAL[tier]?.edge ?? "#000";
  const out: ReactNode[] = [];
  if (tier >= 5) {
    // radiant halo behind everything
    const rays: ReactNode[] = [];
    for (let i = 0; i < 24; i++) {
      const t = (i / 24) * Math.PI * 2;
      const long = i % 2 === 0 ? 49 : 44;
      rays.push(
        <path
          key={i}
          d={`M${50 + 30 * Math.cos(t - 0.05)} ${50 + 30 * Math.sin(t - 0.05)} L${50 + long * Math.cos(t)} ${50 + long * Math.sin(t)} L${50 + 30 * Math.cos(t + 0.05)} ${50 + 30 * Math.sin(t + 0.05)}Z`}
        />,
      );
    }
    out.push(
      <g key="halo" className="bcrest-halo" fill={metal} opacity="0.55">
        {rays}
      </g>,
      <circle key="orbit" cx="50" cy="50" r="47" fill="none" stroke={metal} strokeWidth="1.1" strokeDasharray="2 4" opacity="0.9" />,
    );
  }
  if (tier >= 4) {
    // swept wings, three feathers a side
    const wing = (s: number) => (
      <g key={`w${s}`} transform={s < 0 ? "translate(100 0) scale(-1 1)" : undefined}>
        <path d="M22 40 C12 36 6 30 2 22 C8 25 14 27 21 28 Z" fill={metal} stroke={edge} strokeWidth="0.9" strokeLinejoin="round" />
        <path d="M21 49 C10 47 4 42 0 35 C7 37 14 38 21 38 Z" fill={metal} stroke={edge} strokeWidth="0.9" strokeLinejoin="round" />
        <path d="M22 58 C12 58 6 55 2 49 C9 50 15 50 21 48 Z" fill={metal} stroke={edge} strokeWidth="0.9" strokeLinejoin="round" />
      </g>
    );
    out.push(wing(1), wing(-1));
  }
  if (tier >= 3) {
    // laurel branches hugging the lower rim
    const leaves: ReactNode[] = [];
    for (let i = 0; i < 6; i++) {
      const t = Math.PI * (0.62 + i * 0.075);
      const x = 50 + 42 * Math.cos(t);
      const y = 50 + 42 * Math.sin(t);
      const deg = (t * 180) / Math.PI + 70;
      leaves.push(<ellipse key={`l${i}`} cx={x} cy={y} rx="2.4" ry="5.2" transform={`rotate(${deg} ${x} ${y})`} />);
      const x2 = 100 - x;
      leaves.push(<ellipse key={`r${i}`} cx={x2} cy={y} rx="2.4" ry="5.2" transform={`rotate(${-deg} ${x2} ${y})`} />);
    }
    out.push(
      <g key="laurel" fill={metal} stroke={edge} strokeWidth="0.7">
        {leaves}
      </g>,
    );
  }
  return <>{out}</>;
}

/**
 * A badge crest drawn from three layers of identity:
 *  - its category gives the frame silhouette (coin, nut, shield, compass, tablet, gear, quatrefoil, gem, pennant, starburst);
 *  - its own art gives the enamel hue, engraved motif and centre glyph;
 *  - its tier gives the metal (bronze → silver → gold → platinum → prism) and ornaments
 *    (rivets at II, laurels at III, wings at IV, crown and halo at V).
 */
export function BadgeCrest({ id, tier, size = 56, hiddenLocked = false, interactive = false, showPips = true, category, className = "" }: BadgeCrestProps) {
  const clamped = Math.max(0, Math.min(5, Math.round(tier)));
  const ref = useRef<HTMLDivElement>(null);
  const rawId = useId();
  const gid = "bc" + rawId.replace(/[^a-zA-Z0-9]/g, "");
  const art = badgeArt(id);
  const cat = hiddenLocked ? "secret" : (category ?? badgeCategory(id));
  const frame = FRAMES[cat];
  const locked = clamped === 0 || hiddenLocked;
  const scale = clamped >= 4 ? 0.82 : clamped === 3 ? 0.88 : 0.94;
  const Icon = hiddenLocked ? HelpCircle : art.icon;
  const iconSize = Math.max(10, Math.round(size * 0.3 * scale));
  const sat = ENAMEL_SAT[clamped];
  const hue = art.hue;
  const metal = METAL[clamped];
  const ribbon = showPips && clamped > 0 && size >= 40;

  const onMove = (e: MouseEvent<HTMLDivElement>) => {
    if (!interactive || !ref.current) return;
    const r = ref.current.getBoundingClientRect();
    const x = (e.clientX - r.left) / r.width;
    const y = (e.clientY - r.top) / r.height;
    ref.current.style.setProperty("--px", `${(x * 100).toFixed(1)}%`);
    ref.current.style.setProperty("--py", `${(y * 100).toFixed(1)}%`);
    ref.current.style.transform = `perspective(420px) rotateX(${((0.5 - y) * 16).toFixed(1)}deg) rotateY(${((x - 0.5) * 16).toFixed(1)}deg) scale(1.04)`;
  };
  const onLeave = () => {
    if (!interactive || !ref.current) return;
    ref.current.style.transform = "";
  };

  const tf = `translate(50 50) scale(${scale}) translate(-50 -50)`;
  const iconTop = 50 + (frame.cy - 50) * scale;

  return (
    <div
      ref={ref}
      className={`bcrest t-${clamped}${locked ? " locked" : ""}${interactive ? " interactive" : ""}${hiddenLocked ? " hidden-locked" : ""}${className ? " " + className : ""}`}
      style={{ "--s": `${size}px`, "--h": hue } as CSSProperties}
      onMouseMove={interactive ? onMove : undefined}
      onMouseLeave={interactive ? onLeave : undefined}
    >
      <svg className="bcrest-svg" viewBox="-4 -4 108 108" width={size} height={size} aria-hidden>
        <defs>
          {metal && (
            <linearGradient id={`${gid}-m`} x1="8%" y1="4%" x2="92%" y2="96%">
              {metal.stops.map((c, i) => (
                <stop key={i} offset={`${(i / (metal.stops.length - 1)) * 100}%`} stopColor={c} />
              ))}
            </linearGradient>
          )}
          <radialGradient id={`${gid}-e`} cx="38%" cy="30%" r="80%">
            {hiddenLocked ? (
              <>
                <stop offset="0%" stopColor="#3b3566" />
                <stop offset="100%" stopColor="#141226" />
              </>
            ) : locked ? (
              <>
                <stop offset="0%" stopColor="var(--raised)" />
                <stop offset="100%" stopColor="var(--sunken)" />
              </>
            ) : (
              <>
                <stop offset="0%" stopColor={`hsl(${hue} ${sat}% 66%)`} />
                <stop offset="55%" stopColor={`hsl(${hue} ${sat}% 44%)`} />
                <stop offset="100%" stopColor={`hsl(${hue} ${sat + 4}% ${clamped === 5 ? 18 : 27}%)`} />
              </>
            )}
          </radialGradient>
          <linearGradient id={`${gid}-s`} x1="0%" y1="0%" x2="100%" y2="100%">
            <stop offset="0%" stopColor="#fff" stopOpacity="0.55" />
            <stop offset="42%" stopColor="#fff" stopOpacity="0.08" />
            <stop offset="100%" stopColor="#fff" stopOpacity="0" />
          </linearGradient>
          <linearGradient id={`${gid}-g`} x1="0%" y1="0%" x2="100%" y2="0%">
            <stop offset="0%" stopColor="#fff" stopOpacity="0" />
            <stop offset="50%" stopColor="#fff" stopOpacity="0.7" />
            <stop offset="100%" stopColor="#fff" stopOpacity="0" />
          </linearGradient>
          <clipPath id={`${gid}-ci`}>
            <path d={frame.inner} />
          </clipPath>
          <clipPath id={`${gid}-co`}>
            <path d={frame.outer} />
          </clipPath>
        </defs>

        {!locked && <Ornaments tier={clamped} gid={gid} />}

        <g transform={tf}>
          {/* frame */}
          {locked ? (
            <path
              d={frame.outer}
              fill={hiddenLocked ? "#221d3d" : "var(--sunken)"}
              stroke={hiddenLocked ? "#6d5fd6" : "var(--border2)"}
              strokeWidth="2.2"
              strokeDasharray="4 3"
              strokeLinejoin="round"
            />
          ) : (
            <>
              <path d={frame.outer} fill={`url(#${gid}-m)`} stroke={metal.edge} strokeWidth="2" strokeLinejoin="round" strokeOpacity={clamped === 5 ? 0.85 : 1} />
              <path d={frame.outer} fill="none" stroke="#fff" strokeOpacity="0.45" strokeWidth="1.2" strokeLinejoin="round" transform="translate(50 50) scale(0.93) translate(-50 -50)" />
            </>
          )}

          {/* enamel field + engraved motif */}
          <path d={frame.inner} fill={`url(#${gid}-e)`} stroke={locked ? "none" : "rgba(0,0,0,.28)"} strokeWidth="1.2" />
          <g clipPath={`url(#${gid}-ci)`} opacity={locked ? (hiddenLocked ? 0.22 : 0.5) : 0.13 + clamped * 0.025} className={locked && !hiddenLocked ? "bcrest-motif-locked" : undefined}>
            <MotifArt motif={art.motif} />
          </g>
          {!locked && <path d={frame.inner} fill="none" stroke="#fff" strokeOpacity="0.35" strokeWidth="0.9" transform="translate(50 50) scale(0.94) translate(-50 -50)" />}

          {/* silver+: rivets */}
          {clamped >= 2 && !locked && (
            <g fill="#fff" fillOpacity="0.85" stroke={metal.edge} strokeWidth="0.6">
              <circle cx="50" cy={frame.rivets[0]} r="1.9" />
              <circle cx="50" cy={frame.rivets[1]} r="1.9" />
            </g>
          )}

          {/* sheen + moving glint (clipped to the frame) */}
          {!locked && (
            <g clipPath={`url(#${gid}-co)`}>
              <path d="M0 0 H100 V38 C70 30 30 30 0 46 Z" fill={`url(#${gid}-s)`} />
              {clamped >= 3 && <rect className="bcrest-glint" x="-60" y="-10" width="34" height="120" fill={`url(#${gid}-g)`} transform="rotate(18 50 50)" />}
            </g>
          )}
        </g>

        {/* prism: sovereign crown */}
        {clamped === 5 && (
          <g>
            <path d="M35 14 L37.5 3.5 L43.5 9.5 L50 1.5 L56.5 9.5 L62.5 3.5 L65 14 Z" fill={`url(#${gid}-m)`} stroke="#fff" strokeWidth="0.9" strokeLinejoin="round" />
            <circle cx="50" cy="5" r="1.4" fill="#fff" />
            <rect x="35" y="12.5" width="30" height="3.2" rx="1.2" fill={`url(#${gid}-m)`} stroke="#fff" strokeWidth="0.6" />
          </g>
        )}

        {/* tier ribbon */}
        {ribbon && (
          <g className="bcrest-ribbon">
            <path
              d="M30 86 H70 L74 91.5 L70 97 H30 L26 91.5 Z"
              fill={`url(#${gid}-m)`}
              stroke={clamped === 5 ? "#4c1d95" : metal.edge}
              strokeWidth="0.9"
              strokeLinejoin="round"
            />
            <text
              x="50"
              y="94.1"
              textAnchor="middle"
              fontSize="7.4"
              fontWeight="800"
              fill={clamped >= 4 ? "#fff" : metal.edge}
              stroke={clamped === 5 ? "#312e81" : undefined}
              strokeWidth={clamped === 5 ? "1.6" : undefined}
              paintOrder={clamped === 5 ? "stroke" : undefined}
              letterSpacing="0.8"
            >
              {ROMAN[clamped]}
            </text>
          </g>
        )}
      </svg>

      <span className="bcrest-ic" aria-hidden style={{ translate: `0 ${((iconTop - 50) / 1.08).toFixed(1)}%` }}>
        <Icon size={iconSize} strokeWidth={2.2} />
      </span>

      {clamped >= 2 && !hiddenLocked && <span className="bcrest-sheen" aria-hidden />}
    </div>
  );
}

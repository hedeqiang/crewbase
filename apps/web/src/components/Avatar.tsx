import { MessageSquare, RefreshCw } from "lucide-react";
import type { CSSProperties, ReactNode } from "react";
import profileAvatar from "../assets/profile-avatar.svg";
import { watchEyes } from "../lib/avatarGaze";
import { AvatarFace } from "./AvatarFace";
import type { Activity } from "../lib/agentActivity";
import type { AgentView, ModelRef } from "../api";
import { activeModel, activityLabel, providerName, sameRef, shortModel, statusTone } from "../format";
import { useAgentActivity, useLiveModelState, useStore } from "../store";
import { t } from "../i18n";
import { hasMark, markName, modelMaker, useMarkSvg, useScopedSvg, vendorFamily } from "./ProviderMark";
import { BASE_COLORS, BASE_FACES, BASE_SHAPES, COLORS, FACES, SHAPES, type ClassicShape, type Face, type Shape } from "../lib/avatarLooks";
import { BODIES } from "./AvatarBodies";

export { COLORS, FACES, SHAPES, type Shape, type Face };

/** A stable colour for a channel: any identity colour but the grey. */
export function channelColor(id: string): string {
  const cs = BASE_COLORS.filter((c) => c !== "#9b9ba3" && c !== "#d8b98a");
  let h = 0;
  for (const c of id) h = (h * 31 + c.charCodeAt(0)) >>> 0;
  return cs[h % cs.length];
}

/** Stable fallback colour for agents created without one. */
export function colorFor(id: string): string {
  let h = 0;
  for (const c of id) h = (h * 31 + c.charCodeAt(0)) >>> 0;
  return BASE_COLORS[h % BASE_COLORS.length];
}

// Shape outlines on a 40-unit grid: Crewbase's own "crew" set of coloured
// creatures with round eyes (no borrowed mascots).
const PATHS: Record<ClassicShape, string> = {
  sq: "M12 2h16a10 10 0 0 1 10 10v16a10 10 0 0 1-10 10H12A10 10 0 0 1 2 28V12A10 10 0 0 1 12 2z",
  circle: "M20 2a18 18 0 1 1 0 36a18 18 0 1 1 0-36z",
  blob: "M6 36C3 36 2 34 2 31C2 14 14 2 31 2C34 2 36 3 36 6C36 25 25 36 6 36z",
  pill: "M14 7h12a13 13 0 0 1 0 26H14a13 13 0 0 1 0-26z",
  diamond: "M17.2 3.6a4 4 0 0 1 5.6 0l13.6 13.6a4 4 0 0 1 0 5.6L22.8 36.4a4 4 0 0 1-5.6 0L3.6 22.8a4 4 0 0 1 0-5.6z",
  hex: "M13 3.5h14a4 4 0 0 1 3.5 2l7 12.5a4 4 0 0 1 0 4l-7 12.5a4 4 0 0 1-3.5 2H13a4 4 0 0 1-3.5-2l-7-12.5a4 4 0 0 1 0-4l7-12.5a4 4 0 0 1 3.5-2z",
  tri: "M16.6 5a4 4 0 0 1 6.8 0l14 24a4 4 0 0 1-3.4 6H6a4 4 0 0 1-3.4-6z",
  // a drop leaning on its point (top right)
  drop: "M20 38C10 38 3 31 3 22C3 12 11 3 33 3C36 3 37 4 37 7C37 29 28 38 20 38z",
  shield: "M20 2.5l14 5a3 3 0 0 1 2 2.8V19c0 9.5-6.6 16.2-15.1 18.8a3 3 0 0 1-1.8 0C10.6 35.2 4 28.5 4 19V10.3a3 3 0 0 1 2-2.8z",
  oct: "M14 2h12a4 4 0 0 1 2.8 1.2l8 8A4 4 0 0 1 38 14v12a4 4 0 0 1-1.2 2.8l-8 8A4 4 0 0 1 26 38H14a4 4 0 0 1-2.8-1.2l-8-8A4 4 0 0 1 2 26V14a4 4 0 0 1 1.2-2.8l8-8A4 4 0 0 1 14 2z",
  // four round petals around a centre
  flower: "M20 2a8 8 0 0 1 8 8a8 8 0 0 1 0 20a8 8 0 0 1-16 0a8 8 0 0 1 0-20a8 8 0 0 1 8-8z",
  // a soft four-pointed spark
  spark: "M20 1.5c1.6 0 2.4 1.2 3 3.2l2.4 7.9l7.9 2.4c2 .6 3.2 1.4 3.2 3s-1.2 2.4-3.2 3l-7.9 2.4l-2.4 7.9c-.6 2-1.4 3.2-3 3.2s-2.4-1.2-3-3.2l-2.4-7.9l-7.9-2.4c-2-.6-3.2-1.4-3.2-3s1.2-2.4 3.2-3l7.9-2.4l2.4-7.9c.6-2 1.4-3.2 3-3.2z",
  // a ticket: a rounded rectangle notched on both sides
  ticket: "M8 6h24a4 4 0 0 1 4 4v6a4 4 0 0 0 0 8v6a4 4 0 0 1-4 4H8a4 4 0 0 1-4-4v-6a4 4 0 0 0 0-8v-6a4 4 0 0 1 4-4z",
  // a round head with two pointed ears
  cat: "M6.2 13.6L7.6 4.6c.3-1.9 2.2-2.6 3.6-1.4L17 8.6h6l5.8-5.4c1.4-1.2 3.3-.5 3.6 1.4l1.4 9C36.4 16.6 38 20.2 38 24c0 8.6-8 13.5-18 13.5S2 32.6 2 24c0-3.8 1.6-7.4 4.2-10.4z",
  // a little ghost with a wavy hem
  ghost: "M4 18a16 16 0 0 1 32 0v16.5c0 1.6-1.8 2.4-3 1.4l-2.6-2.2a2 2 0 0 0-2.6 0l-2.5 2.2a2 2 0 0 1-2.6 0l-2.4-2.2a2 2 0 0 0-2.6 0l-2.5 2.2a2 2 0 0 1-2.6 0l-2.6-2.2a2 2 0 0 0-2.6 0L7 35.9c-1.2 1-3 .2-3-1.4z",
  cloud: "M11 35a9 9 0 0 1-1.6-17.9A11 11 0 0 1 30.4 14A8.6 8.6 0 0 1 29.6 35z",
  bean: "M14 3c7 0 10 4.4 12.4 7.6c2.2 2.9 6.2 4.3 8.8 8C38.8 24 37 37 20 37S1.6 29.6 3 19.6C4.2 10.4 7.6 3 14 3z",
  // five points, rounded by a stroke of the body colour
  star: "M20 6.5L24 16L34.3 16.9L26.5 23.6L28.8 33.6L20 28.3L11.2 33.6L13.5 23.6L5.7 16.9L16 16z",
};
/** Shapes drawn with a rounding stroke. */
const STROKED: Partial<Record<Shape, number>> = { star: 4.5 };


/** Readable ink on an identity colour. */
/** The colour your bubbles (and the send button) take in a conversation:
 *  a channel's own colour, a chat's, else the agent's. */
export function bubbleColor(agent: { id: string; kind?: string; color?: string }, channel?: { id: string } | null): string {
  return channel ? channelColor(channel.id) : agent.kind === "chat" ? channelColor(agent.id) : agent.color || colorFor(agent.id);
}

/** CSS variables for the bubble colour, unless bubbles are neutral grey. */
export function bubbleVars(bubbles: string, color: string): Record<string, string> | undefined {
  return bubbles === "neutral" ? undefined : { "--ac": color, "--ac-ink": ink(color) };
}

export function ink(hex: string, threshold = 0.45): string {
  const m = /^#?([0-9a-f]{6})$/i.exec(hex);
  if (!m) return "#fff";
  const n = parseInt(m[1], 16);
  const [r, g, b] = [(n >> 16) & 255, (n >> 8) & 255, n & 255].map((v) => {
    const c = v / 255;
    return c <= 0.03928 ? c / 12.92 : ((c + 0.055) / 1.055) ** 2.4;
  });
  return 0.2126 * r + 0.7152 * g + 0.0722 * b > threshold ? "#141414" : "#fff";
}

/** First visible character of a name (CJK-safe), upper-cased. */
export function monogram(name?: string): string {
  const ch = Array.from((name ?? "").trim())[0] ?? "";
  return ch.toUpperCase();
}

// Eyes: every badge is a little crew member. Pupils follow the pointer
// (one shared listener), eyes blink now and then (staggered per name) and
// squint happily while pressed. Small badges keep still eyes.
const EYE_Y: Partial<Record<Shape, number>> = { tri: 24, blob: 20, drop: 22, shield: 18.5, pill: 20, cat: 22, ghost: 17.5, cloud: 23, bean: 20, star: 21 };
const EYE_GAP: Partial<Record<Shape, number>> = { tri: 5, pill: 6, spark: 4.6, flower: 5.2, diamond: 5.2, star: 4.4, cloud: 5.4 };

function seed(s: string): number {
  let h = 0;
  for (const c of s) h = (h * 33 + c.charCodeAt(0)) >>> 0;
  return h;
}

type CharacterProps = {
  color: string; shape?: string; face?: string; size?: number; title?: string; name?: string;
  animated?: boolean; activity?: Activity;
};

export function AvatarRaw({ color, shape, face, size = 30, title, name, animated = true, activity = "idle" }: CharacterProps) {
  const sh: Shape = SHAPES.includes(shape as Shape) ? (shape as Shape) : "sq";
  const fc: Face = FACES.includes(face as Face) ? (face as Face) : "eyes";
  const tracked = animated && size >= 24 && activity === "idle";
  const body = Object.hasOwn(BODIES, sh) ? BODIES[sh as keyof typeof BODIES] : undefined;
  const ey = body?.y ?? EYE_Y[sh] ?? 19.5;
  const gap = body?.gap ?? EYE_GAP[sh] ?? 5.8;
  // A mushroom's stem has a light wash over the selected colour.
  const sclera = ink(color, sh === "shroom" ? 0.065 : body ? 0.30 : 0.45);
  const pupil = sclera === "#fff" ? "#141414" : "#fff";
  // blink rhythm differs per agent so a list does not blink in unison
  const n = seed(name || color + sh);
  const style = { "--s": `${size}px`, "--blink": `${4 + (n % 5)}s`, "--blinkd": `${(n % 37) / 10}s` } as CSSProperties;
  const happy = <path className="happy" d="M-3.2 1.2 Q0 -3.4 3.2 1.2" fill="none" stroke={sclera} strokeWidth="2" strokeLinecap="round" />;
  const roundEye = (
    <>
      <ellipse rx="3.6" ry="4.4" fill={sclera} />
      <circle className="pupil" r="1.9" fill={pupil} />
      <circle className="glint" r=".65" cx=".9" cy="-1.4" fill={sclera} />
    </>
  );
  const pair = (open: ReactNode, g = gap, right = open) =>
    [-g, g].map((dx) => (
      <g key={dx} className="eye" transform={`translate(${20 + dx} ${ey})`}>
        <g className="open">{dx > 0 ? right : open}</g>
        {happy}
      </g>
    ));
  const mouth = (d: string) => (
    <path transform={`translate(20 ${ey + 6})`} d={d} stroke={sclera} strokeWidth="1.9" fill="none" strokeLinecap="round" />
  );
  let eyes: ReactNode;
  let extra: ReactNode = null;
  switch (fc) {
    case "dots":
      eyes = pair(<circle className="pupil" r="2.3" fill={sclera} />, gap - 0.4);
      extra = [-1, 1].map((k) => <ellipse key={k} cx={20 + k * (gap + 3.6)} cy={ey + 4.2} rx="2.4" ry="1.5" fill="#ff6f91" opacity=".55" />);
      break;
    case "smile":
    case "wink":
      eyes = fc === "smile" ? pair(roundEye) : pair(roundEye, gap,
        <path d="M3 -2L-2 0L3 2" fill="none" stroke={sclera} strokeWidth="2.4" strokeLinejoin="round" strokeLinecap="round" />);
      extra = mouth("M-3.4 .2Q0 3.4 3.4 .2");
      break;
    case "laugh":
      eyes = pair(<path d="M-3 0Q0 -5 3 0" stroke={sclera} fill="none" strokeWidth="2.4" strokeLinecap="round" />);
      extra = <g transform={`translate(20 ${ey})`}>
        <path fill="#311d36" d="M-5 3H5C5 11-5 11-5 3" />
        <path fill="#ff7393" d="M-3.6 7Q0 4 3.6 7Q0 11-3.6 7" />
      </g>;
      break;
    case "love":
      eyes = pair(<path fill={sclera} d="M0 4C-9-2-3-7 0-3C3-7 9-2 0 4" />);
      extra = mouth("M-2 0Q0 2 2 0");
      break;
    case "stars":
      eyes = pair(<path fill={sclera} d="M0-5L1.6-1.7L4.8-.4L1.6 1.2L0 5L-1.6 1.2L-4.8-.4L-1.6-1.7Z" />);
      extra = mouth("M-2.5 0Q0 2.4 2.5 0");
      break;
    case "cool":
      eyes = pair(<>
        <path d="M-5-3H5L4 2Q3 5-2 4Q-5 4-5-3" fill="#211e38" />
        <path d="M-2 1L.6-1.6M.8 2L3-.2" stroke="#82ebff" strokeWidth="1.2" />
      </>, 5.4);
      extra = <g transform={`translate(20 ${ey})`}><path d="M-11-3H11V-1H-11" fill="#211e38" /><path d="M-2 7Q1 8 4 5.5" stroke={sclera} strokeWidth="1.9" strokeLinecap="round" fill="none" /></g>;
      break;
    case "kitty":
      eyes = pair(<ellipse className="pupil" rx="2.2" ry="2.8" fill={sclera} />);
      extra = mouth("M-4-1Q-3 2 0-1Q3 2 4-1");
      break;
    case "awe":
      eyes = pair(roundEye);
      extra = <ellipse cx="20" cy={ey + 6} rx="1.9" ry="2.4" fill={sclera} />;
      break;
    case "glasses":
      eyes = pair(roundEye);
      extra = (
        <g fill="none" stroke={sclera} strokeWidth="1.5" opacity=".9">
          <circle cx={20 - gap} cy={ey} r="5.4" />
          <circle cx={20 + gap} cy={ey} r="5.4" />
          <path d={`M${20 - gap + 5.4} ${ey - 0.6} Q20 ${ey - 2.2} ${20 + gap - 5.4} ${ey - 0.6}`} />
        </g>
      );
      break;
    case "sleepy":
      eyes = pair(
        <>
          {roundEye}
          <path d="M-4.1 .2A4 4.8 0 0 1 4.1 .2z" fill={color} />
          <path d="M-3.9 .2H3.9" stroke={sclera} strokeWidth="1.3" strokeLinecap="round" />
        </>,
      );
      break;
    case "visor":
      extra = <rect x={20 - gap - 5.2} y={ey - 4} width={2 * gap + 10.4} height="8" rx="4" fill="#141414" opacity=".88" />;
      eyes = pair(<circle className="pupil" r="1.9" fill="#8ff3ff" />);
      break;
    case "cyclops":
      eyes = (
        <g className="eye" transform={`translate(20 ${ey})`}>
          <g className="open">
            <ellipse rx="5.6" ry="6.2" fill={sclera} />
            <circle className="pupil" r="2.8" fill={pupil} />
            <circle className="glint" r=".9" cx="1.3" cy="-2" fill={sclera} />
          </g>
          <path className="happy" d="M-4.6 1.6 Q0 -4.6 4.6 1.6" fill="none" stroke={sclera} strokeWidth="2.2" strokeLinecap="round" />
        </g>
      );
      break;
    default:
      eyes = pair(roundEye);
  }
  if (activity !== "idle") {
    eyes = <AvatarFace activity={activity} face={fc} gap={gap} y={ey} color={color} ink={sclera} pupil={pupil} />;
    if (fc !== "visor" && fc !== "glasses" && fc !== "dots") extra = null;
  }
  const sw = STROKED[sh];
  return (
    <svg
      ref={tracked ? watchEyes : undefined}
      className={tracked ? "av eyed" : "av"}
      data-activity={activity === "idle" ? undefined : activity}
      width={size}
      height={size}
      viewBox="0 0 40 40"
      role={title ? "img" : undefined}
      aria-label={title}
      aria-hidden={title ? undefined : true}
      style={style}
    >
      {title && <title>{title}</title>}
      <g className="avb">
        {body ? <g fill={color}>{body.art}</g> :
          <path d={PATHS[sh as ClassicShape]} fill={color} stroke={sw ? color : undefined} strokeWidth={sw} strokeLinejoin="round" />}
        {fc === "visor" && extra}
        <g className="eyes">{eyes}</g>
        {fc !== "visor" && extra}
      </g>
    </svg>
  );
}

/** Deterministic colourful creature avatar for a historical/deleted agent. */
export function FallbackAvatar({ id, name, size = 18 }: { id: string; name?: string; size?: number }) {
  const h = seed(id || name || "agent");
  const palette = BASE_COLORS.filter((c) => c !== "#9b9ba3");
  const color = palette[h % palette.length];
  const shape = BASE_SHAPES[(h >>> 4) % BASE_SHAPES.length];
  const face = BASE_FACES[(h >>> 9) % BASE_FACES.length];
  return <AvatarRaw color={color} shape={shape} face={face} size={size} name={name || id} />;
}

/** The model an agent is running on now: a failover it is still on
 *  (features/router keeps it until a new task), else the first usable
 *  model of its order (activeModel skips disabled models). */
export function useLiveModel(agent?: AgentView): ModelRef | null {
  const models = useStore((s) => s.models);
  const live = useLiveModelState(agent?.id);
  if (!agent) return null;
  const first = agent.models?.[0];
  if (live?.switched && first && live.first === `${first.provider}/${first.model}` && agent.models?.some((r) => sameRef(r, live.ref))) return live.ref;
  return activeModel(models, agent) ?? live?.ref ?? null;
}

/** The vendor mark (icon key) of who made a model; undefined when none is known. */
export function modelMark(ref: ModelRef | null | undefined): string | undefined {
  if (!ref) return undefined;
  const k = modelMaker(ref.provider, ref.model);
  return k && k !== "mono" && hasMark(k) ? k : undefined;
}

/** A vendor mark worn as an avatar: the logo as it is, on a neutral tile the
 *  size and corner of a character avatar, so lists stay aligned. Without a
 *  mark: the provider's (or name's) first letter on the same tile. */
export function VendorTile({ icon, size = 30, letter, title, auto = false }: { icon?: string; size?: number; letter?: string; title?: string; auto?: boolean }) {
  const svg = useScopedSvg(useMarkSvg(icon));
  return (
    <span
      className={"av vav" + (size < 22 ? " xs" : "") + (auto ? " auto" : "")}
      style={{ "--s": `${size}px` } as CSSProperties}
      role={title ? "img" : undefined}
      aria-label={title}
      aria-hidden={title ? undefined : true}
      title={title}
    >
      <span className="vavt">
        {svg ? <span className="vavm" dangerouslySetInnerHTML={{ __html: svg }} /> : <span className="vavl">{letter || "?"}</span>}
      </span>
      {auto && (
        <span className="vauto" aria-hidden>
          <RefreshCw strokeWidth={2.6} />
        </span>
      )}
    </span>
  );
}

/** An agent's look as stored (and as a new agent's draft has it). */
export type Look = {
  color?: string;
  shape?: string;
  face?: string;
  avatar?: string;
  vendor?: string;
}

/** A look not yet saved (the 新建 Agent form): the character, or the vendor
 *  mark of the model it will run on. */
export function LookAvatar({ look, model, size = 30, name }: { look: Look; model?: ModelRef | null; size?: number; name?: string }) {
  if (look.avatar !== "vendor") return <AvatarRaw color={look.color || COLORS[0]} shape={look.shape} face={look.face} size={size} name={name} />;
  const icon = look.vendor || modelMark(model);
  return <VendorTile icon={icon} size={size} letter={model ? providerName(model.provider).charAt(0).toUpperCase() : monogram(name)} />;
}

function AvatarStatusWrap({ agent, size, status, mismatch = "", children }: {
  agent: AgentView; size: number; status: boolean; mismatch?: string;
  children: ReactNode | ((activity: Activity) => ReactNode);
}) {
  const phase = useAgentActivity(agent);
  const content = typeof children === "function" ? children(phase) : children;
  const tone = !status ? "idle" : phase === "waiting" ? "wait" : statusTone(agent.status);
  // idle is the normal state: no dot, so a list of resting agents stays calm
  if (tone === "idle" && !mismatch) return <>{content}</>;
  const dot = Math.max(8, Math.round(size * 0.36));
  const mm = Math.min(10, Math.max(6, Math.round(size * 0.22)));
  return (
    <span className={"avw " + tone} title={mismatch || undefined}>
      {content}
      {mismatch && <span className="mmd" style={{ width: mm, height: mm }} aria-label={mismatch} role="img" />}
      {tone !== "idle" && <span className={`sd ${tone}`} style={{ width: dot, height: dot }} />}
    </span>
  );
}

function VendorAvatar({ agent, size, status }: { agent: AgentView; size: number; status: boolean }) {
  const models = useStore((s) => s.models);
  const live = useLiveModel(agent);
  const liveKey = modelMark(live);
  const icon = agent.vendor || liveKey;
  const model = live ? shortModel(models, live) : "";
  // a fixed mark of another maker than the model in use says so
  const mismatch = agent.vendor && liveKey && vendorFamily(agent.vendor) !== vendorFamily(liveKey) ? t("av.mismatch", { mark: markName(agent.vendor), model }) : "";
  const title = mismatch || (model ? t(agent.vendor ? "av.fixedTitle" : "av.followTitle", { model, mark: agent.vendor ? markName(agent.vendor) : "" }) : undefined);
  const raw = <VendorTile icon={icon} size={size} title={title} letter={live ? providerName(live.provider).charAt(0).toUpperCase() : monogram(agent.name)} />;
  if (!status && !mismatch) return raw;
  return (
    <AvatarStatusWrap agent={agent} size={size} status={status} mismatch={mismatch}>
      {raw}
    </AvatarStatusWrap>
  );
}

export function Avatar({ agent, size = 30, status = false, animated = status || size >= 48 }: { animated?: boolean; agent?: AgentView; size?: number; status?: boolean }) {
  const vendorStyle = (agent?.avatar === "vendor" && agent.kind !== "chat") || (agent?.kind === "chat" && !!agent.localAgent);
  if (vendorStyle && agent) return <VendorAvatar agent={agent} size={size} status={status} />;
  let raw: ReactNode;
  if (agent?.kind === "chat") {
    // blank chats have no persona: a neutral speech-bubble tile
    raw = (
      <span
        className="chatav"
        style={{ width: size, height: size, borderRadius: Math.round(size * 0.3), ["--c" as string]: channelColor(agent.id) } as CSSProperties}
        aria-hidden
      >
        <MessageSquare size={Math.round(size * 0.5)} strokeWidth={2.2} />
      </span>
    );
  } else {
    const color = agent?.color || colorFor(agent?.id ?? "?");
    if (agent && animated && size >= 24) {
      return (
        <AvatarStatusWrap agent={agent} size={size} status={status}>
          {(activity) => (
            <AvatarRaw color={color} shape={agent.shape} face={agent.face} size={size} name={agent.name}
              activity={activity} title={activity === "idle" ? undefined : activityLabel(activity)} />
          )}
        </AvatarStatusWrap>
      );
    }
    raw = <AvatarRaw color={color} shape={agent?.shape} face={agent?.face} size={size} name={agent?.name} animated={animated} />;
  }
  if (!status || !agent) return raw;
  return (
    <AvatarStatusWrap agent={agent} size={size} status={status}>
      {raw}
    </AvatarStatusWrap>
  );
}

export function MeAvatar({ size }: { size: number }) {
  return <img className="av" src={profileAvatar} width={size} height={size} alt="" draggable={false} />;
}

/** Shared channels distinguish people by initial and a stable colour. */
export function MemberAvatar({ name, size }: { name: string; size: number }) {
  let h = 0;
  for (const ch of name) h = (h * 31 + (ch.codePointAt(0) ?? 0)) >>> 0;
  const tint = `var(--cat-${(h % 7) + 1})`;
  return (
    <span className="av member-av" style={{ "--s": `${size}px`, background: tint } as CSSProperties} aria-hidden>
      {Array.from(name)[0] ?? "•"}
    </span>
  );
}

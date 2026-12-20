import type { Activity } from "../lib/agentActivity";
import type { Face } from "./Avatar";

type Props = {
  activity: Exclude<Activity, "idle">;
  face: Face;
  gap: number;
  y: number;
  color: string;
  ink: string;
  pupil: string;
};

/** Draw the expression on the character's own 40-unit face grid. Keep the
 * glasses, visor and single-eye silhouettes identifiable at sidebar size. */
export function AvatarFace({ activity, face, gap, y, color, ink, pupil }: Props) {
  const single = face === "cyclops";
  const visor = face === "visor";
  const dots = face === "dots";
  const thinking = activity === "thinking";
  const waiting = activity === "waiting";
  const focused = activity === "executing";
  const writing = activity === "writing";
  const failed = activity === "failed";
  const resting = activity === "paused";
  const eyeColor = visor ? "#8ff3ff" : ink;
  const width = single ? 5.6 : dots || visor ? 2.65 : 3.6;
  const height = focused ? 2.5 : waiting ? 4.9 : writing || face === "sleepy" ? 3.2 : 4.2;
  const mouthY = y + (single ? (waiting ? 9.2 : 7.8) : 6.8);
  const browY = single || face === "glasses" ? -8.1 : -6.5;
  return (
    <>
      <g className="av-look">
        {(single ? [0] : [-1, 1]).map((side) => (
          <g key={side} transform={`translate(${20 + side * gap} ${y})`}>
            {failed || resting ? (
              <path
                d={resting ? "M-3 0 Q0 2 3 0" : single ? "M-3 -3L3 3M-3 3L3 -3" : "M-2 -2.8L2 0L-2 2.8"}
                transform={side === 1 ? "scale(-1 1)" : undefined}
                fill="none" stroke={eyeColor} strokeWidth="2.25" strokeLinecap="round" strokeLinejoin="round"
              />
            ) : (
              <>
                <g transform={`rotate(${focused ? -side * 16 : 0})`}>
                  <ellipse rx={width} ry={height * (single ? 1.28 : dots || visor ? .78 : 1)} fill={eyeColor} />
                  {!dots && !visor && (
                    <g transform={`translate(${thinking ? 1.3 : 0} ${thinking ? -1.6 : writing ? 1.2 : .25})`}>
                      <circle r={single ? 2.65 : focused ? 1.6 : 1.95} fill={pupil} />
                      <circle r=".7" cx=".7" cy="-1" fill={ink} />
                    </g>
                  )}
                </g>
                {waiting && <path d={`M-2.6 ${browY}q2.6 -1.6 5.2 0`} fill="none" stroke={ink} strokeWidth="1.55" strokeLinecap="round" />}
              </>
            )}
          </g>
        ))}
      </g>
      <g transform={`translate(20 ${mouthY})`} stroke={ink} strokeWidth="1.9" strokeLinecap="round" fill="none">
        {waiting ? <ellipse rx="1.6" ry="1.8" fill={ink} stroke="none" /> :
          <path d={failed ? "M-3.3 1Q0 -2.8 3.3 1" : writing ? "M-3 0Q0 3 3 0" : thinking ? "M-2 0l3 -1" : "M-2 0h4"} />}
      </g>
      {thinking && (
        <g fill={ink} stroke={color} strokeWidth="1.4">
          <circle cx="25.5" cy="9.5" r="1.55" />
          <circle cx="30.5" cy="6.5" r="2.2" />
          <circle cx="36.5" cy="3.9" r="3" />
        </g>
      )}
    </>
  );
}

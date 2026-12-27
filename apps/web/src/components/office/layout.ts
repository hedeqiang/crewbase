import type { AgentView } from "../../api/types";

export const zones = ["work", "coffee", "rest", "gym", "play"] as const;
export type Zone = typeof zones[number];
export type View = Zone | "all";
export type Member = Pick<AgentView, "id" | "name" | "status" | "role" | "session"> & { color: string };
export type Occupant = Member & { zone: Zone; seat: number; floor: number };

// Each additional floor repeats the same plan, so no two avatars ever share a seat.
const capacity = { work: 4, coffee: 2, rest: 2, gym: 2, play: 2 };
const breaks: Zone[] = ["coffee", "rest", "gym", "play"];

export function placeMembers(members: Member[], choices: ReadonlyMap<string, Zone>, demo: boolean, cycle: number): Occupant[] {
  const count = { work: 0, coffee: 0, rest: 0, gym: 0, play: 0 };
  let idle = 0;
  return members.map((member) => {
    const choice = choices.get(member.id);
    let zone: Zone;
    if (demo && choice) zone = choice;
    else if (member.status === "paused") zone = "rest";
    else if (member.status !== "idle") zone = "work";
    else {
      zone = choice ?? breaks[(idle + cycle) % breaks.length];
      idle++;
    }
    const i = count[zone]++;
    return { ...member, zone, seat: i % capacity[zone], floor: Math.floor(i / capacity[zone]) };
  });
}

import { t } from "../../i18n.ts";
import type { Area, Zone, Member } from "./layout";

const cast = [
  ["Nova", "dev", "#4289ff"], ["Mochi", "design", "#ff8099"], ["Latte", "writer", "#ffad26"],
  ["Ollie", "research", "#47c9a7"], ["Bolt", "ops", "#ff7346"], ["Pixel", "data", "#9974f4"],
  ["Echo", "host", "#5588ff"], ["Sage", "lead", "#ff975d"], ["Milo", "ops", "#38b67c"],
  ["Coco", "design", "#df658d"], ["Finn", "dev", "#f06547"], ["Luna", "data", "#a267ec"],
] as const;

export const scenes = ["everyday", "sprint", "standup", "podcast", "break", "lunch"] as const;
export type Scene = typeof scenes[number];
const seating: Record<Scene, Zone[]> = {
  sprint: cast.map(() => "work"),
  everyday: ["work", "work", "coffee", "rest", "gym", "play", "studio", "meet", "garden", "meet", "work", "work"],
  lunch: ["work", "work", "coffee", "rest", "work", "play", "studio", "meet", "garden", "meet", "work", "work"],
  standup: ["meet", "meet", "studio", "meet", "coffee", "work", "work", "meet", "garden", "play", "work", "work"],
  podcast: ["work", "studio", "coffee", "rest", "gym", "work", "studio", "meet", "garden", "meet", "work", "work"],
  break: ["play", "garden", "coffee", "rest", "gym", "play", "coffee", "rest", "garden", "gym", "studio", "studio"],
};
export const cameras: Record<Scene, Area> = { everyday: "all", sprint: "work", standup: "meet", podcast: "studio", break: "all", lunch: "all" };

export function exampleCast(): Member[] {
  return cast.map(([id, role, color]) => ({ id, name: id, color, status: "idle", session: "", role: t(`office.${role}`) }));
}

export function sceneChoices(scene: Scene) {
  return new Map<string, Zone>(cast.map(([id], i) => [id, seating[scene][i]]));
}

import { useMemo } from "react";
import { refString, type AgentView, type ModelRef } from "../api";
import { GPT_PREFERENCE, allModels } from "../format";
import { teamMode, useStore } from "../store";
import type { Starter, TemplatePlan } from "../lib/agentTemplates";
import { randomCharacter } from "../lib/avatarLooks";

export type SetupTarget = Pick<AgentView, "id" | "session" | "workspace" | "team">;

export interface Draft {
  editing?: boolean;
  starter?: Starter;
  pending?: { target: SetupTarget; plan: TemplatePlan; error: string };
  name: string;
  role: string;
  desc: string;
  color: string;
  shape: string;
  face: string;
  /** "" the character above, "vendor" a model's mark (vendor "" = follow the model) */
  avatar: string;
  vendor: string;
  mode: "ask" | "sandbox";
  sharedWorkspace: string;
  folder: string;
  model: ModelRef | null;
  effort: string;
  localAgent: string;
}

export function emptyDraft({ color, shape, face } = randomCharacter()): Draft {
  return { name: "", role: "", desc: "", color, shape, face, avatar: "", vendor: "", mode: teamMode("sandbox"), sharedWorkspace: "", folder: "", model: null, effort: "", localAgent: "" };
}

export function usePreferredModel(): ModelRef | null {
  const models = useStore((s) => s.models);
  const settingsDefault = useStore((s) => s.profile.defaultModels)?.[0];
  return useMemo(() => {
    const pool = allModels(models);
    if (settingsDefault) {
      const hit = pool.find((m) => refString(m.ref) === settingsDefault || refString({ ...m.ref, effort: undefined }) === settingsDefault.split("@")[0]);
      if (hit) return hit.ref;
    }
    for (const want of ["claude-opus-5-6", "claude-opus-5-5", "claude-sonnet-5-6", "claude-sonnet-5-5", ...GPT_PREFERENCE, "deepseek-v4-pro", "deepseek-flash"]) {
      const hit = pool.find(({ ref }) => (want.startsWith("claude-") ? ref.model.replaceAll(".", "-") : ref.model).includes(want));
      if (hit) return hit.ref;
    }
    return pool[0]?.ref ?? null;
  }, [models, settingsDefault]);
}

import type { ProviderView } from "../api/types";

export const comfyID = "comfyui";
export type ComfyPhase = "idle" | "engine" | "deps" | "weights" | "starting" | "running" | "stopping" | "external" | "busy";
export interface ComfyStatus {
  phase: ComfyPhase;
  failed?: ComfyPhase;
  installed: boolean;
  uv: boolean;
  downloaded: number;
  totalBytes: number;
  model: string;
  modelName: string;
  endpoint: string;
}

export function connected(phase: ComfyPhase) {
  return phase === "running" || phase === "external";
}

export function installing(phase: ComfyPhase) {
  return phase === "engine" || phase === "deps" || phase === "weights";
}

// Keep the management row scoped to Settings. An offline engine must never
// become a candidate for chat, routing or tool dispatch.
export function settingsProviders(providers: ProviderView[], status?: ComfyStatus) {
  if (!status) return { rows: providers };
  const live = providers.find((p) => p.id === comfyID);
  if (live && (live.kind !== "local" || (live.endpoint && live.endpoint !== status.endpoint))) {
    return { rows: providers };
  }
  const local: ProviderView = { id: comfyID, kind: "local", endpoint: status.endpoint, models: [] };
  if (!live) return { rows: [...providers, local], managed: status };
  const rows = connected(status.phase) ? providers : providers.map((p) => p === live ? local : p);
  return { rows, managed: status };
}

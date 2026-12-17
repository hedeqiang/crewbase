import { parseRef, refString, type ModelRef, type ModelsResponse } from "../api";
import { allModels, findProvider } from "../format";

export function routineModels(models: ModelsResponse | null, order: ModelRef[] | null | undefined, value: string) {
  // Mirror router.localOnly: a missing provider doesn't establish that
  // the agent can send content off the machine.
  const localOnly = !!models && !!order?.length && order.every((ref) => {
    const provider = findProvider(models, ref.provider);
    return !provider || provider.kind === "local";
  });
  const options = allModels(models).filter((m) => !localOnly || m.provider.kind === "local");
  const ref = parseRef(value);
  const base = ref ? refString(ref, false) : value;
  const selected = options.find((m) => refString(m.ref) === base);
  return { options, localOnly, selected, base, effort: ref?.effort ?? "" };
}

// Leaving an existing override untouched must not re-submit it, especially
// when its provider is temporarily absent. An empty string explicitly resets it.
export function routineModelPatch(previous = "", next = "") {
  return previous === next ? {} : { model: next };
}

/** The name a routine's card shows for its model override: the model's own
 *  name with a non-default effort, or the stored id while the model list is
 *  loading or the provider is gone. */
export function routineModelName(models: ModelsResponse | null, value: string, effortName: (e: string) => string): string {
  const ref = parseRef(value);
  const base = ref ? refString(ref, false) : value;
  const hit = allModels(models).find((m) => refString(m.ref) === base);
  if (!hit) return value;
  const name = hit.info.name || hit.info.id;
  return ref?.effort ? `${name} · ${effortName(ref.effort) || ref.effort}` : name;
}

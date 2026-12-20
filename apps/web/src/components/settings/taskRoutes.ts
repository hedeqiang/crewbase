import type { API, TaskRoute } from "../../api";

/** Both routing panels replace the entire list. Serialize the read and
 *  write together, including across settings page remounts. */
export function createTaskRoutes(api: Pick<typeof API, "routes" | "setRoutes">) {
  let pending = Promise.resolve();
  return {
    load: () => pending.then(() => api.routes()),
    update(change: (latest: TaskRoute[]) => TaskRoute[]) {
      const result = pending.then(async () => {
        const latest = await api.routes();
        return api.setRoutes(change(latest.routes ?? []));
      });
      // The caller reports failures. Later edits still start from the server.
      pending = result.then(() => {}, () => {});
      return result;
    },
  };
}

export function backgroundRoutes(latest: TaskRoute[], task: string, model: string): TaskRoute[] {
  const rest = latest.filter((r) => r.task !== task);
  if (!model) return rest;
  // Never retain previous prediction providers as hidden fallbacks.
  const fallbacks = task === "suggest" ? [] : latest.filter((r) => r.task === task && r.model !== model);
  return [{ task, model }, ...fallbacks, ...rest];
}

import assert from "node:assert/strict";
import test from "node:test";
import type { TaskRoute } from "../src/api/types.ts";
import { backgroundRoutes, createTaskRoutes } from "../src/components/settings/taskRoutes.ts";

const title = { task: "title", model: "titles/a" };
const suggest = { task: "suggest", model: "prediction/b" };
const image = { task: "image", model: "pictures/c" };

test("simultaneous changes in both routing panels retain each other in either order", async () => {
  for (const predictionFirst of [true, false]) {
    let saved = [title];
    const routes = createTaskRoutes({
      routes: async () => ({ routes: saved, tasks: [] }),
      setRoutes: async (next) => {
        saved = next;
        return { routes: saved };
      },
    });
    const prediction = () => routes.update((latest) => backgroundRoutes(latest, suggest.task, suggest.model));
    const foreground = () => routes.update((latest) => [...latest.filter((r) => r.task !== "image"), image]);
    const edits = predictionFirst ? [prediction(), foreground()] : [foreground(), prediction()];
    const loaded = routes.load();
    await Promise.all(edits);
    assert.deepEqual(saved, [suggest, title, image]);
    assert.deepEqual((await loaded).routes, saved);
  }
});

test("a failed route write does not block the next edit or include the failed change", async () => {
  let saved: TaskRoute[] = [title];
  const routes = createTaskRoutes({
    routes: async () => ({ routes: saved, tasks: [] }),
    setRoutes: async (next) => {
      if (next.includes(image)) throw new Error("unavailable");
      saved = next;
      return { routes: saved };
    },
  });
  const first = routes.update((latest) => [...latest, image]);
  const second = routes.update((latest) => backgroundRoutes(latest, suggest.task, suggest.model));
  await assert.rejects(first, /unavailable/);
  assert.deepEqual((await second).routes, [suggest, title]);
});

test("changing the prediction model keeps no old providers, and clearing it restores title inheritance", () => {
  const before = [title, { ...suggest, model: "old/a" }, image, { ...suggest, model: "old/b" }];
  const next = backgroundRoutes(before, suggest.task, suggest.model);
  assert.deepEqual(next, [suggest, title, image]);
  assert.deepEqual(backgroundRoutes(next, "suggest", ""), [title, image]);
  const fallback = { ...title, model: "other/d" };
  assert.deepEqual(backgroundRoutes(next, "title", fallback.model), [fallback, title, suggest, image]);
});

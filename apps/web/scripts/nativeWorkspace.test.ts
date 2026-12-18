import test from "node:test";
import assert from "node:assert/strict";
import { terminalBox } from "../src/lib/terminalLayout.ts";
import { followReply } from "../src/lib/replyReader.ts";
import type { ReplyDelta } from "../src/api/types.ts";

test("terminal position follows the embedded viewport at different zoom levels", () => {
  const expected = { x: 60, y: 25, w: 40, h: 75, dark: true };
  for (const scale of [1, 0.8, 2]) {
    const rect = { left: 600 * scale, top: 200 * scale, width: 400 * scale, height: 600 * scale };
    assert.deepEqual(terminalBox(rect, 1000 * scale, 800 * scale, true, false), expected);
  }
});

test("covered, collapsed and offscreen terminals yield input to the web view", () => {
  const rect = { left: 720, top: -20, width: 320, height: 180 };
  const hidden = { x: 0, y: 0, w: 0, h: 0, dark: false };
  assert.deepEqual(terminalBox(rect, 1000, 800, false, false), { ...hidden, x: 72, w: 28, h: 20 });
  assert.deepEqual(terminalBox(rect, 1000, 800, false, true), hidden);
  assert.deepEqual(terminalBox(rect, 700, 800, false, false), hidden);
  assert.deepEqual(terminalBox({ ...rect, height: 0 }, 1000, 800, false, false), hidden);
});

test("a busy reader receives only the latest suffix and final rewrite before close", async () => {
  const writes: ReplyDelta[] = [];
  const pending: Array<() => void> = [];
  let closed = 0;
  const update = followReply({
    done: new Promise<void>(() => {}),
    send: (delta) => {
      writes.push(delta);
      return new Promise<void>((resolve) => pending.push(resolve));
    },
    close: () => { closed++; },
  }, "回复");
  update("回复 A", false);
  update("回复 AB", false);
  update("", false);
  update("回复 ABC", false);
  assert.deepEqual(writes, [{ text: " A" }]);
  pending.shift()!();
  await Promise.resolve();
  assert.deepEqual(writes[1], { text: "BC" });
  update("最终内容", true);
  update("stale", false);
  pending.shift()!();
  await Promise.resolve();
  assert.deepEqual(writes[2], { text: "最终内容", replace: true });
  assert.equal(closed, 0);
  pending.shift()!();
  await Promise.resolve();
  assert.equal(closed, 1);
});

test("closing the window ends updates without retrying failed sends", async () => {
  let writes = 0;
  const update = followReply({
    done: new Promise<void>(() => {}),
    send: async () => { writes++; throw new Error("closed"); },
    close: () => assert.fail("reader has already closed"),
  }, "");
  update("partial", false);
  await Promise.resolve();
  update("done", true);
  assert.equal(writes, 1);
});

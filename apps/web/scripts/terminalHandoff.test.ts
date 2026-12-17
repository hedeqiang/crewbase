import test from "node:test";
import assert from "node:assert/strict";
import { detachTerminal, subscribeTerminal, terminalDetached } from "../src/lib/terminalHandoff.ts";

test("native window owns just one PTY, even after a web tab remount", async () => {
  const changes: boolean[] = [];
  const unsubscribe = subscribeTerminal(() => changes.push(terminalDetached("one")));
  let close!: () => void;
  const windowClosed = new Promise<void>((resolve) => { close = resolve; });
  const result = detachTerminal("one", () => windowClosed);
  assert.equal(terminalDetached("one"), true);
  assert.equal(terminalDetached("two"), false);
  await detachTerminal("one", async () => assert.fail("duplicate native window"));
  close();
  await result;
  unsubscribe();
  assert.deepEqual(changes, [true, false]);
});

test("failed attach restores web rendering and permits retry", async () => {
  await assert.rejects(detachTerminal("three", async () => { throw new Error("offline"); }), /offline/);
  assert.equal(terminalDetached("three"), false);
  await detachTerminal("three", async () => { assert.equal(terminalDetached("three"), true); });
  assert.equal(terminalDetached("three"), false);
});

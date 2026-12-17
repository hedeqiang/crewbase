import test from "node:test";
import assert from "node:assert/strict";
import type { Remote, RemoteDraft } from "../src/lib/ssh.ts";
import { enableTsResolve } from "./test-resolve.mjs";

enableTsResolve();
const { API } = await import("../src/api.ts");
const { draftKey } = await import("../src/lib/machines.ts");
const { remoteDrafts } = await import("../src/lib/ssh.ts");
const { queueDraft, restoreDraft } = await import("../src/lib/sshDraft.ts");

const remote: Remote = { kind: "ssh", id: "binding", agent: "alice", address: "host", name: "", port: 22, dir: "/code", state: "failed" };
const draft = { path: "todo.txt", content: "original", text: "before disconnect", version: "abc" };
const session = "session";
const tab = "1234567890abcdef";

test("edits and discards still reach the local daemon when SSH is offline", async (ctx) => {
  let stored: RemoteDraft | null = draft;
  ctx.mock.method(API, "sshDraft", async (_remote: Remote, _session: string, _tab: string, value?: RemoteDraft | null) => {
    if (value !== undefined) stored = value;
    return stored;
  });

  const edited = { ...draft, text: "edited offline" };
  queueDraft(remote, session, tab, edited, assert.fail);
  assert.deepEqual(await restoreDraft(remote, session, tab), edited);
  queueDraft(remote, session, tab, null, assert.fail);
  assert.equal(await restoreDraft(remote, session, tab), null);
});

test("an offline discard waits for an in-flight snapshot before restoring", async (ctx) => {
  const first = Promise.withResolvers<void>();
  const started = Promise.withResolvers<void>();
  let stored: RemoteDraft | null = null;
  ctx.mock.method(API, "sshDraft", async (_remote: Remote, _session: string, _tab: string, value?: RemoteDraft | null) => {
    if (value === draft) {
      started.resolve();
      await first.promise;
    }
    if (value !== undefined) stored = value;
    return stored;
  });

  queueDraft({ ...remote, state: undefined }, session, tab, draft, assert.fail);
  await started.promise;
  queueDraft(remote, session, tab, null, assert.fail);
  const restored = restoreDraft(remote, session, tab);
  first.resolve();
  assert.equal(await restored, null);
});

test("a missing daemon binding warns that the latest edit is page-only", async (ctx) => {
  const key = draftKey(session, remote);
  remoteDrafts.set(key, draft);
  ctx.after(() => { remoteDrafts.delete(key); });
  ctx.mock.method(API, "sshDraft", async () => { throw new Error("SSH workspace changed"); });
  const warn = ctx.mock.fn();
  queueDraft(remote, session, tab, draft, warn);
  await assert.rejects(restoreDraft(remote, session, tab), /SSH workspace changed/);
  assert.equal(warn.mock.callCount(), 1);
  assert.equal(remoteDrafts.get(key), draft);
});

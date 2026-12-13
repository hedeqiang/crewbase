import test from "node:test";
import assert from "node:assert/strict";
import { enableTsResolve } from "./test-resolve.mjs";
import type { TaskView, SessionEvent } from "../src/api.ts";

enableTsResolve();
const { project } = await import("../src/projection.ts");
const { boardProgress, affectedTasks, reviewState, elapsedRun } = await import("../src/lib/delivery.ts");

const ev = (seq: number, type: string, data: object): SessionEvent => ({
  v: 1, seq, session: "root", agent: "lead", type, data, time: new Date(seq * 1000).toISOString(),
});
const call = (n: number) => ev(n, "tool/call", { call: { id: "c" + n, name: "delegate", args: { task: "Same brief" } } });
const spawn = (seq: number, n: number) => ev(seq, "subagent/spawned", {
  callId: "c" + n, parent: "lead", parentSession: "root", boardRoot: "root", taskId: String(n), childSession: "s" + n, child: "dev", task: "Same brief",
});

test("parallel identical tasks open the correct run even when the second one starts first", () => {
  const p = project([call(1), call(2), ev(3, "tool/result", { callId: "c1", content: "Delegated as d5 to dev" }),
    ev(4, "tool/result", { callId: "c2", content: "Delegated as d6 to dev" }), spawn(5, 2), spawn(6, 1),
    ev(7, "message/user", { from: "delegation", text: "[Delegation result] d6 (dev) completed:\n\nDone" })]);
  const msg = p.items.find((x) => x.k === "bg");
  assert.equal(msg?.sub, "s2");
  assert.deepEqual(p.subruns.map((r) => r.taskId), ["2", "1"]);
});

test("reviews keep each member's latest decision and never rewrite an earlier projection", () => {
  const base = [call(1), spawn(2, 1), ev(3, "subagent/finished", { childSession: "s1", stopReason: "completed" })];
  const review = (n: number, member: string, decision: string) => ev(n, "subagent/reviewed", { childSession: "s1", member, name: "Same", decision });
  const old = project(base).subruns[0];
  const mixed = [...base, review(4, "A", "accepted"), review(5, "B", "returned")];
  const result = project(mixed).subruns[0];
  const updated = project([...mixed, review(6, "B", "accepted")]).subruns[0];
  assert.equal(reviewState(old), "pending");
  assert.equal(elapsedRun(updated), "1.0s");
  assert.equal(reviewState(result), "mixed");
  assert.equal(reviewState(updated), "accepted");
  assert.equal(updated.reviews?.length, 2);
});

const task = (id: string, status: TaskView["status"], waiting?: string[]): TaskView =>
  ({ id, title: id, status, waiting, created: "", updated: "", by: "", ready: false });

test("failed attempts show only current downstream dependencies on their own board", () => {
  const run = project([call(1), spawn(2, 1), ev(3, "subagent/finished", { childSession: "s1", stopReason: "failed" })]).subruns[0];
  const tasks = [task("1", "doing"), task("2", "todo", ["1"]), task("3", "todo", ["2", "1"]), task("4", "done", ["2"])];
  assert.deepEqual(affectedTasks({ root: "root", tasks }, run).map((x) => x.id), ["2", "3"]);
  assert.deepEqual(affectedTasks({ root: "elsewhere", tasks }, run), []);
  tasks[0].status = "done";
  assert.deepEqual(affectedTasks({ root: "root", tasks }, run), []);
});

test("board progress separates partial results, blockers, and completion", () => {
  assert.equal(boardProgress([]), null);
  const tasks = [task("1", "todo"), task("2", "blocked")];
  assert.equal(boardProgress(tasks)?.state, "blocked");
  tasks[0].status = "done";
  assert.deepEqual(boardProgress(tasks), { state: "partial", blocked: 1, done: 1, total: 2 });
  tasks[1].status = "done";
  assert.equal(boardProgress(tasks)?.state, "complete");
});

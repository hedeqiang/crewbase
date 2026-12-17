import test from "node:test";
import assert from "node:assert/strict";
import { enableTsResolve } from "./test-resolve.mjs";
import type { TaskView, SessionEvent } from "../src/api.ts";

enableTsResolve();
const { project } = await import("../src/projection.ts");
const { boardProgress, affectedTasks, reviewState, elapsedRun, deliveryBrief, deliveryChains, deliveryTotals, stepDelivery } = await import("../src/lib/delivery.ts");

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

const version = (seq: number, childSession: string, previous?: string, overrides = {}) => ev(seq, "subagent/spawned", {
  ...spawn(seq, 1).data, childSession, revision: { briefSeq: 1, mode: "read-only", previous, reviewSeq: previous ? 4 : undefined }, ...overrides,
});
const finish = (seq: number, childSession: string, stopReason = "completed") => ev(seq, "subagent/finished", {
  childSession, stopReason, receipt: { calls: 1, tokens: 12, toolCalls: 0, usd: 0.25, unpriced: 0 },
});

test("revisions preserve the original review and count active time separately from elapsed time", () => {
  const base = [call(1), version(2, "v1"), finish(3, "v1"),
    ev(4, "subagent/reviewed", { childSession: "v1", member: "A", name: "Lead", decision: "returned", note: "check date" })];
  const original = project(base).subruns[0];
  const revised = [...base, version(7, "v2", "v1"), finish(9, "v2")];
  const p = project(revised);
  assert.equal(reviewState(p.subruns[1]), "pending");
  const notice = p.items.find((it) => it.k === "bg" && it.revision);
  assert.ok(notice?.k === "bg" && notice.ok && notice.sub === "v2" && !notice.body);
  const done = project([...revised, ev(12, "subagent/reviewed", { childSession: "v2", member: "A", decision: "accepted" })]);
  const [chain] = deliveryChains(done.subruns);
  assert.equal(chain.length, 2);
  const run = { ...chain[1], task: "Truncated" };
  assert.equal(deliveryBrief(base, run), "Same brief");
  assert.equal(deliveryBrief(base, { ...run, parentSession: "unrelated" }), "Truncated");
  assert.deepEqual(chain[0], original);
  assert.equal(chain[0].reviews?.[0]?.note, "check date");
  assert.equal(chain[0].reviews?.[0]?.seq, chain[1].revision?.reviewSeq);
  assert.equal(reviewState(chain[1]), "accepted");
  const updated = done.items.find((it) => it.k === "bg" && it.revision);
  assert.ok(updated?.k === "bg" && updated.revision && reviewState(updated.revision) === "accepted");
  assert.ok(notice.revision && reviewState(notice.revision) === "pending");
  assert.deepEqual(deliveryTotals(chain), { active: "3.0s", elapsed: "10.0s", tokens: 24, usd: 0.5, partial: false });
});

test("independent attempts, foreign sessions and mismatched boards do not join a revision chain", () => {
  const p = project([version(1, "a"), version(2, "b"), version(3, "c", "a", { boardRoot: "foreign" }),
    version(4, "d", "a", { parentSession: "foreign" }), finish(5, "d"),
    version(6, "e", "a"), finish(7, "e", "failed")]);
  const chains = deliveryChains(p.subruns);
  assert.deepEqual(chains.map((runs) => runs.map((r) => r.session)), [["a", "e"], ["b"], ["c"], ["d"]]);
  assert.equal(deliveryTotals(chains[0]).partial, true);
  const notices = p.items.filter((it) => it.k === "bg");
  assert.equal(notices.length, 1);
  assert.equal(notices[0].sub, "e");
  assert.equal(notices[0].ok, false);
});

test("step totals include all attempts and only explicit verdicts imply review success", () => {
  const legacy = { status: "completed", attempts: 2, reviewed: true };
  assert.deepEqual(stepDelivery(legacy), { review: "reviewed", elapsed: "", evidence: [] });
  assert.equal(stepDelivery({ ...legacy, reviewed: false }).review, undefined);
  assert.equal(stepDelivery({ ...legacy, status: "blocked", reviewOutcome: "blocked" }).review, "blocked");
  assert.equal(stepDelivery({ ...legacy, attempts: 1, reviewOutcome: "passed" }).review, "passed");
  const revised = stepDelivery({ ...legacy, reviewOutcome: "revised", durationMs: 91234 });
  assert.equal(revised.review, "revised");
  assert.equal(revised.elapsed, "1m 31s");
  assert.equal(stepDelivery({ ...legacy, durationMs: -1 }).elapsed, "");
});

test("step evidence exposes match types and event numbers only for the current submission", () => {
  const record = { status: "reviewing", attempts: 2, reviewed: true,
    evidence: ["answer:matched", "json:matched", "bash#16", "private_tool#17", "bash#16", "file:private.txt", "answer:secret", "test:secret#9"] };
  assert.deepEqual(stepDelivery(record), { review: undefined, elapsed: "", evidence: ["answer:matched", "json:matched", "16", "17"] });
  assert.deepEqual(stepDelivery({ ...record, status: "running" }), { review: undefined, elapsed: "", evidence: [] });
});

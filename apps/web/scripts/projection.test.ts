import test from "node:test";
import assert from "node:assert/strict";
import { enableTsResolve } from "./test-resolve.mjs";

enableTsResolve();

const { project, lastSnippet, argsPreview } = await import("../src/projection.ts");
import type { SessionEvent } from "../src/api.ts";

const ev = (seq: number, type: string, data: any, agent = "a1", time = "2026-01-01T10:00:00Z"): SessionEvent => ({
  v: 1,
  seq,
  session: "s1",
  type,
  agent,
  time,
  data,
});

test("mode and model changes update routing without messages or date dividers", () => {
  const primary = { provider: "a", model: "main" };
  const backup = { provider: "b", model: "spare" };
  const log = [
    ev(1, "mode/changed", { to: "host" }),
    ev(2, "model/chosen", { to: primary }, "a1", "2026-01-02T10:00:00Z"),
    ev(3, "model/switched", { from: primary, to: backup, reason: "quota_exhausted" }),
  ];
  const switched = project(log);
  assert.deepEqual(switched.items, []);
  assert.deepEqual(switched.lastModel.a1, backup);
  assert.deepEqual(switched.stuck.a1, backup);
  const reset = project([...log, ev(4, "model/chosen", { to: primary })]);
  assert.deepEqual(reset.items, []);
  assert.deepEqual(reset.lastModel.a1, primary);
  assert.equal(reset.stuck.a1, undefined);
  assert.deepEqual(switched.stuck.a1, backup);
});

test("project builds user + assistant messages and sanitizes citation URLs", () => {
  const events: SessionEvent[] = [
    ev(1, "message/user", { text: "Hello world" }, ""),
    ev(2, "turn/start", {}, "a1", "2026-01-01T10:00:01Z"),
    ev(
      3,
      "message/assistant",
      {
        message: {
          parts: [
            { type: "text", text: "Answer with links" },
            { type: "citation", text: "Safe HTTPS", meta: { url: "https://example.com/docs" } },
            { type: "citation", text: "Duplicate HTTPS", meta: { url: "https://example.com/docs" } },
            { type: "citation", text: "Safe HTTP", meta: { url: "http://example.org/" } },
            { type: "citation", text: "XSS JS", meta: { url: "javascript:alert(1)" } },
            { type: "citation", text: "Data URI", meta: { url: "data:text/html,<script>alert(1)</script>" } },
            { type: "citation", text: "File URI", meta: { url: "file:///etc/passwd" } },
          ],
        },
      },
      "a1",
      "2026-01-01T10:00:02Z",
    ),
    ev(4, "turn/end", { status: "completed" }, "a1", "2026-01-01T10:00:03Z"),
  ];

  const out = project(events);
  const user = out.items.find((x) => x.k === "user");
  assert.ok(user && user.k === "user");
  assert.equal(user.text, "Hello world");

  const turn = out.items.find((x) => x.k === "turn");
  assert.ok(turn && turn.k === "turn");
  assert.equal(turn.open, false);
  const msgPart = turn.parts.find((p) => p.k === "msg");
  assert.ok(msgPart && msgPart.k === "msg");
  assert.deepEqual(msgPart.it.citations, [
    { title: "Safe HTTPS", url: "https://example.com/docs" },
    { title: "Safe HTTP", url: "http://example.org/" },
  ]);
  assert.equal(lastSnippet(events)?.text, "Answer with links");
});

test("project memoizes results in WeakMap per events array and card set", () => {
  const events: SessionEvent[] = [ev(1, "message/user", { text: "Ping" }, "")];
  const p1 = project(events);
  const p2 = project(events);
  assert.equal(p1, p2);

  const cardsA = new Set(["ext:a", "ext:b"]);
  const cardsB = new Set(["ext:b", "ext:a"]);
  const p3 = project(events, cardsA);
  const p4 = project(events, cardsB);
  assert.equal(p3, p4);
  assert.notEqual(p1, p3);

  const copy = [...events];
  const p5 = project(copy);
  assert.notEqual(p1, p5);
});

test("incremental chat updates match replay and keep unchanged messages stable", () => {
  const base = Date.parse("2026-01-01T10:00:00Z");
  const at = (sec: number) => new Date(base + sec * 1000).toISOString();
  const cards = new Set(["tool:custom_widget", "ext:card"]);
  let seq = 0;
  const next = (type: string, data: any, agent = "a1", sec = seq * 5): SessionEvent => {
    seq++;
    return { seq, session: "s1", type, agent, time: at(sec), data };
  };

  const all: SessionEvent[] = [
    // Greeting turn (starters should turn false on first user message)
    next("turn/start", { tag: "greeting", input: "init" }, "a1", 0),
    next("message/assistant", { message: { parts: [{ type: "text", text: "Hi, I am your assistant!" }] } }, "a1", 2),
    next("turn/end", { status: "completed" }, "a1", 4),
    // First user message + multi-step turn with tools, progress, computer actions, approvals, media, pages, artifacts, previews
    next("message/user", { text: "Please inspect and build the chart", to: "a1" }, "", 10),
    next("turn/start", { input: "in1" }, "a1", 11),
    next("step/start", { contextTokens: 1200, contextWindow: 128000, model: { provider: "openai", model: "gpt-5" } }, "a1", 12),
    next("message/assistant", { model: { provider: "openai", model: "gpt-5" }, usage: { input: 100, output: 20 }, message: { parts: [{ type: "thinking", text: "Let me plan..." }, { type: "text", text: "Checking workspace" }, { type: "tool_call" }] } }, "a1", 14),
    next("tool/call", { call: { id: "c1", name: "bash", args: { cmd: "ls -la" } } }, "a1", 15),
    next("tool/progress", { callId: "c1", text: "running ls" }, "a1", 16),
    next("approval/asked", { callId: "c1", reason: "Run shell" }, "a1", 17),
    next("approval/decided", { callId: "c1", outcome: "allowed-once", by: "user" }, "a1", 18),
    next("tool/result", { callId: "c1", name: "bash", content: "README.md\nsrc/" }, "a1", 19),
    // Computer action + elicit approval
    next("tool/call", { call: { id: "c2", name: "computer_click", args: { x: 10, y: 20 } } }, "a1", 20),
    next("computer/action", { call: "c2", app: "Safari", action: "click", ok: true }, "a1", 21),
    next("computer/action", { call: "c2", app: "Safari", action: "type", text: "hello", ok: true }, "a1", 22),
    next("approval/asked", { callId: "e1", parent: "c2", elicit: { prompt: "Confirm?" } }, "a1", 23),
    next("approval/decided", { callId: "e1", outcome: "allowed-once", message: "yes" }, "a1", 24),
    next("tool/result", { callId: "c2", name: "computer_click", content: "clicked" }, "a1", 25),
    // Plugin tool card + media joining inside turn + pages/artifacts/previews
    next("tool/call", { call: { id: "c3", name: "custom_widget", args: { q: "sales" } } }, "a1", 26),
    next("tool/result", { callId: "c3", name: "custom_widget", content: JSON.stringify({ ok: true, value: 42 }) }, "a1", 27),
    next("media/generated", { kind: "image", path: "/tmp/a.png", mime: "image/png", size: 100, prompt: "chart", call: "c3" }, "a1", 28),
    next("media/generated", { kind: "image", path: "/tmp/b.png", mime: "image/png", size: 200, prompt: "chart 2", call: "c3" }, "a1", 29),
    next("page/shown", { path: "/out/p1.html", title: "v1" }, "a1", 30),
    next("page/shown", { path: "/out/p1.html", title: "v2" }, "a1", 31),
    next("open-artifact/artifact", { url: "art://1", title: "a1" }, "a1", 32),
    next("open-artifact/artifact", { url: "art://1", title: "a2" }, "a1", 33),
    next("preview/opened", { url: "http://127.0.0.1:3000" }, "a1", 34),
    // Delegation + subagent
    next("tool/call", { call: { id: "c4", name: "delegate", args: { task: "Research benchmarks" } } }, "a1", 35),
    next("subagent/spawned", { childSession: "sub1", child: "researcher", task: "Research benchmarks", provider: "openai" }, "a1", 36),
    next("tool/result", { callId: "c4", name: "delegate", content: "Delegated as d1 to researcher" }, "a1", 37),
    next("subagent/finished", { childSession: "sub1", stopReason: "end_turn" }, "a1", 38),
    next("step/start", { contextTokens: 2400, contextWindow: 128000, model: { provider: "openai", model: "gpt-5" } }, "a1", 39),
    next("message/assistant", { model: { provider: "openai", model: "gpt-5" }, usage: { input: 200, output: 80 }, message: { parts: [{ type: "text", text: "All done!" }] } }, "a1", 40),
    next("turn/end", { status: "completed" }, "a1", 41),
    // Reactions & pins (add + update + remove)
    next("message/reaction", { target: 4, emoji: "👍" }, "a1", 42),
    next("message/reaction", { target: 4, emoji: "👍", from: "u1" }, "", 43),
    next("message/reaction", { target: 4, emoji: "🔥" }, "a1", 44),
    next("message/reaction", { target: 4, emoji: "👍", remove: true }, "a1", 45),
    next("message/reaction", { target: 4, emoji: "🔥", remove: true }, "a1", 46),
    next("message/pin", { target: 4 }, "", 47),
    next("message/pin", { target: 34 }, "", 48),
    next("message/pin", { target: 4, remove: true }, "", 49),
    // Background delegation card + heartbeat background card + standalone video job lifecycle
    next("message/user", { from: "delegation", text: "[委派结果] d1（研究员）完成：\n\nFound 3 metrics." }, "", 50),
    next("message/user", { from: "heartbeat", text: "[上下文主动巡检 · 只读模式]\n\n检测到的本地信号：\n- 工作任务 deploy：已 5h 未更新" }, "", 50),
    // Goal lifecycle events (set, checkpoint, status, cleared)
    next("goal/set", { objective: "Ship v2 release", maxRounds: 12, agent: "a1", criteria: ["Tests pass", "Docs updated"] }, "a1", 50),
    next("goal/checkpoint", { round: 2, summary: "All unit tests green", completedCriteria: ["Tests pass"], verified: true, tokens: 1200, usd: 0.03 }, "a1", 50),
    next("goal/status", { status: "paused", rounds: 2 }, "a1", 50),
    next("goal/status", { status: "active", rounds: 2, authorized: true }, "a1", 50),
    next("goal/status", { status: "blocked", rounds: 3, code: "needs_input", reason: "Need API key" }, "a1", 50),
    next("goal/status", { status: "complete", rounds: 4, summary: "Shipped cleanly", verified: true }, "a1", 50),
    next("goal/cleared", { by: "api:desktop" }, "a1", 50),
    next("media/video-job", { job: "vj1", status: "started", prompt: "demo", model: "veo", seconds: 5 }, "a1", 51),
    next("media/generated", { kind: "video", job: "vj1", path: "/tmp/v.mp4", mime: "video/mp4", size: 5000 }, "a1", 52),
    next("media/video-job", { job: "vj1", status: "done" }, "a1", 53),
    next("media/video-job", { job: "vj2", status: "started", prompt: "fail", model: "veo" }, "a1", 54),
    next("media/video-job", { job: "vj2", status: "failed", error: "quota" }, "a1", 55),
    // Arena lifecycle (including arena session filtering from subruns)
    next("arena/started", { id: "ar1", task: "Compare", category: "code", agent: "a1", models: ["openai/gpt-5", "anthropic/claude-4"] }, "a1", 60),
    next("arena/run", { id: "ar1", index: 0, child: "m0", childSession: "as0" }, "a1", 61),
    next("subagent/spawned", { childSession: "as0", child: "m0", task: "Compare", provider: "openai" }, "a1", 62),
    next("arena/result", { id: "ar1", index: 0, status: "ok", answer: "A0", ms: 400, calls: 1, input: 10, output: 20, costUsd: 0.01, priced: true }, "a1", 63),
    next("arena/run", { id: "ar1", index: 1, child: "m1", childSession: "as1" }, "a1", 64),
    next("arena/result", { id: "ar1", index: 1, status: "ok", answer: "A1", ms: 300, calls: 1, input: 10, output: 25, costUsd: 0.02, priced: true }, "a1", 65),
    next("arena/picked", { id: "ar1", index: 1 }, "a1", 66),
    // Model chosen dedup, switched, mode, compaction, channel state/owner/handover, plugin event, trailing time divider edge case
    next("model/chosen", { to: { provider: "openai", model: "gpt-5" } }, "a1", 1000),
    next("model/chosen", { to: { provider: "anthropic", model: "claude-4" } }, "a1", 1002),
    next("model/switched", { from: { provider: "anthropic", model: "claude-4" }, to: { provider: "google", model: "gemini-2.5" }, reason: "fallback" }, "a1", 1005),
    next("mode/changed", { to: "plan" }, "a1", 1006),
    next("compaction/summary", { summary: "Compact", tokensBefore: 2400, tokensAfter: 800, uptoSeq: 40 }, "a1", 1007),
    next("channel/owner", { reason: "assigned", owner: "a2", prev: "a1", by: "user" }, "a1", 1008),
    next("channel/handover", { from: "a1", to: "a2", note: "take over", files: ["a.ts"] }, "a1", 1009),
    next("channel/state", { state: "active" }, "a1", 1010),
    next("channel/state", { state: "paused", by: "user" }, "a1", 1011),
    next("channel/state", { state: "archived", by: "user" }, "a1", 1012),
    next("ext:card", { title: "hello" }, "a1", 1013),
    next("queue/paused", {}, "", 1014),
    next("queue/resumed", {}, "", 1015),
    // Trailing time divider edge case: approval asked after >15min gap then removed on decision, followed by another event within 15min
    next("tool/call", { call: { id: "c_gap", name: "bash", args: { cmd: "pwd" } } }, "a1", 3000),
    next("approval/asked", { callId: "c_gap", reason: "pwd" }, "a1", 5000),
    next("approval/decided", { callId: "c_gap", outcome: "allowed-once" }, "a1", 5005),
    next("notice", { text: "after gap" }, "", 5010),
  ];

  // Regenerating a failed follow-up must discard the cached prefix.
  const retry = next("message/user", { text: "Follow-up", to: "a1" }, "", 6000);
  all.push(
    retry,
    next("turn/start", { input: "follow-up" }, "a1", 6001),
    next("message/assistant", { message: { parts: [{ type: "text", text: "Partial reply" }] } }, "a1", 6002),
    next("turn/end", { status: "failed", error: "interrupted" }, "a1", 6003),
    next("history/rewind", { from: retry.seq, reason: "regenerate" }, "a1", 6004),
    next("message/user", { text: "After rewind", to: "a1" }, "", 6005),
  );

  let incEvents: SessionEvent[] = [];
  const incSnaps: ReturnType<typeof project>[] = [];
  const freshSnaps: ReturnType<typeof project>[] = [];

  for (let i = 0; i < all.length; i++) {
    incEvents = [...incEvents, all[i]];
    const inc = project(incEvents, cards);
    // Fresh clone of event objects forces full replay from scratch (misses incCache)
    const freshEvents = incEvents.map((e) => ({ ...e }));
    const fresh = project(freshEvents, cards);

    assert.deepStrictEqual(inc, fresh, `Mismatch at event #${i + 1} (${all[i].type})`);
    incSnaps.push(inc);
    freshSnaps.push(fresh);

    // New events leave the first user message and its time divider untouched.
    const prev = incSnaps[i - 1];
    if (!prev || all[i].type === "history/rewind") continue;
    const user = prev.items.find((x) => x.k === "user");
    if (user) {
      assert.strictEqual(inc.items.find((x) => x.k === "user"), user);
      assert.strictEqual(inc.items[0], prev.items[0]);
    }
  }

  // Verify past snapshots were NEVER mutated by subsequent incremental updates
  for (let i = 0; i < incSnaps.length; i++) {
    assert.deepStrictEqual(incSnaps[i], freshSnaps[i], `Snapshot #${i + 1} was mutated retroactively`);
  }

  // Verify branching from an earlier prefix is safe and exact
  const prefix = all.slice(0, 20);
  const branchA = [...prefix, next("notice", { text: "branch A" }, "", 9500)];
  const branchB = [...prefix, next("notice", { text: "branch B" }, "", 9501)];
  const pa = project(branchA, cards);
  const pb = project(branchB, cards);
  assert.deepStrictEqual(pa, project(branchA.map((e) => ({ ...e })), cards));
  assert.deepStrictEqual(pb, project(branchB.map((e) => ({ ...e })), cards));
});

test("project handles goal milestones and heartbeat background cards", () => {
  const events: SessionEvent[] = [
    ev(1, "message/user", { from: "heartbeat", text: "[上下文主动巡检 · 只读模式]\n\n检测到的本地信号：\n- 目标已阻塞：修复 CI" }, ""),
    ev(2, "goal/set", { objective: "Fix CI pipeline", maxRounds: 8, agent: "a1", criteria: ["Build", "Tests"] }, "a1"),
    ev(3, "goal/checkpoint", { round: 1, summary: "Build passes", completedCriteria: ["Build"], verified: true, tokens: 800, usd: 0.02 }, "a1"),
    ev(4, "goal/status", { status: "blocked", rounds: 2, code: "budget_usd", reason: "Exceeded $1.00" }, "a1"),
    ev(5, "goal/status", { status: "complete", rounds: 3, summary: "CI green", verified: true }, "a1"),
    ev(6, "goal/cleared", { by: "api:desktop" }, "a1"),
  ];
  const full = project(events);
  const hb = full.items.find((x) => x.k === "bg" && x.kind === "heartbeat");
  assert.ok(hb && hb.k === "bg");
  assert.equal(hb.title, "目标已阻塞：修复 CI");
  assert.ok(hb.body.includes("检测到的本地信号"));

  const goals = full.items.filter((x) => x.k === "goal");
  assert.equal(goals.length, 5);
  assert.equal(goals[0].k === "goal" && goals[0].event, "set");
  assert.equal(goals[0].k === "goal" && goals[0].criteriaCount, 2);
  assert.equal(goals[1].k === "goal" && goals[1].event, "checkpoint");
  assert.equal(goals[1].k === "goal" && goals[1].verified, true);
  assert.equal(goals[2].k === "goal" && goals[2].status, "blocked");
  assert.equal(goals[2].k === "goal" && goals[2].code, "budget_usd");
  assert.equal(goals[3].k === "goal" && goals[3].status, "complete");
  assert.equal(goals[4].k === "goal" && goals[4].event, "cleared");
});

test("quiet NO_NUDGE heartbeat pulse is suppressed from feed and lastSnippet", async () => {
  const { lastSnippet } = await import("../src/projection.ts");
  const evs: SessionEvent[] = [
    { ...ev(1, "message/user", { text: "Hello", to: "a1" }, ""), time: "2026-12-06T09:00:00Z" },
    { ...ev(2, "message/assistant", { message: { parts: [{ type: "text", text: "Hi there!" }] } }, "a1"), time: "2026-12-06T09:00:02Z" },
    { ...ev(3, "message/user", { text: "[主动巡检] 检查待办：\n- 巡检网关状态", from: "heartbeat", to: "a1" }, ""), time: "2026-12-06T09:30:00Z" },
    { ...ev(4, "message/assistant", { message: { parts: [{ type: "text", text: "NO_NUDGE" }] } }, "a1"), time: "2026-12-06T09:30:02Z" },
  ];
  const step3 = project(evs.slice(0, 3));
  assert.ok(step3.items.some((x) => x.k === "bg" && x.kind === "heartbeat"));
  const inc = project(evs);
  const fresh = project(evs.map((e) => ({ ...e })));
  assert.deepStrictEqual(inc, fresh);
  assert.ok(!inc.items.some((x) => x.k === "bg" && x.kind === "heartbeat"));
  assert.ok(!inc.items.some((x) => x.k === "turn" && x.parts.some((p) => p.k === "msg" && p.it.text.includes("NO_NUDGE"))));
  const snip = lastSnippet(evs);
  assert.equal(snip?.text, "Hi there!");
});

test("parseBg strips agent-only steering prompts from job and heartbeat cards", async () => {
  const { lastSnippet } = await import("../src/projection.ts");
  const evs: SessionEvent[] = [
    ev(1, "message/user", { text: "Run build in background", to: "a1" }, ""),
    ev(
      2,
      "message/user",
      {
        from: "job",
        to: "a1",
        text:
          "[Background command finished] job1 `pnpm build`: exited 0 after 4s.\n" +
          "Latest output (120 earlier bytes omitted; call job_output to inspect):\n" +
          "```\n✓ built in 1.2s\n```\n" +
          "If this is part of your active plan, proceed to the next step; if it failed, diagnose from the output. Otherwise report the result concisely to the user without inventing extra work.",
      },
      "",
    ),
    ev(
      3,
      "message/user",
      {
        from: "job",
        to: "a1",
        text:
          "[Background command finished] job2 `go test ./...`: exited 1 after 2s.\n" +
          "The sandbox blocked an operation of this command; do not retry it unchanged.\n" +
          "If this is part of your active plan, proceed to the next step; if it failed, diagnose from the output. Otherwise report the result concisely to the user without inventing extra work.",
      },
      "",
    ),
    ev(
      4,
      "message/user",
      {
        from: "job",
        to: "a1",
        text:
          '[Background video generation completed] vid1 "sunset": saved to out.mp4 (2MB, model veo).\n' +
          "If this is part of your active plan, proceed to the next step; otherwise briefly inform the user that the video is ready.",
      },
      "",
    ),
    ev(
      5,
      "message/user",
      {
        from: "heartbeat",
        to: "a1",
        text:
          "[Proactive context check (read-only)]\n\nDetected local signals:\n- Build failed\n\nRequirements:\n1. You are in strict read-only mode.\n2. Reply with NO_NUDGE if nothing needs attention.",
      },
      "",
    ),
    ev(6, "message/user", { from: "delegation", to: "a1", text: "[Delegation result] d1 (researcher) completed:\n\nAll clear." }, ""),
  ];
  const res = project(evs);
  const bgs = res.items.filter((x): x is Extract<typeof x, { k: "bg" }> => x.k === "bg");
  assert.equal(bgs.length, 5);

  // job1: keeps factual output, strips agent steering & job_output hint
  assert.equal(bgs[0].ok, true);
  assert.ok(bgs[0].body.includes("✓ built in 1.2s"));
  assert.ok(!bgs[0].body.includes("active plan"));
  assert.ok(!bgs[0].body.includes("job_output"));

  // job2: non-zero exit code marked failed, sandbox note kept without retry directive
  assert.equal(bgs[1].ok, false);
  assert.equal(bgs[1].body, "The sandbox blocked an operation of this command.");

  // vid1: no extra body left after stripping steering line
  assert.equal(bgs[2].ok, true);
  assert.equal(bgs[2].body, "");

  // heartbeat: strips Requirements block
  assert.equal(bgs[3].title, "Build failed");
  assert.ok(!bgs[3].body.includes("Requirements:"));
  assert.ok(!bgs[3].body.includes("NO_NUDGE"));

  // English delegation header parses who cleanly
  assert.equal(bgs[4].ok, true);
  assert.equal(bgs[4].who, "researcher");

  // lastSnippet skips internal bg wakeups
  assert.equal(lastSnippet(evs)?.text, "Run build in background");
});

test("a brief approval is distinct from a matching Feishu delivery receipt", () => {
  const asked = ev(1, "approval/asked", { callId: "brief", tool: "feishu_brief", preview: "draft" });
  const decided = ev(2, "approval/decided", { callId: "brief", outcome: "allowed-once" });
  const receipt = ev(3, "im/brief_delivered", { callId: "brief", chat: "oc_a", messageId: "om_a" });
  const delivered = (events: SessionEvent[]) => project(events).items.filter((x) => x.k === "sys" && x.key === "appr.briefReceipt");
  assert.equal(delivered([asked, decided]).length, 0);
  assert.equal(delivered([asked, receipt]).length, 0);
  assert.equal(delivered([asked, ev(2, "approval/decided", { callId: "brief", outcome: "rejected" }), receipt]).length, 0);
  const [item] = delivered([asked, decided, receipt]);
  assert.ok(item && item.k === "sys");
  assert.deepEqual(item.vars, { chat: "oc_a", message: "om_a" });
});

test("channel receipts follow actual inputs across overlap, cancellation, reload, and restart", () => {
  const first = ev(1, "message/user", { text: "@A @B", to: "a", also: ["b"], inputs: { a: "in1", b: "in2" } }, "");
  const events = [
    first, ev(2, "input/queued", { id: "in1" }, "a"), ev(3, "input/queued", { id: "in2" }, "b"),
    ev(4, "input/claimed", { id: "in1" }, "a"), ev(5, "turn/start", { input: "in1" }, "a"),
    ev(6, "message/user", { text: "@A @B", to: "a", also: ["b"], inputs: { a: "in3", b: "in4" } }, ""),
    ev(7, "input/queued", { id: "in3" }, "a"), ev(8, "input/queued", { id: "in4" }, "b"),
    ev(9, "input/claimed", { id: "in3", joined: "in1" }, "a"), ev(10, "input/cancelled", { id: "in2" }, "b"),
    ev(11, "turn/end", { input: "in1", status: "interrupted" }, "a"),
    ev(12, "turn/end", { input: "in4", status: "failed" }, "b"),
    ev(13, "turn/start", { input: "in1" }, "a"), ev(14, "turn/end", { input: "in1", status: "completed" }, "a"),
  ];
  function states(result: ReturnType<typeof project>) {
    return result.items.flatMap((it) => it.k === "user" ? [it.receipts?.map((r) => r.status)] : []);
  }
  const before = project(events.slice(0, 3));
  assert.deepEqual(states(before), [["queued", "queued"]]);
  assert.deepEqual(states(project(events.slice(0, 8))), [["running", "queued"], ["queued", "queued"]]);
  assert.deepEqual(states(project(events.slice(0, 10))), [["running", "cancelled"], ["running", "queued"]]);
  assert.deepEqual(states(project(events.slice(0, 12))), [["interrupted", "cancelled"], ["interrupted", "failed"]]);
  const expected = [["completed", "cancelled"], ["completed", "failed"]];
  assert.deepEqual(states(project(events)), expected);
  assert.deepEqual(states(project(structuredClone(events))), expected);
  assert.deepEqual(states(before), [["queued", "queued"]]);
});

test("no receipt from a legacy post, another agent, or a rejected joined input", () => {
  const events = [
    ev(1, "message/user", { text: "old", to: "a", also: ["b"] }, ""),
    ev(2, "message/user", { text: "single", to: "a", inputs: { a: "one" } }, ""),
    ev(3, "turn/start", { input: "one" }, "a"),
    ev(4, "message/user", { text: "second", to: "a", also: ["b"], inputs: { a: "two", b: "three" } }, ""),
    ev(5, "input/claimed", { id: "two", joined: "one" }, "a"),
    ev(6, "notice", { rejectedInput: "two", text: "rejected" }, "a"),
    ev(7, "turn/end", { input: "one", status: "completed" }, "a"),
    ev(8, "turn/end", { input: "three", status: "completed" }, "a"),
  ];
  const receipts = project(events).items.flatMap((it) => it.k === "user" ? [it.receipts?.map((r) => r.status)] : []);
  assert.deepEqual(receipts, [undefined, ["completed"], ["rejected", "unconfirmed"]]);
});

test("a channel turn waits for all outstanding decisions", () => {
  const events = [
    ev(1, "message/user", { to: "a", text: "review", inputs: { a: "one" } }, ""),
    ev(2, "turn/start", { input: "one" }, "a"),
    ev(3, "approval/asked", { callId: "first" }, "a"),
    ev(4, "approval/asked", { callId: "second" }, "a"),
    ev(5, "approval/decided", { callId: "second", outcome: "allowed-once" }, "a"),
    ev(6, "approval/decided", { callId: "first", outcome: "rejected" }, "a"),
  ];
  function status(n: number) {
    const it = project(events.slice(0, n)).items.find((row) => row.k === "user");
    return it?.receipts?.[0].status;
  }
  assert.equal(status(3), "waiting");
  assert.equal(status(5), "waiting");
  assert.equal(status(6), "running");
});

test("batch appends preserve existing steps and reactions across card sets and branches", () => {
  const prefix = [
    ev(1, "tool/call", { call: { id: "first", name: "read" } }),
    ev(2, "message/reaction", { target: 1, emoji: "👍" }),
    ev(3, "ext:note", { title: "Note" }),
  ];
  const delta = [
    ev(4, "tool/call", { call: { id: "second", name: "read" } }),
    ev(5, "tool/result", { callId: "first", content: "done" }),
    ev(6, "message/reaction", { target: 1, emoji: "👍" }, "a2"),
    ev(7, "message/reaction", { target: 1, emoji: "👍", remove: true }),
  ];
  const cards = new Set(["ext:note"]);
  const snapshots = [project(prefix), project(prefix, cards)];
  for (const keys of [cards, undefined]) {
    for (const extra of [delta, [...delta, ev(8, "history/rewind", { from: 2 })]]) {
      const events = [...prefix, ...extra];
      assert.deepEqual(project(events, keys), project(structuredClone(events), keys));
    }
  }
  assert.deepEqual(snapshots, [project(structuredClone(prefix)), project(structuredClone(prefix), cards)]);
});

test("turn timeline hides successful image calls, keeps failures and folds narration only after completion", async () => {
  const { turnView } = await import("../src/components/conversation/turnView.ts");
  const feed = project([
    ev(1, "turn/start", {}),
    ev(2, "tool/call", { call: { id: "ok", name: "image_generate" } }),
    ev(3, "tool/result", { callId: "ok", content: "done" }),
    ev(4, "tool/call", { call: { id: "bad", name: "image_generate" } }),
    ev(5, "tool/result", { callId: "bad", isError: true, content: "failed" }),
    ev(6, "media/generated", { kind: "image", call: "ok", path: "1.png" }),
    ev(7, "media/generated", { kind: "image", call: "bad", path: "2.png" }),
    ev(8, "message/assistant", { message: { parts: [{ type: "text", text: "Next" }, { type: "tool_call" }] } }),
    ev(9, "preview/opened", { url: "https://example.com" }),
    ev(10, "message/assistant", { message: { parts: [{ type: "text", text: "Done" }] } }),
    ev(11, "turn/end", { status: "completed" }),
  ]);
  const turn = feed.items.find((item) => item.k === "turn");
  assert.ok(turn?.k === "turn");
  const view = turnView(turn.parts, false);
  assert.deepEqual(view.pieces.map((p) => p.k), ["seg", "media", "msg", "preview", "msg"]);
  const first = view.pieces[0];
  assert.ok(first.k === "seg");
  assert.deepEqual(first.items.map((item) => item.id), ["bad"]);
  assert.equal(view.firstMedia, 1);
  assert.deepEqual(view.opened, ["https://example.com"]);
  assert.equal(view.answer?.text, "Done");
  assert.equal(view.answer, view.last);
  assert.equal(turnView(turn.parts, true).pieces[2].k, "seg");
});

test("visual work keeps short narration around tool screenshots and records only reported inputs", async () => {
  const { turnView } = await import("../src/components/conversation/turnView.ts");
  const shot = { name: "shot.png", path: "shots/shot.png", mime: "image/png", size: 42 };
  const scan = { name: "scan.pdf", path: "uploads/scan.pdf", mime: "application/pdf", size: 23 };
  const feed = project([
    ev(1, "turn/start", {}),
    ev(2, "message/assistant", { visualInputs: [scan], message: { parts: [{ type: "text", text: "Checking" }, { type: "tool_call" }] } }),
    ev(3, "tool/call", { call: { id: "s", name: "browser_screenshot" } }),
    ev(4, "tool/result", { callId: "s", content: "ok", attachments: [shot] }),
    ev(5, "message/assistant", { message: { parts: [{ type: "text", text: "Compared" }, { type: "tool_call" }] } }),
    ev(6, "turn/end", { status: "completed" }),
  ]);
  const turn = feed.items.find((item) => item.k === "turn");
  assert.ok(turn?.k === "turn");
  const first = turn.parts[0];
  assert.ok(first.k === "viewed");
  assert.deepEqual(first.files, [scan]);
  for (const live of [true, false]) {
    const kinds = (parts: typeof turn.parts) => turnView(parts, live).pieces.map((p) => p.k);
    assert.deepEqual(kinds(turn.parts), ["viewed", "msg", "seg", "msg"]);
    assert.deepEqual(kinds(turn.parts.slice(1)), ["msg", "seg", "msg"]);
  }
});

test("interactive SSH approvals distinguish keys, a line and terminal control", () => {
  assert.equal(argsPreview({ terminal: "input", command: "\u0003" }), 'PTY · input · "\\u0003"');
  assert.equal(argsPreview({ terminal: "line", command: "yes" }), "PTY · line · yes");
  assert.equal(argsPreview({ terminal: "close", command: "" }), "PTY · close");
  assert.equal(argsPreview({ command: "pwd" }), "pwd");
});

test("transient notices leave only the message, with retry on its original input", () => {
  const log = [
    ev(1, "message/user", { text: "hello" }, ""),
    ev(2, "turn/start", {}),
    ev(3, "turn/error", { error: "quota" }),
    ev(4, "turn/end", { status: "failed", error: "quota" }),
    ev(5, "queue/paused", {}),
    ev(6, "queue/resumed", {}),
    ev(7, "notice", { text: "alert" }),
    ev(8, "channel/state", { state: "active" }),
    ev(9, "channel/state", { state: "paused" }),
  ];
  const failed = project(log);
  assert.deepEqual(failed.items, project(log.slice(0, 1)).items);
  assert.deepEqual(failed.lastTurn.a1, { item: "1", from: 1 });
  const stopped = project([...log, ev(10, "turn/start", {}), ev(11, "turn/end", { status: "cancelled" })]);
  assert.deepEqual(stopped.items, failed.items);
  assert.equal(stopped.lastTurn.a1, undefined);
});

test("checks and receipts retain blocked, incomplete and refused outcomes", () => {
  for (const status of ["blocked", "incomplete", "refused"]) {
    const verification = status === "blocked" ? { passed: false, missing: ["test:go test"], evidence: ["edit_file#2"], stale: ["test:go test"], canRecheck: true } : undefined;
    const result = project([
      ev(1, "message/user", { text: "make report", to: "a", inputs: { a: "task" }, acceptanceCriteria: ["test:go test"], deliverables: ["file:report"] }, ""),
      ev(2, "turn/start", { input: "task" }, "a"),
      ev(3, "turn/end", { input: "task", status, verification }, "a"),
    ]);
    const input = result.items.find((it) => it.k === "user");
    assert.equal(input?.k === "user" && input.receipts?.[0].status, status);
    assert.deepEqual(input?.k === "user" && input.checks, ["test:go test", "file:report"]);
    const receipt = result.items.find((it) => it.k === "sys");
    assert.deepEqual(receipt?.verification, verification);
    if (!verification) assert.equal(receipt, undefined);
    if (verification) assert.equal(receipt?.k === "sys" && receipt.from, 1);
  }
});

test("why a turn was blocked stays in the feed, and its message can be retried", () => {
  for (const [error, key, vars] of [
    ["重启前的工具 bash 缺少执行结果，请先核对是否已生效。", "chat.toolUnconfirmed", { tool: "bash" }],
    ["本机 Agent 上次执行被中断，请先检查工作区再手动重试。", "chat.cliInterrupted", { error: "本机 Agent 上次执行被中断，请先检查工作区再手动重试。" }],
    ["other reason", "chat.turnBlocked", { error: "other reason" }],
  ] as const) {
    const view = project([
      ev(1, "message/user", { text: "deploy", to: "a" }, ""),
      ev(2, "turn/start", { input: "task" }, "a"),
      ev(3, "turn/end", { input: "task", status: "blocked", error }, "a"),
    ]);
    const row = view.items.at(-1);
    assert.equal(row?.k, "sys");
    assert.deepEqual(row?.k === "sys" && [row.tone, row.key, row.vars], ["error", key, vars]);
    assert.deepEqual(view.lastTurn.a, { item: "1", from: 1 });
  }
});

test("a request to steer is confirmed only after the message actually joins", () => {
  const view = project([
    ev(1, "message/user", { text: "original", to: "a" }, ""),
    ev(2, "turn/start", { input: "first" }, "a"),
    ev(3, "message/user", { text: "correction", to: "a", joined: true }, ""),
  ]);
  assert.deepEqual(view.items.filter((it) => it.k === "user").map((it) => it.joined), [undefined, true]);
});

test("local rendering keeps one video card and the editable project across progress and completion", () => {
  const start = ev(1, "media/video-job", { job: "v", status: "started", model: "local/render", project: "demo.json" });
  const update = ev(2, "media/video-job", { job: "v", status: "progress", percent: 40 });
  const pending = project([start, update]).items.find(x => x.k === "media");
  assert.equal(pending?.percent, 40);
  const cards = project([start, update, ev(3, "media/generated", { job: "v", kind: "video", path: "generated/demo.mp4" }), ev(4, "media/video-job", { job: "v", status: "done" })]).items.filter(x => x.k === "media");
  assert.equal(cards.length, 1);
  assert.equal(cards[0].project, "demo.json");
  assert.equal(cards[0].status, "done");
});

test("a local AI shot reports its own progress without an editing project", () => {
  const view = project([
    ev(1, "media/video-job", { job: "a", status: "started", local: true, model: "comfyui/ltx" }),
    ev(2, "media/video-job", { job: "b", status: "started", model: "remote/video" }),
    ev(3, "media/video-job", { job: "a", status: "progress", percent: 25 }),
  ]);
  const cards = view.items.filter((it) => it.k === "media");
  assert.equal(cards[0].local, true);
  assert.equal(cards[0].percent, 25);
  assert.equal(cards[0].project, undefined);
  assert.equal(cards[1].local, undefined);
  assert.equal(cards[1].percent, undefined);
});

test("an internal primary report never appears as an owner message or snippet", () => {
  const events = [ev(1, "message/user", { inputId: "job", to: "a1", from: "primary-report", text: "internal payload" })];
  assert.deepEqual(project(events).items, []);
  assert.equal(lastSnippet(events), null);
});

test("replaying a file-only publish keeps the artifact's title, folder and type", () => {
  const info = { url: "open-artifacts://artifact/a1", title: "Demo", root: "/w/demo", type: "page" };
  const log = [
    ev(1, "turn/start", { input: "x" }),
    ev(2, "open-artifact/artifact", { ...info, viewUrl: "http://127.0.0.1:4800/a/a1" }),
    ev(3, "open-artifact/artifact", { url: info.url, viewUrl: "http://127.0.0.1:4801/a/a1" }),
  ];
  const turn = project(log).items.find((x) => x.k === "turn");
  assert.ok(turn && turn.k === "turn");
  const cards = turn.parts.filter((x) => x.k === "artifact");
  assert.equal(cards.length, 1);
  assert.deepEqual(cards[0].a, { ...info, viewUrl: log[2].data.viewUrl, agent: "a1" });
});

test("progress and corrected drafts stay separate from the verified answer", () => {
  const log = [
    ev(1, "turn/start", { input: "i1" }),
    ev(2, "message/assistant", { message: { parts: [{ type: "text", text: "Inspecting", meta: { phase: "commentary" } }] } }),
    ev(3, "message/assistant", { message: { parts: [{ type: "text", text: "41" }] } }),
    ev(4, "agent/inject", { source: "verify", text: "check the value" }),
    ev(5, "message/assistant", { message: { parts: [
      { type: "text", text: "Checking", meta: { phase: "commentary" } },
      { type: "text", text: "42", meta: { phase: "final_answer" } },
    ] } }),
    ev(6, "turn/end", { input: "i1", status: "completed", verification: { reviewed: true, passed: true, evidence: ["read_file#5"] } }),
  ];
  const out = project(log);
  const turn = out.items.find((x) => x.k === "turn");
  assert.ok(turn && turn.k === "turn");
  assert.deepEqual(turn.parts.filter((p) => p.k === "msg").map((m) => [m.it.text, m.narration]), [["Inspecting", true], ["41", true], ["42", false]]);
  assert.equal(lastSnippet(log)?.text, "42");
});

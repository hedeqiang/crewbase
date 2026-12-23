import test from "node:test";
import assert from "node:assert/strict";
import { enableTsResolve } from "./test-resolve.mjs";
import type { SessionEvent } from "../src/api.ts";

enableTsResolve();
const { sessionNotice } = await import("../src/lib/sessionNotice.ts");
const { createSessionSync } = await import("../src/lib/sessionSync.ts");
const { getLang, loadLang, t } = await import("../src/i18n.ts");
await loadLang(getLang());

const event = (seq: number, type: string, data: object = {}, agent = "a"): SessionEvent => ({
  v: 1, session: "chat", agent, type, seq, time: new Date(seq * 10000).toISOString(), data,
});

test("only the first fallback in each agent's turn toasts, even across long gaps", () => {
  const log: SessionEvent[] = [];
  const push = (type: string, agent = "a") => {
    log.push(event(log.length + 1, type, { reason: "quota_exhausted", detail: "provider internals" }, agent));
    return sessionNotice(log, { agentName: "Assistant" });
  };
  assert.equal(push("mode/changed"), undefined);
  assert.equal(push("model/chosen"), undefined);
  assert.equal(push("turn/start"), undefined);
  assert.equal(push("model/switched")?.text, t("chat.modelSwitched", { agent: "Assistant", reason: t("chat.reason.quota_exhausted") }));
  push("turn/start", "b");
  assert.ok(push("model/switched", "b"));
  assert.equal(push("model/switched"), undefined);
  push("turn/end", "b");
  assert.equal(push("model/switched"), undefined);
  push("turn/end");
  push("turn/start");
  assert.ok(push("model/switched"));
});

test("an error plus its terminal event only alerts once, then the next stop is independent", () => {
  const log = [event(1, "turn/start"), event(2, "turn/error", { error: "HTTP 429 private error" })];
  assert.deepEqual(sessionNotice(log), { text: t("chat.turnFailed", { error: t("turnErr.rateLimited") }), kind: "error" });
  log.push(event(3, "turn/end", { status: "failed" }));
  assert.equal(sessionNotice(log), undefined);
  log.push(event(4, "turn/start"), event(5, "turn/end", { status: "cancelled" }));
  assert.deepEqual(sessionNotice(log), { text: t("chat.turnCancelled") });
  assert.equal(sessionNotice(log, { channel: true }), undefined, "a channel action already confirms the whole stop");
  for (const status of ["failed", "incomplete", "refused"]) {
    assert.equal(sessionNotice([event(6, "turn/end", { status, error: "timeout" })])?.kind, "error");
  }
  assert.equal(sessionNotice([event(7, "turn/end", { status: "blocked", verification: { passed: false } })]), undefined);
  assert.equal(sessionNotice([event(7, "turn/end", { status: "blocked", error: "x" })]), undefined, "the reason stays in the feed");
  assert.equal(sessionNotice([event(8, "turn/end", { status: "completed" })]), undefined);
});

test("queue changes and rejected inputs use short, transient copy", () => {
  assert.equal(sessionNotice([event(1, "queue/paused")])?.text, t("chat.paused"));
  assert.equal(sessionNotice([event(2, "queue/resumed")])?.text, t("chat.resumed"));
  const notice = sessionNotice([event(3, "notice", { text: "reason\n".repeat(300), rejectedInput: "in" })]);
  assert.equal(notice?.kind, "error");
  assert.ok(notice && notice.text.length <= 160 && !notice.text.includes("\n"));
});

test("history, duplicate pushes, gap repairs and reconnects do not replay alerts", async () => {
  let log: SessionEvent[] | undefined;
  const alerts: string[] = [];
  const server = [event(1, "turn/start"), event(2, "model/switched")];
  const sync = createSessionSync({
    read: () => log,
    fetch: async () => ({ meta: { id: "chat", kind: "agent", created: server[0].time }, events: [...server] }),
    append(_id, added, meta) {
      log = [...(log ?? []), ...added];
      if (!meta) {
        const notice = sessionNotice(log);
        if (notice) alerts.push(notice.text);
      }
    },
    fail: (_id, e) => assert.fail(String(e)),
  });
  await sync.load("chat");
  sync.receive(event(3, "model/switched"));
  sync.receive(event(4, "turn/end", { status: "cancelled" }));
  sync.receive(event(4, "turn/end", { status: "cancelled" }));
  server.push(event(5, "turn/start"), event(6, "turn/end", { status: "failed" }));
  sync.receive(server.at(-1)!);
  await sync.load("chat");
  sync.disconnect();
  await sync.load("chat");
  assert.deepEqual(alerts, [t("chat.turnCancelled")]);
});

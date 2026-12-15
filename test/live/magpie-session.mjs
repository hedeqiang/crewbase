// Started by TestMagpieWebhookSession with an isolated loopback gateway.
// Read credentials from stdin so they never appear in process arguments.
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { createSessionSync } from "../../apps/web/src/lib/sessionSync.ts";
import { createStreamBuffer } from "../../apps/web/src/lib/streamBuffer.ts";
import { enableTsResolve } from "../../apps/web/scripts/test-resolve.mjs";

enableTsResolve();
const { project } = await import("../../apps/web/src/projection.ts");
const { base, token, session, job, secret, code } = JSON.parse(readFileSync(0, "utf8"));
assert.equal(new URL(base).hostname, "127.0.0.1");
const headers = { Authorization: "Bearer " + token };
const source = await fetch(base + "/api/events", { headers });
assert.equal(source.status, 200);

async function page(since) {
  const res = await fetch(base + "/api/sessions/" + session + "/events?since=" + since, { headers });
  assert.equal(res.status, 200);
  return res.json();
}

async function trigger(key, expected) {
  const res = await fetch(base + "/api/hooks/" + job, {
    method: "POST",
    headers: { "X-Crewbase-Secret": key, "Idempotency-Key": code, "Content-Type": "application/json" },
    body: JSON.stringify({ status: code }),
  });
  assert.equal(res.status, expected);
  await res.text();
}

let events;
let streams = {};
const buffer = createStreamBuffer((update) => { streams = update(streams); });
const initial = await page(0);
let release;
const held = new Promise((resolve) => { release = resolve; });
let reads = 0;
let failure;
const sync = createSessionSync({
  read: () => events,
  fetch: (_, since) => ++reads === 1 ? held : page(since),
  append(id, added) {
    events = [...(events ?? []), ...added];
    streams = buffer.settle(streams, id, added);
  },
  fail: (_, err) => { failure = err; },
});
const load = sync.load(session);
await trigger("invalid", 401);
await Promise.all([trigger(secret, 200), trigger(secret, 200)]);

let pending = "";
let streamed = "";
let ended = false;
for await (const bytes of source.body.pipeThrough(new TextDecoderStream())) {
  const frames = (pending + bytes).split("\n\n");
  pending = frames.pop();
  for (const frame of frames) {
    const match = /^event: (agent\.stream|session\.event)\ndata: (.+)$/s.exec(frame);
    if (!match) continue;
    const data = JSON.parse(match[2]);
    if (data.session !== session) continue;
    if (match[1] === "agent.stream") {
      buffer.push(data);
      if (data.chunk.type === "text") streamed += data.chunk.text;
    } else {
      sync.receive(data);
      if (data.type === "turn/end") {
        assert.equal(data.data.status, "completed");
        ended = true;
        break;
      }
    }
  }
  if (ended) break;
}
assert.ok(ended && streamed.includes(code), "missing live reply");
release(initial);
await load;
if (failure) throw failure;
assert.equal(reads, 2);
assert.deepEqual(streams, {});
const messages = events.filter((e) => e.type === "message/assistant");
assert.equal(messages.length, 1);
assert.equal(messages[0].data.model.provider, "magpie");
const turn = project(events).items.find((item) => item.k === "turn");
assert.equal(turn.open, false);
assert.equal(turn.parts.find((p) => p.k === "msg").it.text.trim(), streamed.trim());
const final = await page(0);
assert.deepEqual(events.map((ev) => ev.seq), final.events.slice(0, events.length).map((ev) => ev.seq));
console.log(messages[0].data.model.model, code, "matched one streamed answer and one closed Web turn");

import test from "node:test";
import assert from "node:assert/strict";
import { decodeDrafts, draftStorageKey, encodeDrafts } from "../src/lib/draftStorage.ts";

const q = { seq: 15, who: "Bo", text: "选几点？" };

test("channel and topic drafts retain separate reply targets across a reload", () => {
  const drafts = { s: "main", "s#t2": "10 点", "s#t3": "other" };
  const replyTo = { s: { ...q, seq: 1 }, "s#t2": q };
  assert.deepEqual(decodeDrafts(encodeDrafts({ drafts, replyTo })), { drafts, replyTo });
  assert.deepEqual(decodeDrafts(encodeDrafts({ drafts, replyTo: {} })), { drafts, replyTo: {} });
  assert.deepEqual(decodeDrafts(encodeDrafts({ drafts: { "s#t2": " " }, replyTo })), { drafts: {}, replyTo: {} });
});

test("accepts old text drafts and rejects malformed reply targets", () => {
  assert.deepEqual(decodeDrafts('{"s":"hello","other":{"text":"no","reply":{"seq":0}}}'), { drafts: { s: "hello" }, replyTo: {} });
  assert.deepEqual(decodeDrafts("?"), { drafts: {}, replyTo: {} });
  const drafts = Object.fromEntries(Array.from({ length: 55 }, (_, i) => ["s" + i, "ok"]));
  const saved = decodeDrafts(encodeDrafts({ drafts, replyTo: { s4: q } }));
  assert.equal(Object.keys(saved.drafts).length, 50);
  assert.equal(saved.replyTo.s4, undefined);
});

test("draft keys keep team members, direct owners and relay hosts separate", () => {
  const owner = { id: "", role: "owner" };
  const bob = { id: "b", role: "member" };
  assert.equal(draftStorageKey(owner), "drafts");
  assert.notEqual(draftStorageKey(owner), draftStorageKey(bob));
  assert.notEqual(draftStorageKey(bob), draftStorageKey({ ...bob, id: "a" }));
  assert.notEqual(draftStorageKey(owner, "host"), draftStorageKey(owner));
  assert.notEqual(draftStorageKey(bob, "first"), draftStorageKey(bob, "second"));
});

import test from "node:test";
import assert from "node:assert/strict";
import { libraryRefs } from "../src/components/conversation/libraryRefs.ts";
import type { TurnPart } from "../src/projection.ts";

const ref = { id: 1, team: "a", name: "notes.md", created: "2026-12-01", from: 0, to: 14, sha256: "a".repeat(64), digest: "b".repeat(64) };
function part(data: unknown, isError = false, name = "library_read"): TurnPart {
  const call = { id: "call-1", name, args: { id: 1 } };
  return { k: "steps", id: "step-1", steps: [{ call, time: "", result: { name, callId: call.id, content: JSON.stringify(ref), isError, data } }] };
}

test("source cards only trust structured reads from this team", () => {
  const parts = [part(null), part(ref, true), part(ref, false, "other"), part({ ...ref, digest: "bad" }), part({ ...ref, team: "b" }), part({ ...ref, from: 15 })];
  assert.equal(libraryRefs(parts, "a").refs.size, 0);
});

test("source cards combine repeat reads and flag different versions of the same document", () => {
  const parts = [part(ref), part(ref), part({ ...ref, from: 14, to: 28 })];
  const result = libraryRefs(parts, "a");
  assert.equal(result.refs.size, 2);
  assert.equal(result.conflict, false);
  const next = { ...ref, sha256: "c".repeat(64) };
  assert.equal(libraryRefs([...parts, part(next)], "a").conflict, true);
  assert.equal(libraryRefs([...parts, part({ ...next, created: "2026-12-03" })], "a").conflict, false);
});

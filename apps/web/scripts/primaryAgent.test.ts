import { test } from "node:test";
import assert from "node:assert/strict";
import { localizePrimaries, localizePrimary, PRIMARY_SEED } from "../src/lib/primaryAgent.ts";
import { memberHandles, mentionHandle } from "../src/lib/channelRouting.ts";

const en = { name: "Assistant", role: "Plans, coordinates and reviews" };
const seeded = { id: "primary", primary: true, name: PRIMARY_SEED.name, role: PRIMARY_SEED.role };

test("the seeded primary assistant reads in English, and keeps the daemon's name", () => {
  assert.deepEqual(localizePrimary(seeded, en), { id: "primary", primary: true, name: "Assistant", role: en.role, serverName: "主助理" });
});

test("a Chinese interface, an edited name and other agents stay as they are", () => {
  assert.equal(localizePrimary(seeded, null), seeded);
  const renamed = { ...seeded, name: "Ada" };
  assert.deepEqual(localizePrimary(renamed, en), { ...renamed, role: en.role });
  const edited = { ...seeded, name: "Ada", role: "写代码" };
  assert.equal(localizePrimary(edited, en), edited);
  const other = { ...seeded, primary: false };
  assert.equal(localizePrimary(other, en), other);
});

test("a map without a seeded primary is returned as is; a second pass changes nothing", () => {
  const plain = { a: { id: "a", name: "主助理" } };
  assert.equal(localizePrimaries(plain, en), plain);
  const once = localizePrimaries({ primary: seeded, a: plain.a }, en);
  assert.equal(once.primary.name, "Assistant");
  assert.equal(once.a, plain.a);
  assert.equal(localizePrimaries(once, en), once);
});

test("channel mentions keep resolving against the daemon's name", () => {
  const shown = localizePrimary(seeded, en);
  const handles = memberHandles([shown, { id: "dev", name: "Dev" }]);
  assert.equal(handles.get("主助理"), "primary");
  assert.equal(handles.has("assistant"), false);
  assert.equal(mentionHandle(shown, handles), "primary");
  assert.equal(mentionHandle({ id: "dev", name: "Dev" }, handles), "Dev");
});

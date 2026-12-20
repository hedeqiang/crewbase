import test from "node:test";
import assert from "node:assert/strict";
import { enableTsResolve } from "./test-resolve.mjs";

enableTsResolve();

if (typeof (globalThis as any).window === "undefined") {
  (globalThis as any).window = {
    matchMedia: () => ({ matches: false, addEventListener() {}, removeEventListener() {} }),
  };
}

const { parse, format } = await import("../src/router.ts");
const { isSettingsSection } = await import("../src/store.ts");

test("isSettingsSection validates known sections and rejects unknown ones", () => {
  assert.equal(isSettingsSection("general"), true);
  assert.equal(isSettingsSection("models"), true);
  assert.equal(isSettingsSection("webhooks"), true);
  assert.equal(isSettingsSection("keys"), true);
  assert.equal(isSettingsSection("nonexistent"), false);
  assert.equal(isSettingsSection("__proto__"), false);
  assert.equal(isSettingsSection(undefined), false);
});

test("parse handles chat, panel query params, settings, desk, legacy routes, and unknown hashes", () => {
  assert.deepEqual(parse("#/"), { view: "chat" });
  assert.deepEqual(parse("#/c/sess%201?panel=files&file=README.md"), {
    view: "chat",
    session: "sess 1",
    panel: "files",
    file: "README.md",
    doc: undefined,
    sub: undefined,
  });
  // Unknown panel tab is ignored safely
  assert.equal(parse("#/c/s1?panel=bogus")?.panel, undefined);
  // Plugin panel tab ui:* is accepted
  assert.equal(parse("#/c/s1?panel=ui:demo")?.panel, "ui:demo");

  // Settings section validation
  assert.deepEqual(parse("#/settings/models"), { view: "settings", section: "models", tab: undefined });
  assert.deepEqual(parse("#/settings/invalid-section"), { view: "settings", section: undefined, tab: undefined });

  // Legacy settings/library & library routes redirect to desk
  assert.deepEqual(parse("#/settings/library?item=42"), { view: "desk", desk: "library", item: 42 });
  assert.deepEqual(parse("#/library/7"), { view: "desk", desk: "library", item: 7 });
  assert.deepEqual(parse("#/desk/memory"), { view: "desk", desk: "memory", item: undefined });
  assert.deepEqual(parse("#/new-agent"), { view: "newAgent" });

  // Malformed URI encoding does not throw
  assert.equal(parse("#/c/%E0%A4%A")?.session, "%E0%A4%A");

  // Non-app hashes return null
  assert.equal(parse("#/pair?code=1234"), null);
});

test("format serializes locations back to canonical hashes", () => {
  assert.equal(format({ view: "chat" }), "#/");
  assert.equal(format({ view: "chat", session: "s1", panel: "files", file: "a/b.ts" }), "#/c/s1?panel=files&file=a%2Fb.ts");
  assert.equal(format({ view: "settings", section: "keys" }), "#/settings/keys");
  assert.equal(format({ view: "desk", desk: "library", item: 12 }), "#/desk/library?item=12");
  assert.equal(format({ view: "newAgent" }), "#/new-agent");
});

test("a channel's open topic is part of the address", () => {
  assert.equal(format({ view: "chat", session: "ch1", topic: 27 }), "#/c/ch1?topic=27");
  assert.equal(parse("#/c/ch1?topic=27")?.topic, 27);
  assert.equal(parse("#/c/ch1?topic=x")?.topic, undefined);
  assert.equal(parse("#/c/ch1?topic=0")?.topic, undefined);
  assert.equal(parse("#/c/ch1?topic=9007199254740992")?.topic, undefined);
  assert.equal(parse("#/c/ch1")?.topic, undefined);
});

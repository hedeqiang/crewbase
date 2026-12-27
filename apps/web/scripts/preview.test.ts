import test from "node:test";
import assert from "node:assert/strict";
import { addrOf, artifactURLAt, isSafeFrameURL, localLinks } from "../src/lib/previewUrl.ts";

test("isSafeFrameURL allows http/https and rejects non-http protocols", () => {
  assert.equal(isSafeFrameURL("http://127.0.0.1:5173/app"), true);
  assert.equal(isSafeFrameURL("https://example.com/demo"), true);
  assert.equal(isSafeFrameURL("javascript:alert(1)"), false);
  assert.equal(isSafeFrameURL("data:text/html,<h1>x</h1>"), false);
  assert.equal(isSafeFrameURL("file:///tmp/index.html"), false);
  assert.equal(isSafeFrameURL("not-a-url"), false);
});

test("isSafeFrameURL rejects same-origin URLs when location is defined", () => {
  const prev = (globalThis as any).location;
  try {
    (globalThis as any).location = { origin: "http://127.0.0.1:3000" };
    assert.equal(isSafeFrameURL("http://127.0.0.1:3000/secret"), false);
    assert.equal(isSafeFrameURL("http://127.0.0.1:3000/"), false);
    assert.equal(isSafeFrameURL("http://127.0.0.1:5173/"), true);
    assert.equal(isSafeFrameURL("http://localhost:3000/"), true);
  } finally {
    if (prev === undefined) delete (globalThis as any).location;
    else (globalThis as any).location = prev;
  }
});

test("localLinks extracts localhost links outside code, normalizes 0.0.0.0, skips same-origin, caps at 3", () => {
  const prev = (globalThis as any).location;
  try {
    (globalThis as any).location = { origin: "http://127.0.0.1:3000" };
    const text = [
      "Ignored inline: `http://localhost:4000`",
      "```",
      "http://localhost:4001",
      "```",
      "Same origin skipped: http://127.0.0.1:3000/app",
      "Open http://0.0.0.0:5173/demo, http://localhost:8080/api?x=1.",
      "Also http://127.0.0.1:9000 and http://[::1]:7000/extra",
    ].join("\n");

    assert.deepEqual(localLinks(text), [
      "http://127.0.0.1:5173/demo",
      "http://localhost:8080/api?x=1",
      "http://127.0.0.1:9000",
    ]);
  } finally {
    if (prev === undefined) delete (globalThis as any).location;
    else (globalThis as any).location = prev;
  }
});

test("addrOf formats host and path cleanly", () => {
  assert.equal(addrOf("http://127.0.0.1:5173/"), "127.0.0.1:5173");
  assert.equal(addrOf("http://localhost:8080/docs?v=2"), "localhost:8080/docs?v=2");
  assert.equal(addrOf("bad-url"), "bad-url");
});

test("saved artifact URLs use the new loopback port without losing the viewer path", () => {
  const home = "http://127.0.0.1:56002/";
  assert.equal(artifactURLAt("http://127.0.0.1:54901/document/abc?at=review#part", home), home + "document/abc?at=review#part");
  assert.equal(artifactURLAt("http://localhost:4800/a/art_1", home), home + "a/art_1");
  assert.equal(artifactURLAt("http://localhost:4301//example.org/hi", home), home + "/example.org/hi");
  for (const bad of ["https://example.org/", "javascript:alert(1)", "http://localhost@invalid.test/", "http://user@localhost/"]) {
    assert.equal(artifactURLAt(bad, home), null);
    assert.equal(artifactURLAt(home, bad), null);
  }
});

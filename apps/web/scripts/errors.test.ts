import test from "node:test";
import assert from "node:assert/strict";
import { enableTsResolve } from "./test-resolve.mjs";

enableTsResolve();

const { describeError, errStatus, errName, errCode, rawErr } = await import("../src/lib/errors.ts");
const { isChunkError, reloadOnce } = await import("../src/lib/chunks.ts");
const { nextDelay } = await import("../src/lib/usePolling.ts");
const { fenceLang } = await import("../src/lib/highlight.ts");

// a translator that shows which key (and vars) were used
const tr = (k: string, v?: Record<string, string | number>) => (v ? `${k}(${Object.entries(v).map(([a, b]) => `${a}=${b}`).join(",")})` : k);
const apiErr = (status: number, message: string, code = "") => Object.assign(new Error(message), { status, code });

test("describeError: network failures read as one friendly line", () => {
  assert.equal(describeError(new TypeError("Failed to fetch"), tr as any), "err.network");
  assert.equal(describeError(new TypeError("NetworkError when attempting to fetch resource."), tr as any), "err.network");
  assert.equal(describeError(new TypeError("Load failed"), tr as any), "err.network");
  assert.equal(describeError(apiErr(0, ""), tr as any), "err.network");
});

test("describeError: generic status texts become the friendly reason", () => {
  assert.equal(describeError(apiErr(404, "Not Found"), tr as any), "err.notFound");
  assert.equal(describeError(apiErr(500, "Internal Server Error"), tr as any), "err.server");
  assert.equal(describeError(apiErr(503, ""), tr as any), "err.unavailable");
  assert.equal(describeError(apiErr(429, "http_429"), tr as any), "err.rateLimited");
  assert.equal(describeError(apiErr(418, ""), tr as any), "err.http(status=418)");
});

test("describeError: the backend's own detail is kept", () => {
  // 4xx the backend explains itself: its words alone
  assert.equal(describeError(apiErr(400, "name is required"), tr as any), "name is required");
  assert.equal(describeError(apiErr(404, "agent bob not found"), tr as any), "agent bob not found");
  // server-side trouble: the reason, then the detail
  assert.equal(describeError(apiErr(500, "disk full"), tr as any), "err.withDetail(reason=err.server,detail=disk full)");
  assert.equal(describeError(apiErr(504, "upstream slow"), tr as any), "err.withDetail(reason=err.timeout,detail=upstream slow)");
});

test("describeError: plain errors and odd values", () => {
  assert.equal(describeError(new Error("boom"), tr as any), "boom");
  assert.equal(describeError("just a string", tr as any), "just a string");
  assert.equal(describeError({ foo: 1 }, tr as any), '{"foo":1}');
  assert.equal(describeError(undefined, tr as any), "err.unknown");
  assert.equal(describeError(Object.assign(new Error("x"), { name: "TimeoutError" }), tr as any), "err.timeout");
});

test("errStatus / errName / errCode / rawErr read unknown values safely", () => {
  assert.equal(errStatus(apiErr(409, "x")), 409);
  assert.equal(errStatus(null), undefined);
  assert.equal(errStatus({ status: "404" }), undefined);
  assert.equal(errName(new TypeError("x")), "TypeError");
  assert.equal(errName(42), "");
  assert.equal(errCode(apiErr(400, "x", "workspace_missing")), "workspace_missing");
  assert.equal(errCode("nope"), "");
  assert.equal(rawErr(new Error("m")), "m");
  assert.equal(rawErr(null), "");
});

test("isChunkError recognises failed dynamic imports", () => {
  assert.equal(isChunkError(new TypeError("Failed to fetch dynamically imported module: https://x/assets/Panel-abc.js")), true);
  assert.equal(isChunkError(new TypeError("Importing a module script failed.")), true);
  assert.equal(isChunkError(new Error("Unable to preload CSS for /assets/x.css")), true);
  assert.equal(isChunkError(Object.assign(new Error("x"), { name: "ChunkLoadError" })), true);
  assert.equal(isChunkError(new Error("Cannot read properties of undefined")), false);
  assert.equal(isChunkError(null), false);
});

test("reloadOnce reloads at most once a minute", () => {
  const mem = new Map<string, string>();
  const store = { getItem: (k: string) => mem.get(k) ?? null, setItem: (k: string, v: string) => void mem.set(k, v) };
  let reloads = 0;
  const reload = () => void reloads++;
  assert.equal(reloadOnce(store, 1_000_000, reload), true);
  assert.equal(reloadOnce(store, 1_030_000, reload), false);
  assert.equal(reloads, 1);
  // a later upgrade in the same tab heals again
  assert.equal(reloadOnce(store, 1_100_000, reload), true);
  assert.equal(reloads, 2);
  // no storage: no guard, so no automatic reload
  assert.equal(reloadOnce(null, 0, reload), false);
  const broken = { getItem: () => { throw new Error("denied"); }, setItem: () => {} };
  assert.equal(reloadOnce(broken, 0, reload), false);
  assert.equal(reloads, 2);
});

test("nextDelay backs off after failures, up to the cap", () => {
  assert.equal(nextDelay(4000, 0), 4000);
  assert.equal(nextDelay(4000, 1), 8000);
  assert.equal(nextDelay(4000, 3), 32_000);
  assert.equal(nextDelay(4000, 10), 60_000);
  assert.equal(nextDelay(4000, 2, 10_000), 10_000);
  // an interval longer than the cap is never shortened
  assert.equal(nextDelay(120_000, 2), 120_000);
});

test("fenceLang maps fence tags to loadable grammars", () => {
  assert.equal(fenceLang("ts"), "typescript");
  assert.equal(fenceLang("TypeScript"), "typescript");
  assert.equal(fenceLang("sh"), "bash");
  assert.equal(fenceLang("shell"), "bash");
  assert.equal(fenceLang("golang"), "go");
  assert.equal(fenceLang("html"), "xml");
  assert.equal(fenceLang("yml"), "yaml");
  assert.equal(fenceLang("py"), "python");
  assert.equal(fenceLang("mermaid"), "");
  assert.equal(fenceLang("brainfuck"), "");
  assert.equal(fenceLang(undefined), "");
});

test("a failed turn's provider error reads as a plain reason", async () => {
  const { turnErrorKey } = await import("../src/lib/turnError.ts");
  assert.equal(turnErrorKey("magpie: bad_request: HTTP 400: DeepSeek: The `reasoning_content` in the thinking mode must be passed back"), "turnErr.rejected");
  assert.equal(turnErrorKey("openai: HTTP 429: Too Many Requests"), "turnErr.rateLimited");
  assert.equal(turnErrorKey("anthropic: HTTP 529: overloaded_error"), "turnErr.down");
  assert.equal(turnErrorKey("dial tcp 127.0.0.1:3425: connect: connection refused"), "turnErr.network");
  assert.equal(turnErrorKey("prompt is too long: 210000 tokens > 200000 maximum"), "turnErr.context");
  assert.equal(turnErrorKey("insufficient_quota: You exceeded your current quota"), "turnErr.quota");
  assert.equal(turnErrorKey("something odd happened"), undefined);
});

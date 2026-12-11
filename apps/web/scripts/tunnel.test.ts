import test from "node:test";
import assert from "node:assert/strict";
import { apiFetch, b64, b64urlDecode, concat, nonce, unb64, enableRelay, viaRelay } from "../src/tunnel.ts";

test("tunnel binary framing helpers round-trip correctly", () => {
  const raw = new Uint8Array([0, 1, 2, 127, 128, 255]);
  assert.deepEqual(unb64(b64(raw)), raw);
  assert.deepEqual(unb64(undefined), new Uint8Array());

  // base64url without padding ("hello world")
  const decoded = b64urlDecode("aGVsbG8gd29ybGQ");
  assert.equal(new TextDecoder().decode(decoded), "hello world");

  // concat joins arbitrary chunks in order
  const joined = concat(new Uint8Array([1, 2]), new Uint8Array(), new Uint8Array([3, 4, 5]));
  assert.deepEqual(joined, new Uint8Array([1, 2, 3, 4, 5]));
});

test("nonce encodes big-endian 64-bit counter in bytes 4..11", () => {
  const n0 = nonce(0);
  assert.equal(n0.length, 12);
  assert.deepEqual(n0, new Uint8Array(12));

  const n258 = nonce(258);
  assert.equal(n258[10], 1);
  assert.equal(n258[11], 2);
  assert.equal(new DataView(n258.buffer).getBigUint64(4), 258n);
});

test("apiFetch through relay rejects immediately on already-aborted signal", async () => {
  enableRelay({ host: "test-host", key: "AAAA" });
  assert.equal(viaRelay(), true);
  const ac = new AbortController();
  ac.abort();
  await assert.rejects(
    () => apiFetch("/api/ping", { signal: ac.signal }),
    (err: any) => err?.name === "AbortError",
  );
});

test("apiFetch reconnects cleanly after a failed WebSocket handshake", async () => {
  const prevWS = (globalThis as any).WebSocket;
  const prevLoc = (globalThis as any).location;
  let attempts = 0;

  class MockWS {
    binaryType = "arraybuffer";
    onerror: (() => void) | null = null;
    onclose: ((e: { code: number }) => void) | null = null;
    onopen: (() => void) | null = null;
    onmessage: ((m: { data: ArrayBuffer }) => void) | null = null;
    constructor(_url: string) {
      attempts++;
      queueMicrotask(() => {
        this.onclose?.({ code: 4404 });
      });
    }
    send() {}
    close() {}
  }

  try {
    (globalThis as any).WebSocket = MockWS;
    (globalThis as any).location = { protocol: "https:", host: "relay.example" };
    enableRelay({ host: "offline-host", key: "AAAA" });

    await assert.rejects(() => apiFetch("/api/agents"), /host offline/);
    await assert.rejects(() => apiFetch("/api/agents"), /host offline/);
    // Second call must initiate a fresh connection attempt instead of sticking on a stale rejected promise
    assert.equal(attempts, 2);
  } finally {
    (globalThis as any).WebSocket = prevWS;
    if (prevLoc === undefined) delete (globalThis as any).location;
    else (globalThis as any).location = prevLoc;
  }
});

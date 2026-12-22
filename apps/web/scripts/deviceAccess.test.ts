import test from "node:test";
import assert from "node:assert/strict";
import { directPairLink, pairingRoutes } from "../src/lib/deviceAccess.ts";
import { pairParams } from "../src/lib/pairParams.ts";

const url = "https://desk.example.ts.net:8443";
const local = "http://127.0.0.1:7788";

test("pairing never hands a phone a loopback URL, an inactive mapping or a public Funnel", () => {
  for (const origin of [local, "http://localhost", "http://[::1]:7788"]) {
    assert.deepEqual(pairingRoutes(origin, false), []);
    for (const state of ["available", "stopped", "public", "conflict"] as const) {
      assert.deepEqual(pairingRoutes(origin, false, { state, url }), []);
    }
    for (const invalid of ["http://desk.example.ts.net", "https://desk.example.ts.net.bad.org", url + "/path"]) {
      assert.deepEqual(pairingRoutes(origin, false, { state: "ready", url: invalid }), []);
    }
  }
});

test("a private invitation uses the same one-time code flow as a direct connection", () => {
  const tail = { state: "ready", url } as const;
  assert.deepEqual(pairingRoutes(local, false, tail), [{ via: "tailscale", origin: url }]);
  assert.deepEqual(pairingRoutes(local, true, tail), [{ via: "relay" }, { via: "tailscale", origin: url }]);
  const invite = new URL(directPairLink(url, "ABCD-1234"));
  assert.equal(invite.origin, url);
  assert.equal(invite.search, "");
  assert.deepEqual(pairParams(invite.hash), { code: "ABCD-1234", relay: null });
});

test("a direct sidecar or LAN connection works without a host CLI", () => {
  assert.deepEqual(pairingRoutes(url, false), [{ via: "tailscale", origin: url }]);
  const lan = "http://192.168.1.2:7788";
  assert.deepEqual(pairingRoutes(lan, false), [{ via: "lan", origin: lan }]);
  assert.deepEqual(pairingRoutes(lan, true), [{ via: "relay" }]);
});

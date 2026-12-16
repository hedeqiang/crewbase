import test from "node:test";
import assert from "node:assert/strict";
import { cloudOrigin, forwardCommand, machineKey, machineURL, parsePort, rememberMachine, type Machine } from "../src/lib/machines.ts";

const ssh = { kind: "ssh", address: "dev@build-1", port: 0, service: 7788, local: 17788, name: "studio" } as const;

test("machine URLs use HTTPS or a loopback port without credentials or local chat state", () => {
  assert.equal(cloudOrigin(" Crew.example.com:9000 "), "https://crew.example.com:9000");
  assert.equal(cloudOrigin("http://[::1]:7788/"), "http://[::1]:7788");
  assert.equal(machineURL(ssh), "http://127.0.0.1:17788/?runOn=ssh");
  assert.equal(machineURL({ kind: "cloud", address: "https://crew.example.com/", name: "dev" }), "https://crew.example.com/?runOn=cloud");
  for (const input of ["", "http://example.com", "http://localhost.example.com", "https://a:b@host", "https://crew.test/?token=x", "https://host/#/c/id", "host/subpath", "file:///tmp", "javascript:alert(1)", "http://127.0.0.1:0"]) {
    assert.equal(cloudOrigin(input), null, input);
  }
});

test("SSH is a single destination with numeric ports and no shell syntax", () => {
  assert.equal(forwardCommand(ssh), "ssh -NT -o ExitOnForwardFailure=yes -L 127.0.0.1:17788:127.0.0.1:7788 -- dev@build-1");
  assert.match(forwardCommand({ ...ssh, port: 2222 }), /-p 2222 /);
  for (const address of ["-v", "user@-p", "host:22", "a@b@c", "dev; other", "a b", "x\ny", "$(cmd)", "key=value"]) {
    assert.equal(forwardCommand({ ...ssh, address }), "");
  }
  for (const raw of ["", "0", "65536", "-1", "1.5", "0x1f", "1e3"]) {
    assert.equal(forwardCommand({ ...ssh, service: parsePort(raw) }), "");
  }
});

test("saved targets are deduplicated, renameable and keep distinct service ports", () => {
  const other: Machine = { ...ssh, service: 8888 };
  const next = rememberMachine([ssh, other], { ...ssh, name: "new" });
  assert.deepEqual(next.map((m) => m.name), ["new", "studio"]);
  assert.deepEqual(rememberMachine(next, other, machineKey(ssh)), [other]);
});

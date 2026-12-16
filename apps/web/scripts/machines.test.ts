import test from "node:test";
import assert from "node:assert/strict";
import { draftKey, sameEndpoint, sshProfile, cloudOrigin, validSSH, machineKey, machineURL, parsePort, rememberMachine, type Machine } from "../src/lib/machines.ts";

const ssh = { kind: "ssh", address: "dev@build-1", port: 0, dir: "~/app", name: "studio" } as const;

test("machine URLs use HTTPS or a loopback port without credentials or local chat state", () => {
  assert.equal(cloudOrigin(" Crew.example.com:9000 "), "https://crew.example.com:9000");
  assert.equal(cloudOrigin("http://[::1]:7788/"), "http://[::1]:7788");
  assert.equal(machineURL(ssh), null);
  assert.equal(machineURL({ kind: "cloud", address: "https://crew.example.com/", name: "dev" }), "https://crew.example.com/?runOn=cloud");
  for (const input of ["", "http://example.com", "http://localhost.example.com", "https://a:b@host", "https://crew.test/?token=x", "https://host/#/c/id", "host/subpath", "file:///tmp", "javascript:alert(1)", "http://127.0.0.1:0"]) {
    assert.equal(cloudOrigin(input), null, input);
  }
});

test("SSH is a single destination with numeric ports and no shell syntax", () => {
  assert.equal(validSSH(ssh), true);
  assert.equal(validSSH({ ...ssh, port: 2222 }), true);
  for (const address of ["-v", "user@-p", "host:22", "a@b@c", "dev; other", "a b", "x\ny", "$(cmd)", "key=value"]) {
    assert.equal(validSSH({ ...ssh, address }), false);
  }
  for (const raw of ["", "0", "65536", "-1", "1.5", "0x1f", "1e3"]) {
    assert.equal(validSSH({ ...ssh, port: parsePort(raw) }), false);
  }
});

test("saved targets are deduplicated, renameable and keep distinct directories", () => {
  const other: Machine = { ...ssh, dir: "/opt/repo" };
  const next = rememberMachine([ssh, other], { ...ssh, name: "new" });
  assert.deepEqual(next.map((m) => m.name), ["new", "studio"]);
  assert.deepEqual(rememberMachine(next, other, machineKey(ssh)), [other]);
});

test("SSH profiles preserve the login method without persisting credentials", () => {
  const profile = { ...ssh, auth: "certificate", fingerprint: "SHA256:" + "A".repeat(43) } as const;
  assert.equal(validSSH(profile), true);
  assert.equal(validSSH({ ...profile, address: "build" }), false);
  assert.equal(validSSH({ ...profile, fingerprint: "bad" }), false);
  assert.equal(machineKey(ssh), machineKey({ ...ssh, auth: "local" }));
  assert.equal(rememberMachine([ssh], profile).length, 2);
  const request = { ...profile, credentials: { password: "secret" }, privateKey: "key", passphrase: "phrase", certificate: "cert" };
  assert.deepEqual(sshProfile(request), profile);
});

test("only opaque login references bound to a pinned SSH profile can be remembered", () => {
  const saved = { ...ssh, auth: "password", login: "A".repeat(26), fingerprint: "SHA256:" + "B".repeat(43) } as const;
  assert.equal(validSSH(saved), true);
  assert.equal(validSSH({ ...saved, auth: "local" }), false);
  assert.equal(validSSH({ ...saved, fingerprint: undefined }), false);
  assert.equal(validSSH({ ...saved, login: "user input" }), false);
  const request = { ...saved, remember: true, credentials: { password: "sample" }, password: "sample" };
  assert.deepEqual(sshProfile(request), saved);
});

test("persistent terminals are opt-in for direct SSH and do not fork saved profiles", () => {
  const direct = { ...ssh, auth: "key", fingerprint: "SHA256:" + "B".repeat(43) } as const;
  const enabled = { ...direct, persistent: true };
  assert.equal(validSSH(enabled), true);
  assert.equal(validSSH({ ...ssh, persistent: true }), false);
  assert.deepEqual(sshProfile(enabled), enabled);
  assert.deepEqual(rememberMachine([direct], enabled), [enabled]);
});

test("drafts follow a new binding only for the same conversation, identity and directory", () => {
  const remote = { ...ssh, agent: "alice", auth: "password", id: "old", fingerprint: "pin", dir: "/project" } as const;
  const restored = { ...remote, id: "new", name: "renamed", persistent: true };
  const key = draftKey("session", remote);
  assert.equal(key, draftKey("session", restored));
  assert.notEqual(key, draftKey("other", remote));
  assert.notEqual(key, draftKey("session", { ...remote, agent: "bob" }));
  assert.notEqual(key, draftKey("session", { ...remote, dir: "/other" }));
  for (const change of [{ address: "other@host" }, { port: 22 }, { auth: "key" as const }, { fingerprint: "changed" }]) {
    const other = { ...remote, ...change };
    assert.equal(sameEndpoint(remote, other), false);
    assert.notEqual(key, draftKey("session", other));
  }
  assert.equal(sameEndpoint(remote, restored), true);
});

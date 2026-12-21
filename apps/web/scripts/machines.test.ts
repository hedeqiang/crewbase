import test from "node:test";
import assert from "node:assert/strict";
import {
  draftKey, sameEndpoint, sshProfile, cloudOrigin, validSSH, machineKey, machineURL,
  needsSSHHome, parsePort, readMachines, rememberMachine, writeMachines, type Machine,
} from "../src/lib/machines.ts";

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

test("reconnecting from the live SSH binding reuses the canonical saved workspace", () => {
  for (const dir of ["~", "~/app", "app/", "./app", "/srv/link/"]) {
    const request = { ...ssh, dir };
    const binding = { dir: dir === "~" ? "/home/dev" : "/srv/app", id: "temporary" };
    const connected = { ...request, dir: binding.dir };
    let list = rememberMachine([], request, undefined, binding);
    for (let n = 0; n < 3; n++) {
      list = rememberMachine(list, connected, undefined, binding);
      list = rememberMachine(list, request, undefined, binding);
    }
    assert.deepEqual(list, [connected]);
  }
});

test("legacy aliases merge on reconnect from either row using the server's home", () => {
  const old = { ...ssh, auth: "password", login: "A".repeat(26), fingerprint: "SHA256:" + "B".repeat(43) } as const;
  const current = { ...old, dir: "/home/dev/app" };
  const others = [
    { ...old, dir: "~/other" }, { ...old, dir: "/opt/app" }, { ...old, dir: "~/link/../app" },
    { ...old, address: "other@build-1" }, { ...old, port: 2222 }, { ...old, auth: "key" as const },
    { ...old, fingerprint: "SHA256:" + "C".repeat(43) },
  ];
  const list = [current, old, ...others];
  assert.equal(needsSSHHome(list, current), true);
  assert.equal(needsSSHHome([current], current), false);
  assert.equal(needsSSHHome(list, old), false);
  assert.deepEqual(rememberMachine(list, current, undefined, { dir: current.dir }), list);
  assert.deepEqual(rememberMachine(list, current, undefined, { dir: current.dir, home: "/home/dev" }), [current, ...others]);
  assert.deepEqual(rememberMachine([old, current], old, undefined, { dir: current.dir }), [current]);
});

test("direct default port and directory spelling are normalized only for the saved list", () => {
  const direct = { ...ssh, auth: "password" as const };
  assert.equal(machineKey(direct), machineKey({ ...direct, port: 22, dir: "./app/" }));
  assert.notEqual(machineKey(ssh), machineKey({ ...ssh, port: 22 }));
  assert.notEqual(machineKey(ssh), machineKey({ ...ssh, dir: "/app" }));
  assert.equal(machineKey({ ...ssh, dir: "~" }, "/"), machineKey({ ...ssh, dir: "/" }));
  assert.equal(machineKey({ ...ssh, dir: "~/app" }, "/home/dev"), machineKey({ ...ssh, dir: "/home/dev/app/" }));
});

test("duplicate history retains a pinned keychain reference without persisting an SSH session", (ctx) => {
  const previous = Object.getOwnPropertyDescriptor(globalThis, "localStorage");
  let data = "";
  Object.defineProperty(globalThis, "localStorage", {
    configurable: true,
    value: { getItem: () => data, setItem: (_: string, value: string) => { data = value; } },
  });
  ctx.after(() => {
    if (previous) Object.defineProperty(globalThis, "localStorage", previous);
    else Reflect.deleteProperty(globalThis, "localStorage");
  });
  const current = { ...ssh, auth: "key", port: 22, fingerprint: "SHA256:" + "B".repeat(43), dir: "/home/dev/app" } as const;
  const old = { ...current, port: 0, login: "A".repeat(26), dir: "~/app" };
  const other = { ...ssh, dir: "/other" };
  writeMachines([current, { ...current, dir: "./app/" }, old, other]);
  assert.deepEqual(readMachines(), [current, old, other]);
  const binding = { dir: current.dir, id: "session-only", home: "/home/dev" };
  writeMachines(rememberMachine(readMachines(), current, undefined, binding));
  assert.deepEqual(readMachines(), [{ ...old, dir: current.dir }, other]);
  assert.doesNotMatch(data, /session-only|"home"/);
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

export type SSHAuth = "local" | "password" | "key" | "certificate";
export type SSHCredentials = { expectedDir?: string; remember?: boolean; password?: string; privateKey?: string; passphrase?: string; certificate?: string };
export type HostChallenge = { verifyHost: string; algorithm: string };

export type Machine =
  | { kind: "cloud"; address: string; name: string }
  | { kind: "ssh"; address: string; name: string; port: number; dir: string; auth?: SSHAuth; persistent?: boolean; login?: string; fingerprint?: string };

export const loopback = (host: string) => ["localhost", "127.0.0.1", "[::1]"].includes(host);

export function cloudOrigin(input: string): string | null {
  const raw = input.trim();
  if (!raw || /[?#@\\\s]/.test(raw)) return null;
  try {
    const url = new URL(raw.includes("://") ? raw : "https://" + raw);
    if (url.pathname !== "/" || url.port === "0") return null;
    if (url.protocol === "https:" || (url.protocol === "http:" && loopback(url.hostname))) return url.origin;
  } catch { /* incomplete address */ }
  return null;
}

// OpenSSH receives the destination as one argument.
export function sshAddress(value: string): boolean {
  return value.length <= 255 && /^(?:[a-zA-Z0-9_][a-zA-Z0-9_.-]*@)?[a-zA-Z0-9_][a-zA-Z0-9_.-]*$/.test(value);
}

export const parsePort = (s: string) => /^\d{1,5}$/.test(s) && Number(s) > 0 ? Number(s) : NaN;
const validPort = (n: number) => Number.isInteger(n) && n > 0 && n <= 65535;

export function validSSH(m: Extract<Machine, { kind: "ssh" }>) {
  return ["local", "password", "key", "certificate"].includes(m.auth ?? "local") &&
    (!m.auth || m.auth === "local" || m.address.includes("@")) &&
    (m.persistent === undefined || (typeof m.persistent === "boolean" && !!m.auth && m.auth !== "local")) &&
    (m.login === undefined || (typeof m.login === "string" && /^[A-Z2-7]{26}$/.test(m.login) && !!m.fingerprint && !!m.auth && m.auth !== "local")) &&
    (m.fingerprint === undefined || /^SHA256:[A-Za-z0-9+/]{43}$/.test(m.fingerprint)) &&
    sshAddress(m.address) && (m.port === 0 || validPort(m.port)) && typeof m.dir === "string" && !!m.dir.trim();
}

type SSHMachine = Extract<Machine, { kind: "ssh" }>;
export type SSHDirectory = { dir: string; home?: string };

// OpenSSH can pick a nonstandard port from ~/.ssh/config. Only direct
// connections have a known default. Never rewrite the keychain's raw port.
function sshEndpoint(m: SSHMachine) {
  const auth = m.auth ?? "local";
  return `ssh:${auth}:${m.address}:${m.port || (auth === "local" ? 0 : 22)}`;
}

function workspaceDir(dir: string, home?: string) {
  const path = dir.replace(/^~(?=\/|$)/, ".");
  const absolute = path.startsWith("/") || !!home;
  const full = home && !path.startsWith("/") ? home + "/" + path : path;
  // Do not collapse ".." across a possible symlink. Only the server
  // can tell where such a path leads.
  const parts = full.split("/").filter((part) => part && part !== ".");
  return (absolute ? "/" : "./") + parts.join("/");
}

export function machineKey(m: Machine, home?: string): string {
  return m.kind === "cloud" ? m.address : `${sshEndpoint(m)}:${workspaceDir(m.dir, home)}`;
}

export function needsSSHHome(list: Machine[], machine: SSHMachine) {
  return machine.dir.startsWith("/") && list.some((m) => m.kind === "ssh" && !m.dir.startsWith("/")
    && sshEndpoint(m) === sshEndpoint(machine));
}

export function machineURL(m: Machine): string | null {
  const origin = m.kind === "cloud" && cloudOrigin(m.address);
  return origin ? origin + "/?runOn=" + m.kind : null;
}

const KEY = "crewbase.machines.v1";

export function readMachines(): Machine[] {
  try {
    const parsed = JSON.parse(localStorage.getItem(KEY) || "[]");
    if (!Array.isArray(parsed)) return [];
    const saved = new Map<string, Machine>();
    for (const m of parsed) {
      if (!m || typeof m.address !== "string" || typeof m.name !== "string" ||
        !(m.kind === "cloud" ? machineURL(m) : m.kind === "ssh" && validSSH(m))) continue;
      const key = machineKey(m);
      const previous = saved.get(key);
      if (!previous || (previous.kind === "ssh" && !previous.login && m.login && m.fingerprint === previous.fingerprint)) {
        saved.set(key, m);
      }
    }
    return [...saved.values()];
  } catch {
    return [];
  }
}

// Keep storage allowlisted even if a caller passes a richer request object.
export function sshProfile({ address, name, dir, port, auth, fingerprint, login, persistent }: Extract<Machine, { kind: "ssh" }>) {
  return { kind: "ssh" as const, address, name, dir, port, auth, fingerprint, ...(login && { login }), ...(persistent && { persistent }) };
}

export function writeMachines(next: Machine[]) {
  localStorage.setItem(KEY, JSON.stringify(next.map((m) => m.kind === "ssh" ? sshProfile(m) : m)));
}

export function rememberMachine(list: Machine[], machine: Machine, replace?: string, resolved?: SSHDirectory): Machine[] {
  // The editor knows the user's spelling, but a reconnect (including in
  // another window) only knows the directory returned by the SSH server.
  let saved = machine.kind === "ssh" && resolved ? { ...machine, dir: resolved.dir } : machine;
  const original = machineKey(machine);
  const canonical = machineKey(saved);
  const rest = list.filter((m) => {
    const key = machineKey(m);
    if (key === replace || key === original) return false;
    if (m.kind !== "ssh" || saved.kind !== "ssh") return true;
    if (key !== canonical && (!resolved?.home || m.fingerprint !== saved.fingerprint || machineKey(m, resolved.home) !== canonical)) return true;
    // Folding an old alias into a different row is not a request to
    // forget a saved login. Keep the port with its keychain reference.
    if (!saved.login && m.login && m.fingerprint === saved.fingerprint) {
      saved = { ...saved, login: m.login, port: m.port };
    }
    return false;
  });
  return [saved, ...rest];
}

export function sameEndpoint(a: SSHMachine, b: SSHMachine) {
  return a.address === b.address && a.port === b.port && (a.auth ?? "local") === (b.auth ?? "local")
    && a.fingerprint === b.fingerprint;
}

export function draftKey(session: string, m: SSHMachine & {agent: string}) {
  return JSON.stringify([session, m.agent, m.address, m.port, m.auth ?? "local", m.fingerprint, m.dir]);
}

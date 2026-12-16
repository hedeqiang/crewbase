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

export function machineKey(m: Machine): string {
  return m.kind === "cloud" ? m.address : `ssh:${m.auth ?? "local"}:${m.address}:${m.port}:${m.dir}`;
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
    return parsed.filter((m) => m && typeof m.address === "string" && typeof m.name === "string" &&
      (m.kind === "cloud" ? machineURL(m) : m.kind === "ssh" && validSSH(m)));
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

export function rememberMachine(list: Machine[], machine: Machine, replace?: string): Machine[] {
  return [machine, ...list.filter((m) => machineKey(m) !== machineKey(machine) && machineKey(m) !== replace)];
}

type SSHMachine = Extract<Machine, {kind: "ssh"}>;

export function sameEndpoint(a: SSHMachine, b: SSHMachine) {
  return a.address === b.address && a.port === b.port && (a.auth ?? "local") === (b.auth ?? "local")
    && a.fingerprint === b.fingerprint;
}

export function draftKey(session: string, m: SSHMachine & {agent: string}) {
  return JSON.stringify([session, m.agent, m.address, m.port, m.auth ?? "local", m.fingerprint, m.dir]);
}

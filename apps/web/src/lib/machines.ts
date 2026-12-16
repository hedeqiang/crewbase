// Connection bookmarks contain routing information only. Each machine has
// its own Crewbase origin, login, conversations, workspace and permissions.
export type Machine =
  | { kind: "cloud"; address: string; name: string }
  | { kind: "ssh"; address: string; name: string; port: number; service: number; local: number };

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

// A destination is one OpenSSH argument, including when copied into a terminal.
export function sshAddress(value: string): boolean {
  return value.length <= 255 && /^(?:[a-zA-Z0-9_][a-zA-Z0-9_.-]*@)?[a-zA-Z0-9_][a-zA-Z0-9_.-]*$/.test(value);
}

export const parsePort = (s: string) => /^\d{1,5}$/.test(s) && Number(s) > 0 ? Number(s) : NaN;
const validPort = (n: number) => Number.isInteger(n) && n > 0 && n <= 65535;

export function forwardCommand(m: Extract<Machine, { kind: "ssh" }>): string {
  if (!sshAddress(m.address) || !validPort(m.service) || !validPort(m.local) || (m.port !== 0 && !validPort(m.port))) return "";
  return `ssh -NT -o ExitOnForwardFailure=yes${m.port ? " -p " + m.port : ""} -L 127.0.0.1:${m.local}:127.0.0.1:${m.service} -- ${m.address}`;
}

export function machineKey(m: Machine): string {
  return m.kind === "cloud" ? m.address : `ssh:${m.address}:${m.port}:${m.service}`;
}

export function machineURL(m: Machine): string | null {
  const origin = m.kind === "cloud" ? cloudOrigin(m.address) : forwardCommand(m) && `http://127.0.0.1:${m.local}`;
  return origin ? origin + "/?runOn=" + m.kind : null;
}

const KEY = "crewbase.machines.v1";

export function readMachines(): Machine[] {
  try {
    const parsed = JSON.parse(localStorage.getItem(KEY) || "[]");
    if (!Array.isArray(parsed)) return [];
    return parsed.filter((m) => m && typeof m.address === "string" && typeof m.name === "string" &&
      (m.kind === "cloud" || m.kind === "ssh") && machineURL(m));
  } catch {
    return [];
  }
}

export function writeMachines(next: Machine[]) {
  localStorage.setItem(KEY, JSON.stringify(next));
}

export function rememberMachine(list: Machine[], machine: Machine, replace?: string): Machine[] {
  return [machine, ...list.filter((m) => machineKey(m) !== machineKey(machine) && machineKey(m) !== replace)];
}

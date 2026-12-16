export type Machine =
  | { kind: "cloud"; address: string; name: string }
  | { kind: "ssh"; address: string; name: string; port: number; dir: string };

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
  return sshAddress(m.address) && (m.port === 0 || validPort(m.port)) && typeof m.dir === "string" && !!m.dir.trim();
}

export function machineKey(m: Machine): string {
  return m.kind === "cloud" ? m.address : `ssh:${m.address}:${m.port}:${m.dir}`;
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

export function writeMachines(next: Machine[]) {
  localStorage.setItem(KEY, JSON.stringify(next));
}

export function rememberMachine(list: Machine[], machine: Machine, replace?: string): Machine[] {
  return [machine, ...list.filter((m) => machineKey(m) !== machineKey(machine) && machineKey(m) !== replace)];
}

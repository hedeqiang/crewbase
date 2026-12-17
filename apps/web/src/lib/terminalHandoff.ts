// A PTY may outlive its React tab. While the native window owns it, even
// a remounted tab must leave its input, device replies and resize events alone.
const active = new Set<string>();
const listeners = new Set<() => void>();

export function subscribeTerminal(notify: () => void) {
  listeners.add(notify);
  return () => { listeners.delete(notify); };
}

export function terminalDetached(key: string) {
  return active.has(key);
}

export async function detachTerminal(key: string, open: () => Promise<void>) {
  if (active.has(key)) return;
  active.add(key);
  try {
    listeners.forEach((notify) => notify());
    await open();
  } finally {
    active.delete(key);
    listeners.forEach((notify) => notify());
  }
}

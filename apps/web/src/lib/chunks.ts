// Recovering from code chunks that fail to load. After an upgrade the page
// still running asks for the old hashed chunk names, which are gone: the
// import fails and, without help, the screen goes blank. A failed import is
// retried once (a flaky network), and when Vite reports a failed preload
// the page reloads itself once (guarded in sessionStorage so a chunk that is
// really missing does not reload forever; the error boundary then offers a
// Reload button instead).
import { lazy, type ComponentType } from "react";

const KEY = "crewbase.chunkReload";
/** a second automatic reload within this window is not tried */
const WINDOW_MS = 60_000;

type Store = Pick<Storage, "getItem" | "setItem">;

const CHUNK_RE = /failed to fetch dynamically imported module|importing a module script failed|error loading dynamically imported module|unable to preload css|chunkloaderror|loading (css )?chunk [\w-]+ failed/i;

/** Whether e is a code chunk that failed to load. */
export function isChunkError(e: unknown): boolean {
  if (!e) return false;
  const name = (e as { name?: unknown }).name;
  const msg = (e as { message?: unknown }).message;
  return name === "ChunkLoadError" || (typeof msg === "string" && CHUNK_RE.test(msg));
}

/** Reloads the page unless it already did so in the last minute; false when
 *  it did not (or storage is unavailable, so the guard cannot be kept). */
export function reloadOnce(store: Store | null = safeSession(), now = Date.now(), reload: () => void = () => location.reload()): boolean {
  if (!store) return false;
  try {
    const last = Number(store.getItem(KEY) || 0);
    if (last && now - last >= 0 && now - last < WINDOW_MS) return false;
    store.setItem(KEY, String(now));
  } catch {
    return false;
  }
  reload();
  return true;
}

function safeSession(): Store | null {
  try {
    return window.sessionStorage;
  } catch {
    return null;
  }
}

/** Listens for Vite's preload errors (once, from main.tsx): the first one
 *  reloads the page to pick up the new build. */
export function installChunkRecovery() {
  window.addEventListener("vite:preloadError", (ev) => {
    if (reloadOnce()) ev.preventDefault();
  });
}

/** React.lazy whose import is tried a second time before it fails. */
// any: the same bound React.lazy uses (props are contravariant; unknown would reject every component)
// eslint-disable-next-line @typescript-eslint/no-explicit-any
export function lazyRetry<T extends ComponentType<any>>(load: () => Promise<{ default: T }>) {
  return lazy(() => load().catch(() => new Promise<void>((r) => setTimeout(r, 500)).then(load)));
}

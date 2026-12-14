// Only the mounted settings editor owns this guard. Keep its draft (which may
// contain credentials) inside that component, not in shared or persisted state.
type Guard = () => Promise<boolean>;
let guard: Guard | null = null;

export function registerEditorGuard(check: Guard) {
  guard = check;
  return () => {
    if (guard === check) guard = null;
  };
}

export function hasUnsavedSettings() {
  return guard !== null;
}

export async function canLeaveEditor() {
  const check = guard;
  return !check || (await check() && guard === check);
}

export function leaveEditor(proceed: () => void) {
  if (!guard) return proceed();
  void canLeaveEditor().then((accepted) => {
    if (accepted) proceed();
  });
}

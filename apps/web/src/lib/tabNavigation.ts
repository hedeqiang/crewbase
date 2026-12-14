// Fallback for tab lists without their own key handler. Only the tab itself
// participates, never an adjacent close button, input, or nested tab list.
export function tabIndexForKey(key: string, index: number, count: number, vertical = false) {
  if (index < 0 || index >= count) return null;
  if (key === "Home") return 0;
  if (key === "End") return count - 1;
  if (key === (vertical ? "ArrowUp" : "ArrowLeft")) return (index + count - 1) % count;
  if (key === (vertical ? "ArrowDown" : "ArrowRight")) return (index + 1) % count;
  return null;
}

export function navigateTabs(e: KeyboardEvent, target: HTMLElement | null) {
  if (e.altKey || e.ctrlKey || e.metaKey || e.shiftKey || !target?.matches('button[role="tab"]')) return false;
  const list = target.closest('[role="tablist"]');
  if (!list) return false;
  const buttons = Array.from(list.querySelectorAll<HTMLButtonElement>('button[role="tab"]:enabled:not([aria-disabled=true])'))
    .filter((b) => b.closest('[role="tablist"]') === list && b.getClientRects().length);
  const next = tabIndexForKey(e.key, buttons.findIndex((button) => button === target), buttons.length, list.getAttribute("aria-orientation") === "vertical");
  if (next === null) return false;
  e.preventDefault();
  if (buttons[next] !== target) {
    buttons[next].focus();
    buttons[next].click();
  }
  return true;
}

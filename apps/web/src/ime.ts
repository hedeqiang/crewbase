// Unified CJK / IME composition guard for both native and React keyboard events.
// Safari emits keyCode === 229 on the Enter keydown that confirms composition,
// even when isComposing has already flipped back to false; older browsers and
// some IMEs report key === "Process".

export type KeyEventLike = {
  isComposing?: boolean;
  keyCode?: number;
  key?: string;
  nativeEvent?: {
    isComposing?: boolean;
    keyCode?: number;
    key?: string;
  };
};

export function isComposing(e: KeyEventLike): boolean {
  const n = "nativeEvent" in e && e.nativeEvent ? e.nativeEvent : e;
  return Boolean(n.isComposing || n.keyCode === 229 || n.key === "Process");
}

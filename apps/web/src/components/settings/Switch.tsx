import { useRef, useState, type CSSProperties, type PointerEvent } from "react";
import { switchDrag } from "./switchDrag";
import { toastError } from "../../store";

interface SwitchProps {
  checked: boolean;
  disabled?: boolean;
  "aria-disabled"?: boolean;
  "aria-label": string;
  title?: string;
  onToggle: () => void | Promise<unknown>;
}

/** Native click covers taps, keyboard and assistive technology. A drag
 *  commits once at release, even when released outside the track. */
export function Switch({ checked, onToggle, ...props }: SwitchProps) {
  const [saving, setSaving] = useState(false);
  const blocked = props.disabled || props["aria-disabled"] || saving;
  const commit = () => {
    const result = onToggle();
    if (result) {
      setSaving(true);
      void result.catch(toastError).finally(() => setSaving(false));
    }
  };
  const press = useRef<{ id: number; move: ReturnType<typeof switchDrag> } | null>(null);
  const skipClick = useRef(false);
  const [preview, setPreview] = useState<{ offset: number; on: boolean } | null>(null);
  const start = (e: PointerEvent<HTMLButtonElement>) => {
    if (blocked || !e.isPrimary || e.button !== 0) return;
    const track = e.currentTarget;
    skipClick.current = false;
    press.current = { id: e.pointerId, move: switchDrag(e, checked, track.clientWidth - track.clientHeight) };
    track.setPointerCapture(e.pointerId);
  };
  const move = (e: PointerEvent<HTMLButtonElement>) => {
    if (press.current?.id !== e.pointerId || blocked) return;
    const result = press.current.move(e);
    if (typeof result === "object") setPreview(result);
  };
  const finish = (e: PointerEvent<HTMLButtonElement>) => {
    if (press.current?.id !== e.pointerId) return;
    const result = e.type === "pointerup" ? press.current.move(e) : "scroll";
    press.current = null;
    setPreview(null);
    skipClick.current = result !== "tap";
    if (!blocked && typeof result === "object" && result.on !== checked) commit();
  };
  return (
    <button
      {...props}
      type="button"
      className="tg"
      role="switch"
      aria-checked={checked}
      aria-busy={saving || undefined}
      aria-disabled={saving || props["aria-disabled"]}
      data-drag={preview?.on}
      style={preview ? { "--tg-drag": preview.offset + "px" } as CSSProperties : undefined}
      onPointerDown={start}
      onPointerMove={move}
      onPointerUp={finish}
      onPointerCancel={finish}
      onLostPointerCapture={finish}
      onClick={(e) => {
        const afterDrag = skipClick.current && e.detail > 0;
        skipClick.current = false;
        if (blocked || afterDrag) {
          e.preventDefault();
          e.stopPropagation();
          return;
        }
        commit();
      }}
    />
  );
}

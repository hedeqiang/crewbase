import { useRef } from "react";
import { Search, X } from "lucide-react";
import { t } from "../i18n";
import { isComposing } from "../ime";

export function FilterSearch({ className, label, value, onChange, onSubmit }: {
  className: string;
  label: string;
  value: string;
  onChange: (value: string) => void;
  onSubmit?: () => void;
}) {
  const input = useRef<HTMLInputElement>(null);
  const clear = () => {
    onChange("");
    input.current?.focus();
  };
  return (
    <div className={className}>
      <Search size={16} aria-hidden />
      <input ref={input} value={value} placeholder={label} aria-label={label} onChange={(e) => onChange(e.target.value)}
        onKeyDown={(e) => {
          if (isComposing(e) || !value) return;
          if (e.key === "Escape") {
            e.preventDefault();
            clear();
          } else if (e.key === "Enter" && value.trim() && onSubmit) {
            e.preventDefault();
            onSubmit();
          }
        }}
      />
      {value && <button className="ix" type="button" aria-label={t("mc.clear")} onClick={clear}><X size={14} /></button>}
    </div>
  );
}

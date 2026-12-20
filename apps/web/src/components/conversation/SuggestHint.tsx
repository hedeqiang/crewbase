import { Check } from "lucide-react";
import { t } from "../../i18n";
import "../../styles/suggest.css";

/** Keyboard hints are announced without occupying the toolbar. */
export default function SuggestHint({ id, onAccept }: { id: string; onAccept: () => void }) {
  return (
    <>
      <span className="sr-only" id={id}>{t("suggest.title")}</span>
      <button
        className="suggest-hint"
        type="button"
        aria-label={t("suggest.hint")}
        title={t("suggest.hint")}
        onMouseDown={(e) => e.preventDefault()}
        onClick={onAccept}
      >
        <Check size={16} aria-hidden />
      </button>
    </>
  );
}

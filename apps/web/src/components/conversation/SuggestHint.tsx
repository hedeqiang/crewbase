// 预测下一句: says how to take the suggested next message shown as ghost
// text in the empty composer (Tab, or a click here). Loaded only once a
// suggestion shows, with its own small sheet.

import "../../styles/suggest.css";
import { t } from "../../i18n";

export default function SuggestHint({ id, onAccept }: { id: string; onAccept: () => void }) {
  return (
    <button
      id={id}
      className="suggest-hint"
      type="button"
      title={t("suggest.title")}
      // keep the focus in the box: the guess lands there to edit or send
      onMouseDown={(e) => e.preventDefault()}
      onClick={onAccept}
    >
      <kbd>Tab</kbd>
      <span className="lbl">{t("suggest.hint")}</span>
    </button>
  );
}

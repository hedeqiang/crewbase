import { MessagesSquare, UserRound, Users } from "lucide-react";
import { t } from "../../i18n";
import type { ChatMode, Destination } from "./imGroups";

const options = [
  { value: "private", title: "imx.modePrivate", hint: "imx.privateHint", icon: UserRound },
  { value: "groups", title: "imx.modeGroups", hint: "imx.groupsHint", icon: Users },
  { value: "both", title: "imx.modeBoth", hint: "imx.bothHint", icon: MessagesSquare },
] as const;

export function ChatModePicker({ mode, change }: { mode?: ChatMode; change: (value: ChatMode) => void }) {
  return (
    <div className="im-mode">
      <div className="im-modes" role="group" aria-label={t("imx.modeStep")}>
        {options.map(({ value, title, icon: Icon }) => (
          <button type="button" key={value} aria-pressed={value === mode} onClick={() => change(value)}>
            <Icon size={16} aria-hidden />{t(title)}
          </button>
        ))}
      </div>
      <div className="small muted">{t(options.find((o) => o.value === mode)?.hint ?? "imx.legacyHint")}</div>
    </div>
  );
}

export function DestinationPicker({ mode, target, change }: { mode: ChatMode; target: Destination; change: (value: Destination) => void }) {
  return (
    <div className="im-destination">
      <label className="fl" htmlFor="im-target">{t("imx.sendTo")}</label>
      <span className="ssel">
        <select value={target} id="im-target" onChange={(e) => change(e.target.value as Destination)}>
          <option value="off">{t("imx.notifyOff")}</option>
          {mode !== "groups" && <option value="private">{t("imx.notifyPrivate")}</option>}
          {mode !== "private" && <option value="group">{t("imx.notifyGroup")}</option>}
        </select>
      </span>
      <span className="small muted">{t(target === "private" ? "imx.privateTargetHint" : target === "group" ? "imx.groupTargetHint" : "imx.offHint")}</span>
    </div>
  );
}

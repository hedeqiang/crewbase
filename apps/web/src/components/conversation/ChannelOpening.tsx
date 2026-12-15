import { ArrowUpRight, Crown } from "lucide-react";
import type { ChannelView } from "../../api";
import { t } from "../../i18n";
import { channelTemplate } from "../../lib/channelTemplates";
import { memberHandles, mentionHandle } from "../../lib/channelRouting";
import { getState, setDraftState, useStore } from "../../store";
import { Avatar } from "../Avatar";
import { ChannelIcon } from "../ChannelIcon";

export function ChannelOpening({ channel }: { channel: ChannelView }) {
  const agents = useStore((s) => s.agents);
  const viewer = useStore((s) => s.tier === "viewer");
  const editable = !viewer && channel.state !== "archived";
  const tpl = channelTemplate(channel.settings?.template);
  const members = channel.members.map((id) => agents[id] ?? { id, name: id });
  const handles = memberHandles(members);
  const append = (text: string) => {
    const prev = getState().drafts[channel.id] ?? "";
    setDraftState(channel.id, prev + (prev && !/\s$/.test(prev) ? "\n" : "") + text);
    requestAnimationFrame(() => {
      if (getState().current !== channel.id) return;
      const box = document.querySelector<HTMLTextAreaElement>(".composer textarea");
      box?.focus();
      box?.setSelectionRange(box.value.length, box.value.length);
    });
  };
  return (
    <div className="channel-opening">
      <div className="chico"><ChannelIcon template={tpl} /></div>
      <h2>#{channel.title || channel.id}</h2>
      <p>{tpl ? t(`nc.${tpl.id}.desc`) : t("ch.emptyDesc", { owner: agents[channel.owner]?.name ?? channel.owner })}</p>
      <div className="channel-people">
        {members.map((a) => (
          <button key={a.id} type="button" disabled={!editable} title={t("nc.mention", { name: a.name })}
            onClick={() => append("@" + mentionHandle(a, handles) + " ")}>
            <Avatar agent={agents[a.id]} size={22} />
            <span>{a.name}</span>
            {channel.owner === a.id && <Crown size={14} aria-label={t("ch.owner")} />}
          </button>
        ))}
      </div>
      {editable && (
        <div className="channel-starters">
          <span>{t("nc.starters")}</span>
          {(["first", "second"] as const).map((key) => {
            const text = t(`nc.${tpl?.id ?? "manual"}.${key}`);
            return <button key={key} type="button" onClick={() => append(text)}>{text}<ArrowUpRight size={16} /></button>;
          })}
        </div>
      )}
    </div>
  );
}

import { Blocks, ChartNoAxesCombined, CodeXml, Hash, PanelsTopLeft, PenLine, Server } from "lucide-react";
import type { ChannelTemplate } from "../lib/channelTemplates";

const icons = {
  dev: CodeXml,
  blockchain: Blocks,
  research: ChartNoAxesCombined,
  product: PanelsTopLeft,
  content: PenLine,
  ops: Server,
};

export function ChannelIcon({ template, size = 16 }: { template?: ChannelTemplate; size?: number }) {
  const Icon = template ? icons[template.id] : Hash;
  return <Icon size={size} aria-hidden />;
}

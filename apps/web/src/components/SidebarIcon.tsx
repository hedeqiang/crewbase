import { Icon } from "lucide-react";

/** A wide window on a 20px grid. Only the pane changes tone when expanded. */
export function SidebarIcon({ side, open, size = 20 }: { side: "left" | "right"; open?: boolean; size?: number }) {
  return (
    <Icon iconNode={[]} size={size} viewBox="0 0 20 20" strokeWidth={size < 16 ? 1.8 : 1.5}>
      <g transform={side === "right" ? "translate(20 0) scale(-1 1)" : undefined}>
        {open && <path d="M5.5 2.75h1.75v14.5H5.5a3.75 3.75 0 0 1-3.75-3.75v-7A3.75 3.75 0 0 1 5.5 2.75Z" fill="currentColor" fillOpacity=".18" stroke="none" />}
        <rect x="1.75" y="2.75" width="16.5" height="14.5" rx="3.75" />
        <path d="M7.25 3v14" />
      </g>
    </Icon>
  );
}

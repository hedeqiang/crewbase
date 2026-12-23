import type { LucideIcon } from "lucide-react";
import type { ReactNode } from "react";

/** Keep the symbol with its heading, separate from counts and trailing actions. */
export function PanelLabel({ icon: Icon, children }: { icon: LucideIcon; children: ReactNode }) {
  return <span className="panel-label"><Icon size={16} aria-hidden />{children}</span>;
}

import { Icon } from "lucide-react";

/** Open corner of the studio, with a desk in perspective. */
export function StudioIcon({ size = 18 }: { size?: number }) {
  return (
    <Icon iconNode={[]} size={size} aria-hidden="true">
      <path d="M2 15V8q0-1.2 1-1.75L11 2.27a2.2 2.2 0 0 1 2 0l8 3.98q1 .55 1 1.75v7M12 2.5V10" />
      <path d="m12 10-5.5 3.25L12 16.5l5.5-3.25ZM6.5 13.25v5m11-5v5M12 16.5v5" />
    </Icon>
  );
}

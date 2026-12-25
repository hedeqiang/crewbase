import { createContext, useContext, type ReactNode } from "react";
import { MoreActions } from "../../lib/icons";
import { t } from "../../i18n";
import { Popover, useMenu } from "../Popover";

const CloseMenu = createContext<(() => void) | null>(null);

export function ReplyMenu({ children }: { children: ReactNode }) {
  const menu = useMenu();
  const label = t("rx.more");
  return (
    <>
      <button
        type="button"
        className={"ix mact" + (menu.open ? " on" : "")}
        ref={menu.ref}
        title={label}
        aria-label={label}
        aria-haspopup="menu"
        aria-expanded={menu.open}
        onClick={menu.toggle}
      >
        <MoreActions size={18} />
      </button>
      <Popover anchor={menu.anchor} open={menu.open} onClose={menu.close} placement="top">
        <CloseMenu.Provider value={menu.close}>{children}</CloseMenu.Provider>
      </Popover>
    </>
  );
}

/** Channel posts already have an expandable toolbar. Reuse the actions there
 *  as icon buttons and show their names when presented in a reply menu. */
export function ReplyAction({ label, title = label, active, disabled, onClick, children }: {
  label: string;
  title?: string;
  active?: boolean;
  disabled?: boolean;
  onClick: () => void | Promise<void>;
  children: ReactNode;
}) {
  const close = useContext(CloseMenu);
  return (
    <button
      type="button"
      className={(close ? "mi" : "ix mact") + (active ? " on" : "")}
      role={close ? (active === undefined ? "menuitem" : "menuitemcheckbox") : undefined}
      aria-checked={close ? active : undefined}
      aria-pressed={close ? undefined : active}
      aria-label={label}
      title={title}
      disabled={disabled}
      onClick={async () => {
        await onClick();
        close?.();
      }}
    >
      {children}
      {close && label}
    </button>
  );
}

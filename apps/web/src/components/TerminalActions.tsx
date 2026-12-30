import { AppWindow, Eraser, RotateCcw, Search, Square } from "lucide-react";
import { t } from "../i18n";
import type { TerminalControls } from "./TerminalTab";

export function TerminalActions({ controls, onClose }: { controls: TerminalControls; onClose: () => void }) {
  const { interrupt, restart, clear, detach, find } = controls;
  const run = (action: () => void) => {
    onClose();
    action();
  };
  return <>
    {detach && <button className="mi" role="menuitem" onClick={() => run(detach)}><AppWindow size={16} />{t("term.native")}</button>}
    {find && <button className="mi" role="menuitem" onClick={() => run(find)}><Search size={16} />{t("term.find")}</button>}
    {interrupt && <button className="mi" role="menuitem" onClick={() => run(interrupt)}><Square size={14} fill="currentColor" />{t("term.ctrlC")}</button>}
    {clear && <button className="mi" role="menuitem" onClick={() => run(clear)}><Eraser size={16} />{t("term.clear")}</button>}
    {restart && <button className="mi" role="menuitem" onClick={() => run(restart)}><RotateCcw size={16} />{t("term.restart")}</button>}
  </>;
}

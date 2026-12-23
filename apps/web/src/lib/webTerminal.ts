import "@xterm/xterm/css/xterm.css";
import { FitAddon } from "@xterm/addon-fit";
import { WebLinksAddon } from "@xterm/addon-web-links";
import { Terminal, type ITheme } from "@xterm/xterm";

const DARK_THEME: ITheme = {
  background: "#14161a",
  foreground: "#e6edf3",
  cursor: "#5aacff",
  cursorAccent: "#14161a",
  selectionBackground: "rgba(31, 143, 255, 0.30)",
  black: "#484f58",
  red: "#ff7b72",
  green: "#3fb950",
  yellow: "#d29922",
  blue: "#58a6ff",
  magenta: "#bc8cff",
  cyan: "#39c5cf",
  white: "#b1bac4",
  brightBlack: "#6e7681",
  brightRed: "#ffa198",
  brightGreen: "#56d364",
  brightYellow: "#e3b341",
  brightBlue: "#79c0ff",
  brightMagenta: "#d2a8ff",
  brightCyan: "#56d4dd",
  brightWhite: "#f0f6fc",
};

const LIGHT_THEME: ITheme = {
  background: "#ffffff",
  foreground: "#1f2328",
  cursor: "#007cf7",
  cursorAccent: "#ffffff",
  selectionBackground: "rgba(0, 124, 247, 0.22)",
  black: "#24292f",
  red: "#cf222e",
  green: "#15803d",
  yellow: "#a16207",
  blue: "#0969da",
  magenta: "#7e22ce",
  cyan: "#0e7490",
  white: "#6e7781",
  brightBlack: "#57606a",
  brightRed: "#b91c1c",
  brightGreen: "#16a34a",
  brightYellow: "#ca8a04",
  brightBlue: "#0284c7",
  brightMagenta: "#9333ea",
  brightCyan: "#0891b2",
  brightWhite: "#8c959f",
};

function isDarkMode(): boolean {
  const attr = document.documentElement.getAttribute("data-theme");
  if (attr === "dark") return true;
  if (attr === "light") return false;
  return window.matchMedia?.("(prefers-color-scheme: dark)").matches ?? false;
}

export function createTerminal(observe: boolean) {
  const term = new Terminal({
    cursorBlink: !observe,
    disableStdin: observe,
    cursorStyle: "bar",
    fontFamily: '"JetBrains Mono", "SF Mono", ui-monospace, SFMono-Regular, Menlo, Consolas, "Symbols Nerd Font Mono", "0xProto Nerd Font Mono", "Maple Mono NF CN", monospace',
    fontSize: 13,
    lineHeight: 1.2,
    scrollback: 5000,
    macOptionIsMeta: true,
    allowProposedApi: false,
    theme: isDarkMode() ? DARK_THEME : LIGHT_THEME,
  });
  const fit = new FitAddon();
  term.loadAddon(fit);
  term.loadAddon(new WebLinksAddon());
  return { term, fit };
}

export function applyTheme(term: Terminal) {
  term.options.theme = isDarkMode() ? DARK_THEME : LIGHT_THEME;
}

import { createLucideIcon } from "lucide-react";

// Wide frame like the sidebar controls, with room for the prompt at 16px.
export const TerminalWindow = createLucideIcon("TerminalWindow", [
  ["rect", { x: 2, y: 3.5, width: 20, height: 17, rx: 4.5, key: "window" }],
  ["path", { d: "m6.5 9 3 3-3 3M13 15h4", key: "prompt" }],
]);

// Both outlines stay distinct when the copy action is rendered at 16px.
export const CopyPages = createLucideIcon("CopyPages", [
  ["rect", { x: 8, y: 8, width: 13.5, height: 13.5, rx: 3.75, key: "front" }],
  ["path", { d: "M4.5 15.5c-1.4-.7-2-1.8-2-3.6V6.5a4 4 0 0 1 4-4h5.4c1.8 0 2.9.6 3.6 2", key: "back" }],
]);

export const ReplyArrow = createLucideIcon("ReplyArrow", [
  ["path", { d: "m9.5 5-6 6 6 6M4 11h8c5.5 0 8.5 2.5 8.5 8", key: "return" }],
]);

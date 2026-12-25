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

// Reply toolbar. The page corners, arrow tips and speaker share a 24-unit
// grid, with open space between adjacent strokes at the 18px display size.
export const CopyMessage = createLucideIcon("CopyMessage", [
  ["rect", { x: 8, y: 7.5, width: 12.5, height: 14, rx: 3, key: "front" }],
  ["path", { d: "M5 16.1A3 3 0 0 1 3.5 13.5v-8a3 3 0 0 1 3-3H13A3 3 0 0 1 15.8 4", key: "back" }],
]);

export const ReplyArrow = createLucideIcon("ReplyArrow", [
  ["path", { d: "M10 4.5 2.5 11l7.5 6.5v-4c5.1 0 8.3 1.6 11.5 6-1-7.6-4.5-11-11.5-11z", key: "return" }],
]);

export const Regenerate = createLucideIcon("Regenerate", [
  ["path", { d: "M3.8 9.8a8.5 8.5 0 0 1 14.2-4l2.5 2.7M20.5 3.5v5h-5", key: "top" }],
  ["path", { d: "M20.2 14.2a8.5 8.5 0 0 1-14.2 4l-2.5-2.7M3.5 20.5v-5h5", key: "bottom" }],
]);

export const ReadAloud = createLucideIcon("ReadAloud", [
  ["path", { d: "M6.3 8H4.5a2 2 0 0 0-2 2v4a2 2 0 0 0 2 2h1.8l4.5 3.6a.9.9 0 0 0 1.45-.7V5.1a.9.9 0 0 0-1.45-.7z", key: "speaker" }],
  ["path", { d: "M16 8.7a5 5 0 0 1 0 6.6M19 5.7a9.25 9.25 0 0 1 0 12.6", key: "waves" }],
]);

export const MoreActions = createLucideIcon("MoreActions", [
  ["path", { d: "M4.5 12h.01M12 12h.01M19.5 12h.01", strokeWidth: 3.4, key: "dots" }],
]);

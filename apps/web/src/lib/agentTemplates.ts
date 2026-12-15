import type { Draft } from "../components/agentDraft";

export type TemplateKey =
  | "lead" | "researcher" | "translator" | "weekly" | "review" | "frontend" | "backend" | "tester" | "architect" | "techdocs" | "release" | "uiux" | "designqa" | "uxwriter" | "visual" | "pm" | "userresearch" | "watch" | "data" | "writer" | "social" | "seo" | "community" | "campaign" | "support" | "oncall" | "sre" | "cicd" | "security" | "incident" | "cost";

export type TemplateCat = "general" | "dev" | "design" | "product" | "growth" | "devops";
/** template areas, in the order the picker shows them */
export const TEMPLATE_CATS: TemplateCat[] = ["general", "dev", "design", "product", "growth", "devops"];

/** The template library, grouped by area (开发、设计、产品、运营、运维…);
 *  the welcome page shows three at a time and can shuffle. */
export const TEMPLATES: { key: TemplateKey; cat: TemplateCat; color: string; shape: string; face: string; mode: Draft["mode"]; instr?: boolean }[] = [
  // General
  { key: "lead", cat: "general", color: "#3b32c4", shape: "hex", face: "smile", mode: "sandbox", instr: true },
  { key: "researcher", cat: "general", color: "#6c6cf0", shape: "blob", face: "glasses", mode: "sandbox", instr: true },
  { key: "translator", cat: "general", color: "#1fb5a8", shape: "cloud", face: "dots", mode: "sandbox", instr: true },
  { key: "weekly", cat: "general", color: "#f2b33d", shape: "ticket", face: "eyes", mode: "sandbox", instr: true },
  // Engineering
  { key: "review", cat: "dev", color: "#24b07e", shape: "circle", face: "glasses", mode: "sandbox", instr: true },
  { key: "frontend", cat: "dev", color: "#3987e5", shape: "sq", face: "eyes", mode: "sandbox", instr: true },
  { key: "backend", cat: "dev", color: "#8b7cf6", shape: "oct", face: "visor", mode: "sandbox", instr: true },
  { key: "tester", cat: "dev", color: "#ef8a45", shape: "bean", face: "cyclops", mode: "sandbox", instr: true },
  { key: "architect", cat: "dev", color: "#3a4aa8", shape: "shield", face: "glasses", mode: "sandbox", instr: true },
  { key: "techdocs", cat: "dev", color: "#2db7f5", shape: "ticket", face: "sleepy", mode: "sandbox", instr: true },
  { key: "release", cat: "dev", color: "#5b8def", shape: "star", face: "smile", mode: "sandbox", instr: true },
  // Design
  { key: "uiux", cat: "design", color: "#d651c8", shape: "flower", face: "eyes", mode: "sandbox", instr: true },
  { key: "designqa", cat: "design", color: "#f07aa8", shape: "drop", face: "glasses", mode: "sandbox", instr: true },
  { key: "uxwriter", cat: "design", color: "#b8314f", shape: "pill", face: "smile", mode: "sandbox", instr: true },
  { key: "visual", cat: "design", color: "#ef8a45", shape: "spark", face: "dots", mode: "sandbox", instr: true },
  // Product
  { key: "pm", cat: "product", color: "#6c6cf0", shape: "tri", face: "smile", mode: "sandbox", instr: true },
  { key: "userresearch", cat: "product", color: "#24b07e", shape: "cat", face: "eyes", mode: "sandbox", instr: true },
  { key: "watch", cat: "product", color: "#8b7cf6", shape: "ghost", face: "cyclops", mode: "sandbox", instr: true },
  { key: "data", cat: "product", color: "#2db7f5", shape: "hex", face: "glasses", mode: "sandbox", instr: true },
  // Growth & ops
  { key: "writer", cat: "growth", color: "#d651c8", shape: "bean", face: "sleepy", mode: "sandbox", instr: true },
  { key: "social", cat: "growth", color: "#f07aa8", shape: "star", face: "dots", mode: "sandbox", instr: true },
  { key: "seo", cat: "growth", color: "#8bc34a", shape: "tri", face: "glasses", mode: "sandbox", instr: true },
  { key: "community", cat: "growth", color: "#1fb5a8", shape: "cat", face: "smile", mode: "sandbox", instr: true },
  { key: "campaign", cat: "growth", color: "#f2b33d", shape: "spark", face: "eyes", mode: "sandbox", instr: true },
  { key: "support", cat: "growth", color: "#ef8a45", shape: "cloud", face: "smile", mode: "sandbox", instr: true },
  // DevOps & SRE
  { key: "oncall", cat: "devops", color: "#e5484d", shape: "diamond", face: "cyclops", mode: "sandbox", instr: true },
  { key: "sre", cat: "devops", color: "#3a4aa8", shape: "oct", face: "visor", mode: "sandbox", instr: true },
  { key: "cicd", cat: "devops", color: "#1fb5a8", shape: "sq", face: "visor", mode: "sandbox", instr: true },
  { key: "security", cat: "devops", color: "#b8314f", shape: "shield", face: "sleepy", mode: "sandbox", instr: true },
  { key: "incident", cat: "devops", color: "#e5484d", shape: "ghost", face: "eyes", mode: "sandbox", instr: true },
  { key: "cost", cat: "devops", color: "#24b07e", shape: "circle", face: "dots", mode: "sandbox", instr: true },
];

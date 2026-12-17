import type { CSSProperties } from "react";
import catalog from "virtual:crewbase-file-icons";
import { fileIconId } from "./fileTypes";
import "../styles/fileTree.css";

export function FileGlyph({ path, size = 16 }: { path: string; size?: number }) {
  const id = fileIconId(catalog, path);
  const [dark, light = dark] = catalog.icons[id];
  const tint = id === catalog.extensions.sh || id === catalog.extensions.xlsx ? "green"
    : id === catalog.extensions.json ? "amber" : undefined;
  const style = {
    width: size, height: size,
    "--glyph-dark": 'url("/assets/file-icons/' + dark + '.svg")',
    "--glyph-light": 'url("/assets/file-icons/' + light + '.svg")',
  } as CSSProperties;
  return <span className="file-glyph" data-tint={tint} style={style} aria-hidden />;
}

/** Let the basename shrink first so the file extension stays readable. */
export function FileName({ name, className = "" }: { name: string; className?: string }) {
  const dot = name.lastIndexOf(".");
  const split = dot > name.lastIndexOf("/") + 1 && name.length - dot <= 10;
  return <span className={"file-name " + className} dir="auto">
    {split ? <><span>{name.slice(0, dot)}</span>{name.slice(dot)}</> : name}
  </span>;
}

export function treeIndent(depth: number) {
  return { "--level": depth } as CSSProperties;
}

/** The language a person would name for a file ("TypeScript"), or "". */
export function kindName(name: string): string {
  const ext = name.toLowerCase().split(".").pop() ?? "";
  const names: Record<string, string> = {
    ts: "TypeScript", tsx: "TypeScript JSX", js: "JavaScript", jsx: "JavaScript JSX", mjs: "JavaScript", go: "Go", py: "Python", rs: "Rust", rb: "Ruby",
    java: "Java", kt: "Kotlin", swift: "Swift", php: "PHP", c: "C", h: "C", cpp: "C++", cs: "C#", sh: "Shell", bash: "Shell", zsh: "Shell",
    json: "JSON", yaml: "YAML", yml: "YAML", toml: "TOML", html: "HTML", css: "CSS", scss: "SCSS", md: "Markdown", sql: "SQL", csv: "CSV",
    xml: "XML", vue: "Vue", txt: "Text", pdf: "PDF",
  };
  if (names[ext]) return names[ext];
  if (name.toLowerCase() === "dockerfile") return "Dockerfile";
  return "";
}

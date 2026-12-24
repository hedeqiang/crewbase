import type { LibItem } from "../api";

function fileStyle(it: LibItem) {
  const ext = it.name.match(/\.([a-z0-9]+)$/i)?.[1].toUpperCase();
  if (it.mime.startsWith("image/")) return ["violet", "image"];
  if (it.mime.startsWith("video/")) return ["violet", "video"];
  if (it.mime.startsWith("audio/")) return ["violet", "audio"];
  if (it.mime === "application/pdf" || ext === "PDF") return ["red", "PDF"];
  if (ext && /^(XLSX?|CSV|TSV|ODS)$/.test(ext)) return ["green", ext === "XLSX" ? "XLS" : ext];
  if (ext && /^(PPTX?|KEY|ODP)$/.test(ext)) return ["orange", ext === "PPTX" ? "PPT" : ext];
  if (ext && /^(HTML?|JS|TS|JSX|TSX|PY|GO|CSS|JSON|SQL|SH|YAML)$/.test(ext)) return ["indigo", "code"];
  if (ext === "MD" || ext === "MARKDOWN") return ["blue", "MD"];
  if (ext === "DOC" || ext === "DOCX") return ["blue", "DOC"];
  return ["gray", ext && ext.length <= 3 ? ext : ""];
}

/** A single folded silhouette. Format names stay legible at list size. */
export function DocumentIcon({ it, size = 30 }: { it: LibItem; size?: number }) {
  const [tone, label] = fileStyle(it);
  return (
    <svg className="libfile" data-tone={tone} width={size} height={size} viewBox="0 0 32 32" aria-hidden="true" fill="none">
      <path d="M5 5a3 3 0 0 1 3-3h11l8 8v17a3 3 0 0 1-3 3H8a3 3 0 0 1-3-3Z" fill="currentColor" opacity=".13" />
      <path d="M5.5 5A2.5 2.5 0 0 1 8 2.5h10.8l7.7 7.7V27a2.5 2.5 0 0 1-2.5 2.5H8A2.5 2.5 0 0 1 5.5 27Z" stroke="currentColor" opacity=".3" />
      <path d="M19 2v5.3a2.7 2.7 0 0 0 2.7 2.7H27Z" fill="currentColor" opacity=".65" />
      <g stroke="currentColor" strokeWidth="1.65" strokeLinejoin="round" strokeLinecap="round">
        {label === "image" ? <><circle cx="12" cy="16" r="1.2"/><path d="m9 24 4.2-4 2.4 2.2 4-5 3.4 4.4V24Z"/></>
          : label === "video" ? <path d="M13 14v11l8-5.5Z" fill="currentColor" />
          : label === "audio" ? <><path d="M14 22v-7l7-2v7"/><circle cx="12" cy="22" r="2"/><circle cx="19" cy="20" r="2"/></>
          : label === "code" ? <path d="m12 16-3 3.5 3 3.5m8-7 3 3.5-3 3.5m-5.5 1 3-9"/>
          : !label ? <path d="M10 14h11m-11 4h11m-11 4h7" />
          : <><path d="M10 10h5M10 14h10" opacity=".6"/><rect x="2" y="17" width="23" height="11" rx="2.6" fill="currentColor" stroke="none"/>
              <text x="13.5" y="25.3" textAnchor="middle" fontSize="8" fontWeight="700" fontFamily="Arial, sans-serif" stroke="none" fill="white">{label}</text></>}
      </g>
    </svg>
  );
}

/** Empty library: loose pages tucked inside a folder. */
export function EmptyFolder() {
  return (
    <svg className="libart" viewBox="0 0 144 112" width="144" height="112" fill="none" aria-hidden="true">
      <ellipse cx="72" cy="99" rx="52" ry="4" fill="var(--text)" opacity=".055"/>
      <path d="M20 89 15 34q-.5-6 6-6h29l9 8h61q6 0 5 6l-5 48Z" fill="var(--accent)" opacity=".7"/>
      <g transform="rotate(-10 64 54)">
        <rect x="34" y="21" width="59" height="67" rx="6" fill="var(--surface)" stroke="var(--border2)"/>
        <rect x="41" y="28" width="45" height="24" rx="3" fill="var(--ok-soft)"/>
        <path d="m41 49 10-9 6 5 9-10 20 17H44q-3 0-3-3" fill="var(--ok)" opacity=".65"/>
        <circle cx="49" cy="34" r="3" fill="var(--amber)"/>
      </g>
      <g transform="rotate(9 85 52)">
        <rect x="57" y="12" width="56" height="71" rx="6" fill="var(--surface)" stroke="var(--border2)"/>
        <path d="M67 24h17" stroke="var(--accent)" strokeWidth="4" strokeLinecap="round"/>
        <path d="M67 34h36M67 41h36M67 48h24" stroke="var(--border2)" strokeWidth="3" strokeLinecap="round"/>
      </g>
      <path d="M15 51a6 6 0 0 1 6-7h36q5 0 8 3l5 5h54a6 6 0 0 1 6 7l-6 31q-1 7-9 7H30q-8 0-9-7Z" fill="var(--accent)"/>
      <path d="M15 51a6 6 0 0 1 6-7h36q5 0 8 3l5 5h54a6 6 0 0 1 6 7l-6 31q-1 7-9 7H30q-8 0-9-7Z" fill="var(--surface)" opacity=".25"/>
      <path d="M65 74h14m-7-7v14" stroke="white" strokeLinecap="round" strokeWidth="3"/>
    </svg>
  );
}

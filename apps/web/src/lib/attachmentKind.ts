import { IMAGE } from "./stepImages.ts";

export type PreviewFile = {
  name: string;
  size: number;
  mime: string;
  path?: string;
  preview?: string;
  state?: "up" | "ok" | "err";
};

export function attachmentKind({ name, mime }: Pick<PreviewFile, "name" | "mime">) {
  if (IMAGE.test(mime) || /\.(png|jpe?g|gif|webp|avif|bmp)$/i.test(name)) return "image";
  if (mime === "application/pdf" || /\.pdf$/i.test(name)) return "pdf";
  if (/\.(docx|xlsx|pptx)$/i.test(name)) return "office";
  if (/^audio\//.test(mime) || /\.(wav|mp3|m4a|ogg|flac)$/i.test(name)) return "audio";
  if (/\.(mp4|webm|mov)$/i.test(name)) return "video";
  if (/^text\//.test(mime) || /\.(txt|csv|tsv|md|markdown|jsonl?|ya?ml|xml|toml|html?|css|log|ini|go|py|[jt]sx?|java|rs|c|h|cpp|swift|kt|rb|php|sh|sql|svg)$/i.test(name)) return "text";
  return "file";
}

export function fileType(name: string) {
  return /\.([a-z0-9]{1,8})$/i.exec(name)?.[1].toUpperCase();
}

/** A preview always shows source text. Never execute uploaded HTML or SVG. */
export async function textPreview(src: string, signal: AbortSignal) {
  const response = await fetch(src, { signal });
  if (!response.ok) throw new Error("HTTP " + response.status);
  const blob = await response.blob();
  const limit = 256 * 1024;
  const text = new TextDecoder().decode(await blob.slice(0, limit).arrayBuffer(), { stream: blob.size > limit });
  if (text.includes("\0")) throw new Error("binary");
  return { text, truncated: blob.size > limit };
}

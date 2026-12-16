import type { Step } from "../projection";

export function parsedArgs(args: unknown): Record<string, unknown> {
  if (typeof args === "string") {
    try {
      const v: unknown = JSON.parse(args);
      return v && typeof v === "object" ? (v as Record<string, unknown>) : {};
    } catch {
      return {};
    }
  }
  return args && typeof args === "object" ? (args as Record<string, unknown>) : {};
}

export const IMAGE = /^image\/(png|jpeg|gif|webp)$/i;

/** Tool results and computer/action can both reference the same screenshot.
 * OCR returns text, so only a successful OCR call contributes its source. */
export function stepImages(steps: Step[]) {
  const paths = new Set<string>();
  const pdfs = new Set<string>();
  function add(path: unknown, mime = "") {
    if (typeof path !== "string" || !path || /^(?:[a-z]+:|[/\\])|(?:^|[/\\])\.\.(?:[/\\]|$)/i.test(path)) return;
    if (IMAGE.test(mime) || /\.(?:png|jpe?g|gif|webp)$/i.test(path)) paths.add(path);
    else if (mime === "application/pdf" || /\.pdf$/i.test(path)) pdfs.add(path);
  }
  for (const { call, computer, result } of steps) {
    for (const action of computer ?? []) if (action.screenshot) add(action.screenshot, "image/png");
    if (!result || result.isError) continue;
    for (const file of result.attachments ?? []) add(file.path, file.mime);
    if (call.name === "ocr_file") add(parsedArgs(call.args).path);
  }
  return { images: Array.from(paths, (path) => ({ path })), pdfs: [...pdfs] };
}

import { useEffect, useState } from "react";
import { t } from "../i18n";
import { errMsg } from "./errors";
import type { PDFDocumentProxy } from "./pdf";

/** One document per open preview. Import the worker only for a visible PDF. */
export function usePdfDocument(src?: string) {
  const [doc, setDoc] = useState<PDFDocumentProxy | null>(null);
  const [err, setErr] = useState("");
  useEffect(() => {
    setDoc(null);
    setErr("");
    if (!src) return;
    const controller = new AbortController();
    const { signal } = controller;
    let opened: PDFDocumentProxy | undefined;
    (async () => {
      const [{ openPdf }, res] = await Promise.all([import("./pdf"), fetch(src, { signal })]);
      if (!res.ok) throw new Error(res.status === 400 ? t("pdf.tooLarge") : "HTTP " + res.status);
      const data = await res.arrayBuffer();
      if (signal.aborted) return;
      opened = await openPdf(new Uint8Array(data));
      if (signal.aborted) return void opened.loadingTask.destroy();
      setDoc(opened);
    })().catch((e) => {
      if (!signal.aborted) setErr(e?.name === "PasswordException" ? t("pdf.locked") : errMsg(e));
    });
    return () => {
      controller.abort();
      void opened?.loadingTask.destroy();
    };
  }, [src]);
  return { doc, err };
}

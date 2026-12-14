import { useMemo, type ReactNode } from "react";
import { Check, Copy, X } from "lucide-react";
import { useCopy } from "../../clipboard";
import { t } from "../../i18n";
import { formatLogJSON } from "../../lib/logJSON";
import { toast } from "../../store";
import { Dialog, DialogTitle } from "../Dialog";
import { LogJSONView, type FilterByID } from "./LogJSONView";

interface TextProps {
  title: string;
  text: string;
  children?: ReactNode;
  onClose: () => void;
  filterByID?: FilterByID;
}

/** Full text is always the value already returned by the masked query. */
export function ResultTextDialog({ title, text, onClose, children, filterByID }: TextProps) {
  const { copy, copied } = useCopy();
  const doc = useMemo(() => formatLogJSON(text), [text]);
  return (
    <Dialog portal scrimClassName="ds-dialog-scrim" className="ds-modal ds-text-dialog" onClose={onClose}>
      <div className="ds-mhead">
        <DialogTitle as="b">{title}</DialogTitle>
        <button type="button" className="ib" aria-label={t("common.close")} onClick={onClose}><X size={16} /></button>
      </div>
      <div className="ds-text-content" tabIndex={0}>
        {doc ? <LogJSONView doc={doc} raw={text} filter={filterByID} /> : <pre>{text}</pre>}
        {children}
      </div>
      <div className="ds-mfoot">
        <button type="button" className="btn sm" onClick={() => void copy(text).then((ok) => { if (!ok) toast(t("msg.copyFailed"), "error"); })}>
          {copied ? <Check size={14} /> : <Copy size={14} />}
          {copied ? t("msg.copied") : t(doc ? "ds.res.copyRaw" : "ds.res.copy")}
        </button>
      </div>
    </Dialog>
  );
}

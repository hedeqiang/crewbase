import { useState } from "react";
import { Check, Copy, Filter } from "lucide-react";
import { useCopy } from "../../clipboard";
import { t } from "../../i18n";
import { formatLogJSON, type JSONField } from "../../lib/logJSON";
import { toast } from "../../store";
import { CodeBlock } from "../Markdown";

type Document = NonNullable<ReturnType<typeof formatLogJSON>>;
export type FilterByID = (key: string, value: string) => void;

const requestID = /^(request_?id|trace_?id|correlation_?id)$/i;
const transportField = /^(ua|user_?agent|client_?ip|caller|ts|timestamp)$/i;
const priority = ["status", "method", "path", "error_message", "error_code", "request_id"];
const modes = [
  { name: "summary", label: "ds.res.logSummary" },
  { name: "pretty", label: "ds.res.pretty" },
  { name: "raw", label: "ds.res.raw" },
] as const;

export function IdentifierActions({ field, value, filter }: { field: string; value: string; filter?: FilterByID }) {
  const { copy, copied } = useCopy();
  return (
    <span className="ds-id-actions">
      <button type="button" className="ib" title={t("ds.res.copyID")} aria-label={t("ds.res.copyID")}
        onClick={() => void copy(value).then((ok) => { if (!ok) toast(t("msg.copyFailed"), "error"); })}>
        {copied ? <Check size={14} /> : <Copy size={14} />}
      </button>
      {filter && (
        <button type="button" className="btn sm ghost" onClick={() => filter(field, value)}>
          <Filter size={12} />{t("ds.res.filterID")}
        </button>
      )}
    </span>
  );
}

function LogFields({ fields, filter }: { fields: JSONField[]; filter?: FilterByID }) {
  return (
    <dl className="ds-log-fields">
      {fields.map(({ key, source }, i) => {
        // Keep the exact source for numbers, including large IDs.
        const value: string = source.startsWith('"') ? JSON.parse(source) : source;
        return (
          <div key={i} className={key === "error_message" && (source.startsWith('"') || /^-?\d/.test(source)) && value ? "ds-log-failure" : undefined}>
            <dt>{key}</dt>
            <dd>
              {value || t("ds.res.blank")}
              {requestID.test(key) && (source.startsWith('"') || /^-?\d/.test(source)) && value && value !== "[REDACTED]" && <IdentifierActions field={key} value={value} filter={filter} />}
            </dd>
          </div>
        );
      })}
    </dl>
  );
}

function NestedField({ field }: { field: JSONField }) {
  const key = field.key.toLowerCase();
  const [open, setOpen] = useState(key === "request" || key === "response");
  const title = key === "request" ? t("ds.res.request") : key === "response" ? t("ds.res.response") : field.key;
  return (
    <details className="ds-collection" open={open} onToggle={(e) => setOpen(e.currentTarget.open)}>
      <summary>{title}</summary>
      {open && <CodeBlock lang="json" code={formatLogJSON(field.source)?.pretty ?? field.source} />}
    </details>
  );
}

function Overview({ fields, filter }: { fields: JSONField[]; filter?: FilterByID }) {
  const primary: JSONField[] = [];
  const nested: JSONField[] = [];
  const extra: JSONField[] = [];
  for (const field of fields) {
    if (field.source.startsWith("{") || field.source.startsWith("[")) nested.push(field);
    else if (transportField.test(field.key)) extra.push(field);
    else primary.push(field);
  }
  if (primary.some((field) => field.key === "method")) {
    const rank = ({ key }: JSONField) => priority.includes(key) ? priority.indexOf(key) : priority.length;
    primary.sort((a, b) => rank(a) - rank(b));
  }
  return (
    <>
      <LogFields fields={primary} filter={filter} />
      {nested.map((field, index) => <NestedField key={index} field={field} />)}
      {extra.length > 0 && (
        <details className="ds-collection">
          <summary>{t("ds.res.logContext", { n: extra.length })}</summary>
          <LogFields fields={extra} />
        </details>
      )}
    </>
  );
}

export function LogJSONView({ doc, raw, filter }: { doc: Document; raw: string; filter?: FilterByID }) {
  const overview = doc.fields.length > 0 && doc.fields.length <= 100;
  const [mode, setMode] = useState<typeof modes[number]["name"]>(overview ? "summary" : "pretty");
  return (
    <div className="ds-log-json">
      <div className="ds-json-toolbar">
        <div className="ds-vseg" role="group" aria-label={t("ds.res.views")}>
          {modes.map(({ name, label }) => name === "summary" && !overview ? null : (
            <button key={name} type="button" aria-pressed={mode === name} onClick={(e) => {
              e.currentTarget.closest(".ds-text-content")?.scrollTo(0, 0);
              setMode(name);
            }}>{t(label)}</button>
          ))}
        </div>
      </div>
      {mode === "summary" ? <Overview fields={doc.fields} filter={filter} />
        : mode === "pretty" ? <CodeBlock lang="json" code={doc.pretty} />
        : <pre>{raw}</pre>}
    </div>
  );
}

import "../../styles/secret-guard.css";
import { useMemo, useRef } from "react";
import { AlertTriangle, Check, KeyRound, Lock, ShieldAlert, X } from "lucide-react";
import { Dialog, DialogTitle } from "../Dialog";
import { t } from "../../i18n";
import { isComposing } from "../../ime";
import { validateGuardItems, type SecretGuardItem, type SecretRowIssue } from "../../lib/secretGuard";

export interface SecretGuardDialogProps {
  items: SecretGuardItem[];
  existingNames: Set<string>;
  canStore: boolean;
  unavailableReason?: string;
  mode: "send" | "replace";
  busy: boolean;
  error?: string;
  onChangeItems: (updater: (items: SecretGuardItem[]) => SecretGuardItem[]) => void;
  onStore: () => void;
  onSendRaw: () => void;
  onCancel: () => void;
}

function issueMessage(issue: SecretRowIssue): string {
  switch (issue) {
    case "empty":
      return t("sec.nameEmpty");
    case "invalid":
      return t("sec.nameInvalid");
    case "reserved":
      return t("sec.nameReserved");
    case "duplicate":
      return t("sec.nameDuplicate");
  }
}

export default function SecretGuardDialog({
  items,
  existingNames,
  canStore,
  unavailableReason,
  mode,
  busy,
  error,
  onChangeItems,
  onStore,
  onSendRaw,
  onCancel,
}: SecretGuardDialogProps) {
  const issues = useMemo(() => (canStore ? validateGuardItems(items) : {}), [canStore, items]);
  const checkedCount = useMemo(() => items.filter((it) => it.checked).length, [items]);
  const savedCount = useMemo(() => items.filter((it) => it.saved).length, [items]);
  const hasIssues = Object.keys(issues).length > 0;
  const canConfirmStore = canStore && checkedCount > 0 && !hasIssues && !busy;
  const backBtnRef = useRef<HTMLButtonElement>(null);

  const toggleItem = (idx: number) => {
    if (busy || items[idx]?.saved) return;
    onChangeItems((prev) => prev.map((it, i) => (i === idx ? { ...it, checked: !it.checked, error: undefined } : it)));
  };

  const updateName = (idx: number, value: string) => {
    if (busy || items[idx]?.saved) return;
    onChangeItems((prev) => prev.map((it, i) => (i === idx ? { ...it, name: value, error: undefined } : it)));
  };

  return (
    <Dialog
      portal
      className="sg-modal"
      role="dialog"
      initialFocus={!canStore ? backBtnRef : undefined}
      onClose={onCancel}
      canClose={() => !busy}
    >
      <div className="mhd sg-head">
        <span className="sg-icon" aria-hidden="true">
          {canStore ? <KeyRound size={16} /> : <ShieldAlert size={16} />}
        </span>
        <DialogTitle>{t("sec.guardTitle", { n: items.length })}</DialogTitle>
        <button
          type="button"
          className="ix"
          aria-label={t("common.close")}
          disabled={busy}
          onClick={onCancel}
        >
          <X size={16} />
        </button>
      </div>

      <form
        className="mbd sg-body"
        onKeyDown={(e) => {
          if (isComposing(e) && e.key === "Enter") e.preventDefault();
        }}
        onSubmit={(e) => {
          e.preventDefault();
          if (canConfirmStore) onStore();
        }}
      >
        <p className="sg-desc">{t(canStore ? "sec.guardDesc" : "sec.guardNoVaultDesc")}</p>

        {!canStore && (
          <div className="sg-notice" role="status">
            <AlertTriangle size={14} aria-hidden="true" />
            <span>{unavailableReason || t("sec.guardNoVaultReason")}</span>
          </div>
        )}

        <div className="sg-list" role="list">
          {items.map((it, idx) => {
            const issue = issues[idx];
            const trimmed = it.name.trim();
            const willOverwrite = canStore && it.checked && !it.saved && !issue && existingNames.has(trimmed);
            return (
              <div
                key={it.secret.value}
                role="listitem"
                className={"sg-item" + (canStore && !it.checked ? " off" : "") + (issue || it.error ? " bad" : "")}
              >
                <div className="sg-top">
                  {canStore && (
                    <button
                      type="button"
                      role="checkbox"
                      aria-checked={it.checked}
                      aria-label={t("sec.selectItem", { label: it.secret.label })}
                      disabled={busy || !!it.saved}
                      className={"sg-check" + (it.checked ? " on" : "")}
                      onClick={() => toggleItem(idx)}
                    >
                      {it.checked && <Check size={11} strokeWidth={2.75} />}
                    </button>
                  )}
                  <span className="sg-kind">{it.secret.label}</span>
                  <code className="sg-mask">{it.secret.masked}</code>
                  {it.secret.ranges.length > 1 && (
                    <span className="sg-count">{t("sec.occurrences", { n: it.secret.ranges.length })}</span>
                  )}
                  {it.saved && (
                    <span className="sg-saved">
                      <Check size={11} strokeWidth={2.6} />
                      {t("sec.savedTag")}
                    </span>
                  )}
                </div>

                {canStore && (
                  <div className="sg-edit">
                    <div className={"elsec-namebox sg-namebox" + (issue ? " bad" : "")}>
                      <span className="elsec-pre">vault:crewbase/</span>
                      <input
                        className="fi mono elsec-namein"
                        type="text"
                        autoComplete="off"
                        spellCheck={false}
                        maxLength={64}
                        aria-label={t("sec.nameLabel", { label: it.secret.label })}
                        aria-invalid={!!issue}
                        disabled={busy || !it.checked || !!it.saved}
                        value={it.name}
                        onChange={(e) => updateName(idx, e.target.value)}
                      />
                    </div>
                    {issue && <span className="sg-hint err">{issueMessage(issue)}</span>}
                    {!issue && it.error && <span className="sg-hint err">{it.error}</span>}
                    {!issue && !it.error && willOverwrite && (
                      <span className="sg-hint warn">{t("sec.nameOverwrite")}</span>
                    )}
                  </div>
                )}
              </div>
            );
          })}
        </div>

        {savedCount > 0 && (
          <div className="sg-notice" role="status">
            <Lock size={14} aria-hidden="true" />
            <span>{t("sec.guardPartialSavedNote", { n: savedCount })}</span>
          </div>
        )}

        {error && (
          <div className="sg-err" role="alert">
            <AlertTriangle size={14} aria-hidden="true" />
            <span>{error}</span>
          </div>
        )}

        <div className="mft sg-foot">
          <button
            ref={backBtnRef}
            type="button"
            className={canStore ? "btn ghost sm" : "btn pri sm"}
            disabled={busy}
            onClick={onCancel}
          >
            {t(canStore ? "common.cancel" : "sec.backToEdit")}
          </button>
          <span className="sg-sp" />
          {mode === "send" && (
            <button type="button" className="btn sm" disabled={busy} onClick={onSendRaw}>
              {t(savedCount > 0 ? "sec.guardSendPartial" : "sec.guardSendRaw")}
            </button>
          )}
          {canStore && (
            <button type="submit" className="btn pri sm" disabled={!canConfirmStore}>
              <Lock size={13} />
              {t(mode === "replace" ? "sec.guardStoreReplace" : "sec.guardStoreSend")}
            </button>
          )}
        </div>
      </form>
    </Dialog>
  );
}

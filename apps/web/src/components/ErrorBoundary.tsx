// Error boundaries: a render error in one part of the screen shows a small
// explanation with "Try again" / "Reload" there instead of blanking the whole
// app. The root one wraps everything (main.tsx); regions (Panel, Settings, a
// feed row, renderers) get their own so the rest keeps working.
import { Component, type ErrorInfo, type ReactNode } from "react";
import { CircleAlert, RotateCw } from "lucide-react";
import { t } from "../i18n";
import { isChunkError, reloadOnce } from "../lib/chunks";
import { rawErr } from "../lib/errors";

type Props = {
  children: ReactNode;
  /** "page" fills its region with a centred card; "inline" is one line (a feed row, a rendered block) */
  variant?: "page" | "inline";
  /** extra class for the fallback (e.g. to fill a panel) */
  className?: string;
  /** when this changes after an error, the children are tried again (e.g. the conversation id) */
  resetKey?: unknown;
};

type State = { error: Error | null; key: unknown };

export class ErrorBoundary extends Component<Props, State> {
  state: State = { error: null, key: this.props.resetKey };

  static getDerivedStateFromError(error: unknown): Partial<State> {
    return { error: error instanceof Error ? error : new Error(rawErr(error)) };
  }

  static getDerivedStateFromProps(props: Props, state: State): Partial<State> | null {
    if (props.resetKey !== state.key) return { key: props.resetKey, error: null };
    return null;
  }

  componentDidCatch(error: unknown, info: ErrorInfo) {
    // a stale chunk after an upgrade: one automatic reload fixes it
    if (isChunkError(error) && reloadOnce()) return;
    console.error("[crewbase] render error", error, info.componentStack);
  }

  private retry = () => this.setState({ error: null });

  render() {
    const { error } = this.state;
    if (!error) return this.props.children;
    if (this.props.variant === "inline") return <InlineFallback error={error} onRetry={this.retry} className={this.props.className} />;
    return <PageFallback error={error} onRetry={this.retry} className={this.props.className} />;
  }
}

function PageFallback({ error, onRetry, className }: { error: Error; onRetry: () => void; className?: string }) {
  const chunk = isChunkError(error);
  return (
    <div className={"ebox" + (className ? " " + className : "")} role="alert">
      <div className="ebox-card">
        <CircleAlert size={22} className="ebox-ic" aria-hidden />
        <b className="ebox-title">{t("eb.title")}</b>
        <p className="small ebox-desc">{chunk ? t("eb.chunkDesc") : t("eb.desc")}</p>
        <div className="ebox-acts">
          {!chunk && (
            <button type="button" className="btn ghost" onClick={onRetry}>
              {t("eb.retry")}
            </button>
          )}
          <button type="button" className="btn pri" onClick={() => location.reload()}>
            <RotateCw size={13} />
            {t("eb.reload")}
          </button>
        </div>
        <details className="ebox-det">
          <summary className="small">{t("eb.details")}</summary>
          <pre className="ebox-pre">{(error.stack || `${error.name}: ${error.message}`).slice(0, 4000)}</pre>
        </details>
      </div>
    </div>
  );
}

function InlineFallback({ error, onRetry, className }: { error: Error; onRetry: () => void; className?: string }) {
  return (
    <div className={"ebline" + (className ? " " + className : "")} role="alert">
      <CircleAlert size={13} aria-hidden />
      <span className="small" title={error.message}>
        {t("eb.inline")}
      </span>
      <button type="button" className="btn sm ghost" onClick={isChunkError(error) ? () => location.reload() : onRetry}>
        {isChunkError(error) ? t("eb.reload") : t("eb.inlineRetry")}
      </button>
    </div>
  );
}

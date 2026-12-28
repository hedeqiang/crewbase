import { StrictMode, Suspense } from "react";
import { createRoot } from "react-dom/client";
import { App } from "./App";
import { getLang, loadLang, setLang } from "./i18n";
import "./styles/index.css";
import { openSession, setState } from "./store";
import { initCompanion } from "./companion";
import { ErrorBoundary } from "./components/ErrorBoundary";
import { installChunkRecovery, lazyRetry } from "./lib/chunks";

// a chunk that went missing after an upgrade reloads the page once
installChunkRecovery();

// Dev-only hook for the screenshot scripts.
if (import.meta.env.DEV) (window as unknown as { __cb?: unknown }).__cb = { setState, openSession };


// installable companion: service worker + notification taps open the conversation
const studio = window.crewbaseStudio;
const StudioWindow = lazyRetry(() => import("./components/office/StudioWindow"));
if (!studio) initCompanion((url) => {
  location.hash = new URL(url, location.origin).hash;
});

// the English catalog is its own chunk: fetch it before the first paint
const lang = getLang();
void loadLang(lang)
  .catch(() => {}) // falls back to Chinese strings rather than a blank page
  .then(() => {
    setLang(lang);
    createRoot(document.getElementById("root")!).render(
      <StrictMode>
        <ErrorBoundary className="eroot">
          {studio ? <Suspense fallback={null}><StudioWindow /></Suspense> : <App />}
        </ErrorBoundary>
      </StrictMode>,
    );
  });

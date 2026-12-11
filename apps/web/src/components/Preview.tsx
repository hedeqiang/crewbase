import { useMemo } from "react";
import { AppWindow, Eye } from "lucide-react";
import { API, type AgentView, type PreviewInfo } from "../api";
import { t } from "../i18n";
import { getState, openPreview, sessionAgent, toast, isDocsLink } from "../store";
import { addrOf, isSafeFrameURL, localLinks } from "../lib/previewUrl";
import { errMsg } from "../lib/errors";

export { addrOf, isSafeFrameURL, localLinks };

/** The turn's line for preview/opened: 打开了预览：xx (opens it again). */
export function PreviewLine({ p, session }: { p: PreviewInfo; session: string }) {
  return (
    <button className="prvline" type="button" onClick={() => openPreview(session, { ...p, time: new Date().toISOString() })}>
      <Eye size={13} />
      <span>{t("preview.opened", { title: p.title || addrOf(p.url) })}</span>
    </button>
  );
}

function agentFor(session: string | null): AgentView | undefined {
  return sessionAgent(session);
}

/** Opens a workspace file or folder (the Files panel's 预览). */
export async function previewPath(agent: string, path: string, title?: string) {
  const session = getState().current ?? "";
  try {
    const p = await API.openPreview(agent, path, session || undefined, title);
    openPreview(session, p);
  } catch (e) {
    toast(t("preview.failed", { error: errMsg(e) }), "error");
  }
}

/** Opens an ```html code block (saved under .crewbase/previews/ in the
 *  workspace of the conversation's agent). */
export async function previewSnippet(html: string) {
  const session = getState().current ?? "";
  const a = agentFor(session);
  if (!a) return;
  try {
    // the page's own <title> names the tab when it has one
    // (a parsed document runs no scripts; it also decodes &amp; and the like)
    const own = new DOMParser().parseFromString(html, "text/html").title.replace(/\s+/g, " ").trim();
    const p = await API.previewHTML(a.id, html, session || undefined, own ? own.slice(0, 60) : t("preview.snippet"));
    openPreview(session, p);
  } catch (e) {
    toast(t("preview.failed", { error: errMsg(e) }), "error");
  }
}

// one address however it is written: 127.0.0.1:5173 and localhost:5173/
const norm = (u: string) => u.replace("//localhost", "//127.0.0.1").replace("//0.0.0.0", "//127.0.0.1").replace(/\/+$/, "");

/** 在右侧预览 cards for the localhost links of an answer (opened: ones the
 *  turn already showed with preview_open). */
export function LocalPreviewCards({ text, opened }: { text: string; opened?: string[] }) {
  // by value: the list is rebuilt on every render upstream
  const openedKey = (opened ?? []).join("\n");
  const links = useMemo(() => {
    const seen = new Set(openedKey ? openedKey.split("\n").map(norm) : []);
    return localLinks(text).filter((u) => isSafeFrameURL(u) && !seen.has(norm(u)) && !isDocsLink(u));
  }, [text, openedKey]);
  if (!links.length) return null;
  return (
    <div className="prvcards">
      {links.map((u) => (
        <button
          key={u}
          type="button"
          className="prvcard"
          onClick={() => {
            const session = getState().current ?? "";
            openPreview(session, { kind: "url", url: u, title: addrOf(u), agent: agentFor(session)?.id, source: "link", time: new Date().toISOString() });
          }}
        >
          <span className="prvcic">
            <AppWindow size={15} />
          </span>
          <span className="prvct">
            <b>{t("preview.inPanel")}</b>
            <span className="mono small">{addrOf(u)}</span>
          </span>
        </button>
      ))}
    </div>
  );
}

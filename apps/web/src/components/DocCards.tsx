// Cards for links to Open Agent Docs pages in an answer: the page's title
// and its first blocks, read through Crewbase (the docs' HTML is not put in
// the app: the Markdown is drawn by our own renderer), with 在右侧打开.

import { useContext, useEffect, useState } from "react";
import { ExternalLink, FileText, RefreshCw, Shapes } from "lucide-react";
import { SidebarIcon } from "./SidebarIcon";
import { API, openExternal, type DocPageCard } from "../api";
import { t } from "../i18n";
import { ago } from "../format";
import { docsEmbeddable, getState, isDocsLink, openDocs, useStore } from "../store";
import { FeedCtx } from "./MsgExtras";
import { Markdown } from "./Markdown";
import { errMsg } from "../lib/errors";

const URL_RE = /https?:\/\/[^\s<>()`'"\]]+/g;
const MAX = 3;

/** Links to pages of the connected docs server in text (outside code). */
export function docPageLinks(text: string): string[] {
  const prose = text.replace(/(```|~~~)[\s\S]*?(\1|$)/g, " ").replace(/`[^`\n]*`/g, " ");
  const out: string[] = [];
  for (const m of prose.matchAll(URL_RE)) {
    const u = m[0].replace(/[.,;:!?)\]，。；：！？）]+$/, "");
    if (!isDocsLink(u)) continue;
    try {
      const p = new URL(u);
      if (!/^\/p\/[\w-]+\/?$/.test(p.pathname)) continue;
      const key = p.origin + p.pathname.replace(/\/$/, "");
      if (!out.includes(key)) out.push(key);
    } catch {
      continue;
    }
    if (out.length === MAX) break;
  }
  return out;
}

// a card read a moment ago is not read again (several answers link one page)
const CACHE_MAX = 200;
const cache = new Map<string, { at: number; card: DocPageCard | null; err?: string; forbidden?: boolean }>();
function setDocCache(url: string, v: { at: number; card: DocPageCard | null; err?: string; forbidden?: boolean }) {
  if (!cache.has(url) && cache.size >= CACHE_MAX) {
    const oldest = cache.keys().next().value;
    if (oldest !== undefined) cache.delete(oldest);
  }
  cache.set(url, v);
}

export function DocCards({ text }: { text: string }) {
  const ctx = useContext(FeedCtx);
  const connected = !!(ctx ? ctx.agentDocs : getState().agentDocs);
  const tier = ctx ? ctx.tier : getState().tier;
  const me = useStore((s) => s.me);
  if (!connected || tier === "viewer") return null;
  if (tier !== "desktop" && (!me || (me.role !== "owner" && me.role !== "admin"))) return null;
  const links = docPageLinks(text);
  if (!links.length) return null;
  return (
    <div className="doccards">
      {links.map((u) => (
        <DocCard key={u} url={u} />
      ))}
    </div>
  );
}

function DocCard({ url }: { url: string }) {
  const [state, setState] = useState(() => cache.get(url) ?? null);
  const [tick, setTick] = useState(0);
  useEffect(() => {
    const c = cache.get(url);
    if (c && Date.now() - c.at < 15_000 && tick === 0) {
      setState(c);
      return;
    }
    let live = true;
    API.agentDocsPage(url).then(
      (card) => {
        const v = { at: Date.now(), card };
        setDocCache(url, v);
        if (live) setState(v);
      },
      (e) => {
        const forbidden = e?.status === 403;
        const v = forbidden
          ? { at: Date.now(), card: null, forbidden: true }
          : { at: Date.now(), card: null, err: e?.status === 404 ? t("dcard.gone") : errMsg(e) };
        setDocCache(url, v);
        if (live) setState(v);
      },
    );
    return () => {
      live = false;
    };
  }, [url, tick]);

  // the docs on the desktop's loopback cannot be opened from a phone: the card only
  const reachable = docsEmbeddable() || !/^https?:\/\/(127\.0\.0\.1|localhost|\[::1\])[:/]/.test(url);
  const open = () => (docsEmbeddable() ? openDocs(url) : reachable ? openExternal(url) : undefined);
  const card = state?.card;
  const artifact = card?.kind === "artifact";
  const Icon = artifact ? Shapes : FileText;
  if (state?.forbidden) return null;
  if (state && !card)
    return (
      <div className="doccard bad">
        <FileText size={14} />
        <span className="small muted">{state.err}</span>
        <span className="sp" />
        {reachable && (
          <button className="ix" type="button" title={t("ad.open")} aria-label={t("ad.open")} onClick={() => openExternal(url)}>
            <ExternalLink size={13} />
          </button>
        )}
      </div>
    );
  const md = (card?.markdown ?? "").replace(/⟦[^⟧]*⟧\s?/g, "").trim();
  return (
    <div className="doccard">
      <div className="dch">
        <span className="dcic">{card?.icon ? <span className="emoji">{card.icon}</span> : <Icon size={15} />}</span>
        <button type="button" className="dct" onClick={open} title={card?.title}>
          <b>{card ? card.title || t("dcard.untitled") : t("common.loading")}</b>
          <span className="small muted">
            Open Agent Artifacts{card?.updated ? " · " + t("dcard.updated", { when: ago(new Date(card.updated).toISOString()) }) : ""}
          </span>
        </button>
        <button className="ix" type="button" title={t("dcard.refresh")} aria-label={t("dcard.refresh")} onClick={() => setTick((n) => n + 1)}>
          <RefreshCw size={13} />
        </button>
        {reachable && (
          <button className="ix" type="button" title={t("ad.open")} aria-label={t("ad.open")} onClick={() => openExternal(url)}>
            <ExternalLink size={13} />
          </button>
        )}
      </div>
      {card && (
        <button type="button" className="dcbody" onClick={open} title={t("dcard.openRight")}>
          {artifact ? (
            <p className="small muted">{t("dcard.artifact")}</p>
          ) : md ? (
            <div className="fxmd mt">
              <Markdown text={md} />
            </div>
          ) : (
            <p className="small muted">{t("dcard.empty")}</p>
          )}
        </button>
      )}
      {card && (
        <div className="dcfoot">
          {reachable ? (
            <button className="btn sm" type="button" onClick={open}>
              <SidebarIcon side="right" size={14} />
              {docsEmbeddable() ? t("dcard.openRight") : t("ad.open")}
            </button>
          ) : (
            <span className="small muted">{t("dcard.onDesktop")}</span>
          )}
          {card.total > card.shown && <span className="small muted">{t("dcard.more", { n: card.total - card.shown })}</span>}
        </div>
      )}
    </div>
  );
}

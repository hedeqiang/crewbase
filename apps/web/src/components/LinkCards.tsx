import { useContext, useEffect, useState, type ReactNode } from "react";
import { getState, isDocsLink } from "../store";
import { Play } from "lucide-react";
import { API, type LinkCard } from "../api";
import { t } from "../i18n";
import { extractBareCardLinks, extractCardLinks, MAX_LINK_CARDS } from "../linkCards";
import { FeedCtx } from "./MsgExtras";

// Link cards (docs/previews.md, part 一): the first three http(s) links of
// a message, unfurled by the daemon (GET /api/unfurl). Links in code are
// skipped, and so are localhost / LAN addresses (the daemon would refuse
// them anyway; localhost belongs to the 预览 panel). A link that cannot be
// fetched shows nothing.

/** The links worth a card, in order, without duplicates. */
export function cardLinks(text: string): string[] {
  return extractCardLinks(text, isDocsLink);
}

/** Normalized URLs when text is purely 1..MAX_LINK_CARDS bare unfurlable URLs. */
export function bareCardLinks(text: string): string[] | null {
  return extractBareCardLinks(text, isDocsLink);
}

// per page load: one request per link, however often messages re-render
const CACHE_MAX = 200;
const cache = new Map<string, Promise<LinkCard | null>>();
const resolved = new Map<string, LinkCard | null>();
function unfurl(url: string): Promise<LinkCard | null> {
  let p = cache.get(url);
  if (!p) {
    if (cache.size >= CACHE_MAX) {
      const oldest = cache.keys().next().value;
      if (oldest !== undefined) cache.delete(oldest);
    }
    p = API.unfurl(url)
      .catch(() => null)
      .then((card) => {
        if (!resolved.has(url) && resolved.size >= CACHE_MAX) {
          const oldest = resolved.keys().next().value;
          if (oldest !== undefined) resolved.delete(oldest);
        }
        resolved.set(url, card);
        return card;
      });
    cache.set(url, p);
  }
  return p;
}

/** exclude: text whose links already have cards (an answer repeating the
 *  links of the message it answers shows no second card).
 *  replace: fallback node (e.g. a bare-URL user bubble) hidden once every
 *  extracted link has unfurled into a preview card. */
export function LinkCards({ text, mine, exclude, replace }: { text: string; mine?: boolean; exclude?: string; replace?: ReactNode }) {
  const ctx = useContext(FeedCtx);
  const on = ctx ? ctx.linkCards : getState().linkCards;
  if (!on) return <>{replace ?? null}</>;
  const seen = exclude ? new Set(cardLinks(exclude)) : null;
  const links = cardLinks(text).filter((u) => !seen?.has(u));
  if (!links.length) return <>{replace ?? null}</>;
  return <Cards key={links.join(" ")} links={links} mine={mine} replace={replace} />;
}

/** The first MAX_LINK_CARDS links that unfurl, in text order: a card shows once
 *  every link before it has answered, so cards never jump. */
function Cards({ links, mine, replace }: { links: string[]; mine?: boolean; replace?: ReactNode }) {
  const [got, setGot] = useState<Record<string, LinkCard | null>>(() => {
    const init: Record<string, LinkCard | null> = {};
    for (const u of links) {
      if (resolved.has(u)) init[u] = resolved.get(u) ?? null;
    }
    return init;
  });
  // by value: the list is rebuilt on every render upstream (links have no spaces)
  const key = links.join(" ");
  useEffect(() => {
    let live = true;
    for (const u of key.split(" ")) {
      void unfurl(u).then((x) => live && setGot((g) => (u in g && g[u] === x ? g : { ...g, [u]: x })));
    }
    return () => {
      live = false;
    };
  }, [key]);
  const show: LinkCard[] = [];
  for (const u of links) {
    if (!(u in got)) break;
    const c = got[u];
    if (c) show.push(c);
    if (show.length >= MAX_LINK_CARDS) break;
  }
  const covered = !!replace && show.length === links.length;
  if (!show.length) return <>{replace ?? null}</>;
  return (
    <>
      {!covered && replace}
      <div className={"lcards" + (mine ? " mine" : "")}>
        {show.map((c, i) => (
          <OneCard key={c.url + i} c={c} lead={i === 0} />
        ))}
      </div>
    </>
  );
}

function OneCard({ c, lead }: { c: LinkCard; lead?: boolean }) {
  if (c.kind === "image" && c.media) return <ImageCard c={c} />;
  if (c.kind === "video" && c.embed) return <EmbedCard c={c} />;
  if (c.kind === "video" && c.media)
    return (
      <div className="lcard lmedia">
        <video controls preload="metadata" src={c.media} />
      </div>
    );
  if (c.kind === "audio" && c.media)
    return (
      <div className="lcard laudio">
        <span className="lsite">{c.title || c.siteName}</span>
        <audio controls preload="metadata" src={c.media} />
      </div>
    );
  return <PageCard c={c} lead={lead} />;
}

function Img({ src, className, alt = "", onFail, onSize }: { src?: string; className?: string; alt?: string; onFail?: () => void; onSize?: (w: number, h: number) => void }) {
  const [bad, setBad] = useState(false);
  if (!src || bad) return null;
  return (
    <img
      className={className}
      src={src}
      alt={alt}
      loading="lazy"
      referrerPolicy="no-referrer"
      onLoad={(e) => onSize?.(e.currentTarget.naturalWidth, e.currentTarget.naturalHeight)}
      onError={() => {
        setBad(true);
        onFail?.();
      }}
    />
  );
}

function Site({ c }: { c: LinkCard }) {
  return (
    <span className="lsite">
      <Img className="lico" src={c.icon} />
      <span>{c.siteName}</span>
    </span>
  );
}

/** The page's image decides the layout once it loads: a wide share image
 *  (og:image, usually 1200×630) is shown whole, above the text on the first
 *  card and letterboxed beside it on the others, instead of being cropped
 *  to a square; a small one (a logo) keeps its size, not stretched. */
function PageCard({ c, lead }: { c: LinkCard; lead?: boolean }) {
  const [shape, setShape] = useState<"side" | "wide" | "small">("side");
  const size = (w: number, h: number) => setShape(w >= 400 && w / h >= 1.4 ? "wide" : w < 96 || h < 72 ? "small" : "side");
  const banner = shape === "wide" && lead;
  return (
    <a className={"lcard lpage" + (banner ? " lbanner" : "")} href={c.url} target="_blank" rel="noreferrer noopener" title={c.url}>
      <span className="ltext">
        <Site c={c} />
        {c.title && <span className="ltitle">{c.title}</span>}
        {c.description && <span className="ldesc">{c.description}</span>}
      </span>
      <Img className={"lthumb" + (shape === "small" ? " lsmall" : shape === "wide" && !banner ? " lwide" : "")} src={c.image} onSize={size} />
    </a>
  );
}

function ImageCard({ c }: { c: LinkCard }) {
  const [bad, setBad] = useState(false);
  if (bad) return <PageCard c={{ ...c, title: c.title || c.url }} />;
  return (
    <a className="lcard limg" href={c.media} target="_blank" rel="noreferrer noopener" title={c.url}>
      <Img src={c.media} alt={c.title} onFail={() => setBad(true)} />
    </a>
  );
}

/** The player, started by the click that opened it. Not YouTube: its embed
 *  answers autoplay with a "confirm you're not a bot" wall (seen headless,
 *  through a proxy), so there the player's own play button is one more click. */
function playSrc(e: NonNullable<LinkCard["embed"]>): string {
  if (e.provider === "youtube") return e.src;
  if (/autoplay=0/.test(e.src)) return e.src.replace("autoplay=0", "autoplay=1");
  return e.src + (e.src.includes("?") ? "&" : "?") + "autoplay=1";
}

function EmbedCard({ c }: { c: LinkCard }) {
  const [playing, setPlaying] = useState(false);
  const [noThumb, setNoThumb] = useState(!c.image);
  const e = c.embed!;
  const safeEmbed = /^https:\/\//i.test(e.src);
  if (!safeEmbed) return <PageCard c={c} />;
  const title = c.title || t("link.video");
  return (
    <div className="lcard lvideo">
      <div className="lplayer" style={{ aspectRatio: String(e.aspect || 16 / 9) }}>
        {playing ? (
          <iframe
            src={playSrc(e)}
            title={title}
            sandbox="allow-scripts allow-same-origin allow-presentation"
            allow="autoplay; encrypted-media; picture-in-picture; fullscreen"
            allowFullScreen
            referrerPolicy="strict-origin-when-cross-origin"
          />
        ) : (
          <button type="button" className={"lposter" + (noThumb ? " blank" : "")} aria-label={t("link.play", { title })} onClick={() => setPlaying(true)}>
            <Img src={c.image} onFail={() => setNoThumb(true)} />
            <span className="lplay">
              <Play size={22} fill="currentColor" />
            </span>
          </button>
        )}
      </div>
      <a className="ltext" href={c.url} target="_blank" rel="noreferrer noopener" title={c.url}>
        <Site c={c} />
        <span className="ltitle">{title}</span>
      </a>
    </div>
  );
}

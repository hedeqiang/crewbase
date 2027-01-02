import { FeedCtx, ForkBtn, PinBtn, QuoteLine, Reactions, ReplyBtn } from "../MsgExtras";
import { Suspense, useContext, useEffect, useLayoutEffect, useMemo, useRef, useState, type ReactNode } from "react";
import { lazyRetry } from "../../lib/chunks";
import { useCopy } from "../../clipboard";
import { BookOpen, Brain, Check, Search as SearchIcon, Info, Square, Pencil, Share2 } from "lucide-react";
import { CopyMessage, ReadAloud, Regenerate } from "../../lib/icons";
import { ReplyAction, ReplyMenu } from "./ReplyMenu";
import { MAC } from "../../shortcuts";
import { isComposing } from "../../ime";
import { followReply } from "../../lib/replyReader";
import { imSender } from "../../lib/imSessions";
import { desktop, mobile, type AgentView } from "../../api";
import { UsedCmds } from "../SlashLite";
import { t, uiLocale } from "../../i18n";
import { channelEmails, channelMentions, memberHandles } from "../../lib/channelRouting";
import { type AgentItem, type ChannelReceipt, type FeedItem, type TurnStats } from "../../projection";
import { getState, myName, openDesk, toast, toastError, useStore, useStream } from "../../store";
import { speakSupported } from "../../voiceSupport";
import { MsgAttachments, ViewedFiles } from "../Attachments";
import { LocalPreviewCards, PreviewLine } from "../Preview";
import { detailLabel, hhmm, modelLabel, shortModelEffort, replyUsage, tokfmt, costfmt, numLocale } from "../../format";
import { Avatar, MemberAvatar } from "../Avatar";
import { Markdown } from "../Markdown";
import { BARE_URL } from "../../lib/markdown";
import { StreamMarkdown } from "../StreamMarkdown";
import { bareCardLinks, LinkCards } from "../LinkCards";
import { DocCards } from "../DocCards";
import { MsgCtx, SessionCtx, VersionCtx } from "./context";
import { siteOf, speaker } from "./util";
import { turnView } from "./turnView";
import { RetryButton } from "./other";
import { FoldedWords } from "./steps";
import { turnDataResults } from "../../lib/dataResults";
import { TopicCtx, useTopicInfo } from "./topicCard";
import { LiveThought, Segment, ThoughtRow, thoughtMs } from "./timeline";
import { splitStarters, Starters } from "./other";
import { AutoDraftBtn, AutoDraftSlot } from "./autoDraft";
import { SkillDraftBtn, SkillDraftSlot } from "./skillDraft";
import { LibrarySources } from "./LibrarySources";
import { TurnTrace } from "./TurnTrace";

const ChatQueryResults = lazyRetry(() => import("./ChatQueryResults").then((m) => ({ default: m.ChatQueryResults })));
const MediaCard = lazyRetry(() => import("../Media").then((m) => ({ default: m.MediaCard })));
const ArtifactCard = lazyRetry(() => import("../ArtifactCard").then((m) => ({ default: m.ArtifactCard })));
const PageCard = lazyRetry(() => import("../PageCard").then((m) => ({ default: m.PageCard })));

function ReaderButton({ read, disabled }: { read: () => void; disabled?: boolean }) {
  const label = t("msg.nativeReader");
  return <ReplyAction label={label} onClick={read} disabled={disabled}><BookOpen size={16} /></ReplyAction>;
}

function ReadReply({ text }: { text: string }) {
  const open = desktop()?.readReply;
  if (!open) return null;
  return <ReaderButton read={() => {
    const stream = open(text, false);
    stream.close();
    void stream.done.catch(toastError);
  }} />;
}

function ReadLiveReply({ text, streaming }: { text: string; streaming: boolean }) {
  const open = desktop()?.readReply;
  const follow = useRef<ReturnType<typeof followReply> | null>(null);
  const [reading, setReading] = useState(false);
  useEffect(() => {
    follow.current?.(text, !streaming);
  }, [text, streaming]);
  useEffect(() => () => { follow.current?.("", true); }, []);
  if (!open || !text || !streaming) return null;
  const read = () => {
    if (reading) return;
    const stream = open(text, true);
    setReading(true);
    follow.current = followReply(stream, text);
    void stream.done.catch(toastError).finally(() => {
      follow.current = null;
      setReading(false);
    });
  };
  return <ReaderButton read={read} disabled={reading} />;
}

const ChannelPost = lazyRetry(() => import("./ChannelPost"));

function CopyBtn({ text }: { text: string }) {
  const { copied, copy } = useCopy();
  const label = copied ? t("msg.copied") : t("msg.copy");
  return (
    <button
      type="button"
      className={"ix mact" + (copied ? " on copied" : "")}
      aria-label={label}
      title={label}
      onClick={() =>
        void copy(text).then((ok) => {
          if (ok) mobile()?.haptic("light");
          else toast(t("msg.copyFailed"));
        })
      }
    >
      {copied ? <Check size={18} strokeWidth={2.2} /> : <CopyMessage size={18} strokeWidth={1.8} />}
    </button>
  );
}

function ShareBtn({ text }: { text: string }) {
  const mob = mobile();
  if (!mob) return null;
  return (
    <ReplyAction
      label={t("mobile.share")}
      onClick={() => {
        mob.haptic("light");
        void mob.share(text).catch(() => {});
      }}
    >
      <Share2 size={16} />
    </ReplyAction>
  );
}

/** Model · speed on the left; tokens and cost of the whole turn on the right. */
function ReplyStats({ stats }: { stats: TurnStats }) {
  const feedCtx = useContext(FeedCtx);
  const models = feedCtx ? feedCtx.models : getState().models;
  const u = replyUsage(models, stats);
  const total = u.input + u.output;
  const name = u.model ? shortModelEffort(models, u.model) : null;
  const tokTitle = t("msg.tokensTitle", {
    calls: u.calls,
    input: numLocale(u.input),
    cache: u.cacheRead ? t("msg.cacheRead", { n: numLocale(u.cacheRead) }) : "",
    output: numLocale(u.output),
  });
  return (
    <div className="replystats">
      <span className="rs-l">
        {name && u.model && (
          <span className="rs-model" title={modelLabel(models, u.model)}>
            {name.name}
            {name.effort && <span className="effs">{name.effort}</span>}
          </span>
        )}
        {u.speed !== undefined && (
          <span title={t("msg.speedTitle")}>
            {name ? " · " : ""}
            {t("msg.speed", { n: u.speed >= 100 ? Math.round(u.speed) : u.speed.toFixed(1) })}
          </span>
        )}
      </span>
      {total > 0 && (
        <span className="rs-r">
          <span className="rs-tok" title={tokTitle} aria-label={tokTitle}>
            {tokfmt(total)} tokens
          </span>
          {u.cost !== undefined && (
            <span className="rs-cost" title={t("msg.costTitle")}>
              {costfmt(u.cost)}
            </span>
          )}
          {u.local && (
            <span className="rs-cost free" title={t("msg.localTitle")}>
              {t("msg.local")}
            </span>
          )}
        </span>
      )}
    </div>
  );
}

function MentionText({ text, receipts }: { text: string; receipts?: ChannelReceipt[] }) {
  const agents = useStore((s) => s.agents);
  const channel = !!useContext(TopicCtx);
  const parts = useMemo(() => {
    const members = receipts ? receipts.map((r) => agents[r.agent] ?? { id: r.agent, name: r.agent }) : Object.values(agents);
    const handles = memberHandles(members);
    const out: ReactNode[] = [];
    let last = 0;
    function prose(end: number) {
      const offset = last;
      for (const m of text.slice(offset, end).matchAll(BARE_URL)) {
        const at = offset + m.index;
        out.push(text.slice(last, at), <a key={at} href={m[0]} target="_blank" rel="noopener noreferrer">{m[0]}</a>);
        last = at + m[0].length;
      }
      out.push(text.slice(last, end));
    }
    function plain(end: number) {
      if (channel) {
        const offset = last;
        for (const m of channelEmails(text.slice(offset, end))) {
          prose(offset + m.start);
          out.push(<a key={offset + m.start} href={"mailto:" + m.email}>{m.email}</a>);
          last = offset + m.end;
        }
      }
      prose(end);
    }
    for (const m of channelMentions(text)) {
      if (!m.handle || !handles.get(m.handle.toLowerCase())) continue;
      plain(m.start);
      out.push(<span key={m.start} className="mchip">@{m.handle}</span>);
      last = m.end;
    }
    plain(text.length);
    return out;
  }, [text, agents, receipts, channel]);
  return <>{parts}</>;
}

function ChannelReceipts({ receipts }: { receipts: ChannelReceipt[] }) {
  const agents = useStore((s) => s.agents);
  const list = (
    <div className="channel-receipts">
      {receipts.map(({ agent, status }) => {
        const a = agents[agent];
        const duplicate = a && receipts.some((r) => r.agent !== agent && agents[r.agent]?.name === a.name);
        const state = status === "queued" && a?.paused ? "paused" : status;
        return (
          <span key={agent} title={"@" + agent} data-status={state}>
            {duplicate ? "@" + agent : a?.name ?? agent} <span>{t(`ch.receipt.${state}`)}</span>
          </span>
        );
      })}
    </div>
  );
  if (receipts.length <= 4) return list;
  const done = receipts.filter((r) => r.status === "completed").length;
  const failed = receipts.filter((r) => ["failed", "blocked", "incomplete", "refused", "rejected", "cancelled", "interrupted", "unconfirmed"].includes(r.status)).length;
  return (
    <details className="channel-group">
      <summary>{t("ch.receiptSummary", { done, n: receipts.length })}{failed > 0 && " · " + t("ch.checkReceipts", { n: failed })}</summary>
      {list}
    </details>
  );
}

/** Characters of a user message shown before it folds. */
const LONG_MSG = 400;

export function UserMsg({ it }: { it: Extract<FeedItem, { k: "user" }> }) {
  const acts = useContext(MsgCtx);
  const sid = useContext(SessionCtx);
  const im = useStore((s) => s.sessions[sid]?.kind === "im");
  const version = useContext(VersionCtx);
  const pager = version?.id === it.id ? version.pager : null;
  const cut = useMemo(() => {
    const text = it.text || "";
    // Logs or pasted snippets can take a full screen below the character limit.
    const lines = text.split("\n", 13);
    const edge = lines.length > 12 ? lines.slice(0, 9).join("\n").length : text.length;
    const n = Math.min(edge, text.length > LONG_MSG * 1.5 ? LONG_MSG : text.length);
    return /[\uD800-\uDBFF]/.test(text[n - 1]) ? n - 1 : n;
  }, [it.text]);
  const long = cut < (it.text?.length ?? 0);
  const [expanded, setExpanded] = useState(false);
  const [editing, setEditing] = useState(false);
  const [draft, setDraft] = useState(it.text);
  const [busy, setBusy] = useState(false);
  const ta = useRef<HTMLTextAreaElement>(null);
  const editButton = useRef<HTMLButtonElement>(null);
  const cancelEdit = () => {
    if (busy) return;
    setEditing(false);
    requestAnimationFrame(() => editButton.current?.focus({ preventScroll: true }));
  };
  // a channel message with a topic: its card says how it goes (the receipts are in the topic)
  const topic = useTopicInfo(it.seq);
  const topicScope = useContext(TopicCtx);
  const inTopic = topicScope?.pane !== undefined;
  const me = useStore((s) => s.me);
  const mine = !me || me.role === "owner" ? !it.from : it.from === me.name;
  // Only other channel members need an avatar and a sender header.
  const showAuthor = !!topicScope && !mine;
  const editable = !!acts && !it.recheck && !it.superseded && it.seq > acts.compactedUpto && (!it.to || it.to === acts.agent.id) && !!it.text;
  useLayoutEffect(() => {
    const el = ta.current;
    if (!el) return;
    el.style.height = "auto";
    el.style.height = Math.min(el.scrollHeight, 320) + "px";
  }, [draft, editing]);
  useLayoutEffect(() => {
    const el = ta.current;
    if (!editing || !el) return;
    el.focus();
    el.setSelectionRange(el.value.length, el.value.length);
    el.scrollTop = el.scrollHeight;
    el.closest(".editing")?.scrollIntoView({ block: "nearest" });
  }, [editing]);
  const submit = async () => {
    if (!acts || !draft.trim() || busy || !acts.idle) return;
    setBusy(true);
    const ok = await acts.resend(it.seq, draft, setDraft);
    setBusy(false);
    if (ok) setEditing(false);
  };
  if (editing && acts)
    return (
      <div className="m-user">
        <div className="bubble editing">
          {it.checks && <small>{t("verify.keep", { n: it.checks.length })}</small>}
          <textarea
            ref={ta}
            value={draft}
            readOnly={busy}
            aria-label={t("msg.edit")}
            onChange={(e) => setDraft(e.target.value)}
            onKeyDown={(e) => {
              if (isComposing(e)) return;
              if (e.key === "Escape") {
                e.preventDefault();
                if (!busy) cancelEdit();
              } else if (e.key === "Enter" && (e.metaKey || e.ctrlKey)) {
                e.preventDefault();
                void submit();
              }
            }}
          />
          <div className="editfoot">
            <span className="small">{t("msg.editHint")}</span>
            <span className="editbtns">
              <button type="button" className="btn ghost" disabled={busy} onClick={cancelEdit}>
                {t("common.cancel")}
              </button>
              <button
                type="button"
                className="btn pri"
                disabled={!draft.trim() || busy || !acts.idle}
                title={acts.idle ? t("msg.editKeys", { key: MAC ? "⌘↩" : "Ctrl+↩" }) : t("msg.busy", { name: acts.agent.name })}
                onClick={() => void submit()}
              >
                {t("msg.send")}
              </button>
            </span>
          </div>
        </div>
      </div>
    );
  const visibleText = long && !expanded ? it.text.slice(0, cut) + "…" : it.text;
  const showBubble = !!(it.text || it.use?.length || !it.attachments?.length);
  const bubble = showBubble ? (
    <div className={"bubble" + (long && !expanded ? " clipped" : "")} title={topicScope && mine ? hhmm(it.time) : undefined}>
      {it.from && !topicScope && <span className="from" title={im ? it.from : undefined}>{im ? imSender(it.from) + " · " + hhmm(it.time) : it.from}</span>}
      <UsedCmds use={it.use} />
      {it.joined && <div className="user-checks">{t("steer.joined")}</div>}
      {it.checks && <details className="user-checks"><summary>{t("verify.planned", { n: it.checks.length })}</summary>
        {it.checks.map((check, i) => <code key={i}>{check}</code>)}
      </details>}
      {/@|https?:\/\//i.test(visibleText) && !(long && !expanded) ? <MentionText receipts={it.receipts} text={visibleText} /> : visibleText}
      {long && (
        <button type="button" className="bubmore" aria-expanded={expanded} onClick={() => setExpanded(!expanded)}>
          {expanded ? t("msg.collapse") : t("msg.expand", { n: it.text.length.toLocaleString(uiLocale()) })}
        </button>
      )}
    </div>
  ) : null;
  const bareLinks = !!bubble && !!it.text && !it.from && !it.use?.length && !!bareCardLinks(it.text);
  const post = !!topicScope && !inTopic;
  const content = (
    <>
      {it.reply && <QuoteLine q={it.reply} mine={!showAuthor} inline={post} />}
      {it.attachments?.length ? <MsgAttachments agent={it.to} items={it.attachments} /> : null}
      {!bareLinks && bubble}
      {it.text && <LinkCards text={it.text} mine={!showAuthor} replace={bareLinks ? bubble : undefined} />}
    </>
  );
  const edit = editable && (
    <button
      ref={editButton}
      data-edit-message=""
      type="button"
      className="ix mact"
      disabled={!acts!.idle}
      aria-label={t("msg.edit")}
      title={acts!.idle ? t("msg.editTitle") : t("msg.busy", { name: acts!.agent.name })}
      onClick={() => {
        setDraft(it.text);
        setEditing(true);
      }}
    >
      <Pencil size={14} />
    </button>
  );
  const name = topicScope ? it.from || myName(getState().profile) : "";
  const retry = !it.superseded && acts?.lastTurn?.item === it.id;
  const actions = (it.text || retry) && (
    <>
      {topicScope && <ReplyBtn q={{ seq: it.seq, who: name, text: it.text }} />}
      {!post && edit}
      {retry && <RetryButton id={it.id} />}
      {it.text && <CopyBtn text={it.text} />}
    </>
  );
  const body = (
    <>
      {post ? (
        <Suspense fallback={content}>
          <ChannelPost target={String(it.seq)} mine={mine} topic={topic} quick={actions} more={edit}>{content}</ChannelPost>
        </Suspense>
      ) : content}
      {it.receipts && !topic?.opened && <ChannelReceipts receipts={it.receipts} />}
      {!post && <Reactions target={String(it.seq)} />}
      {!post && !showAuthor && (actions || pager) && <div className="msgacts">{actions}{pager}</div>}
    </>
  );
  if (showAuthor) {
    return (
      <div className="m-user tprow" data-seq={it.seq}>
        <MemberAvatar size={28} name={name} />
        <div className="tpbody">
          <div className="mh">
            <b>{name}</b>
            <span className="t">{hhmm(it.time)}</span>
            {inTopic && actions && <div className="msgacts">{actions}</div>}
          </div>
          {body}
        </div>
      </div>
    );
  }
  return (
    <div className="m-user" data-seq={it.seq}>
      {body}
    </div>
  );
}

export function AgentMsg({ it, agent, showModel, bare, opened, extra, fold, meeting }: { it: AgentItem; agent?: AgentView; showModel: boolean; bare?: boolean; opened?: string[]; extra?: ReactNode; fold?: boolean; meeting?: boolean }) {
  const feedCtx = useContext(FeedCtx);
  // saving a skill is the desktop's (a paired phone cannot)
  const manage = (feedCtx ? feedCtx.tier : getState().tier) === "desktop";
  const models = feedCtx ? feedCtx.models : getState().models;
  const [reading, setReading] = useState(false);
  const acts = useContext(MsgCtx);
  const feedSession = feedCtx?.session;
  const [regen, setRegen] = useState(false);
  const sm = it.model ? shortModelEffort(models, it.model) : null;
  // regenerate: the last finished turn of a one-to-one conversation
  const canRegen = !!acts && !it.superseded && acts.lastTurn?.item === it.id && acts.lastTurn.from > acts.compactedUpto;
  const saved = it.turnInput && !it.superseded && feedCtx?.receipts?.[it.turnInput];
  const hasActs = !!it.text || canRegen || !!(it.stats && it.turnInput);
  const topic = useTopicInfo(Number(it.id));
  const scope = useContext(TopicCtx);
  const post = !!scope && scope.pane === undefined && (!!it.text || !!topic);
  const answer = it.text &&
    (fold ? (
      <FoldedWords text={it.text}>
        <div className="mt">
          <Markdown text={it.text} />
        </div>
      </FoldedWords>
    ) : (
      <div className="mt">
        <Markdown text={it.text} />
      </div>
    ));
  const quick = it.text && (
    <>
      <ReplyBtn q={{ seq: Number(it.id), who: agent?.name ?? it.agent, text: it.text }} />
      <CopyBtn text={it.text} />
    </>
  );
  const canFork = !!(acts && feedCtx && feedCtx.tier !== "viewer" && Number(it.id));
  const draftSession = it.stats && it.turnEnded && !it.superseded ? feedSession : undefined;
  const hasMessageTools = canFork || !!(it.text && (feedCtx || desktop()?.readReply || mobile()));
  const tools = (hasMessageTools || draftSession) && (
    <>
      {it.text && feedCtx && <PinBtn target={Number(it.id)} />}
      {canFork && <ForkBtn seq={Number(it.id)} text={it.text} />}
      {it.text && desktop()?.readReply && <ReadReply text={it.text} />}
      {it.text && <ShareBtn text={it.text} />}
      {!post && hasMessageTools && draftSession && <hr />}
      {draftSession && <AutoDraftBtn session={draftSession} item={it.id} agent={it.agent} />}
      {draftSession && manage && <SkillDraftBtn session={draftSession} item={it.id} agent={it.agent} />}
    </>
  );
  const actions = !meeting && hasActs && (
    <div className="msgacts" role="group" aria-label={t("rx.tools")}>
      {!post && it.text && <CopyBtn text={it.text} />}
      {!post && it.text && <ReplyBtn q={{ seq: Number(it.id), who: agent?.name ?? it.agent, text: it.text }} />}
      {post && tools}
      {canRegen && (
        <button
          type="button"
          className="ix mact"
          disabled={!acts!.idle || regen}
          aria-label={t("msg.regenerate")}
          title={acts!.idle ? t("msg.regenerateTitle") : t("msg.busy", { name: acts!.agent.name })}
          onClick={async () => {
            setRegen(true);
            await acts!.resend(acts!.lastTurn!.from);
            setRegen(false);
          }}
        >
          <Regenerate size={18} strokeWidth={1.8} />
        </button>
      )}
      {it.text && speakSupported() && (
        <button
          type="button"
          className={"ix mact" + (reading ? " on" : "")}
          aria-label={reading ? t("voice.stop") : t("voice.read")}
          title={reading ? t("voice.stop") : t("voice.read")}
          onClick={() => {
            void import("../../voice")
              .then(({ speak, speaking }) => {
                setReading(!speaking(it.id));
                speak(it.id, it.text, () => setReading(false));
              })
              .catch(() => setReading(false));
          }}
        >
          {reading ? <Square size={16} strokeWidth={0} fill="currentColor" /> : <ReadAloud size={18} strokeWidth={1.8} />}
        </button>
      )}
      {!post && tools && <ReplyMenu>{tools}</ReplyMenu>}
    </div>
  );
  return (
    <Wrap bare={bare} final={!!it.stats} agent={agent} seq={it.id}>
        {!bare && <div className="mh">
          <b>{agent ? speaker(agent) : it.agent}</b>
          <span className="t">{hhmm(it.time)}</span>
          {/* the turn's last reply names its model in the footer */}
          {sm && it.model && !it.stats && (
            <span className={"via" + (showModel ? "" : " hov")} title={modelLabel(models, it.model)}>
              {sm.name}
              {sm.effort && <span className="effs">{sm.effort}</span>}
            </span>
          )}
        </div>}
        {!bare && it.thinking && (
          <div className="tl solo">
            <ThoughtRow text={it.thinking} ms={thoughtMs(it.agent, it.thinking, it.tookMs)} />
          </div>
        )}
        {it.searches.map((q, i) => (
          <div className="srvtool" key={i}>
            <SearchIcon size={13} />
            <span>{t("chat.searched", { q })}</span>
          </div>
        ))}
        {post ? (
          <Suspense fallback={answer}>
            <ChannelPost target={it.id} topic={topic} quick={quick} more={actions}>{answer}</ChannelPost>
          </Suspense>
        ) : answer}
        {it.text && <LocalPreviewCards text={it.text} opened={opened} />}
        {it.text && <DocCards text={it.text} />}
        {it.refusal && (
          <div className="refusal">
            <Info size={14} />
            <span>{t("chat.refusal", { name: agent?.name ?? it.agent })}</span>
          </div>
        )}
        {it.citations.length > 0 && (
          <div className="cites">
            <span className="small">{t("chat.sources")}</span>
            {it.citations.map((c, i) =>
              /^https?:\/\//i.test(c.url) ? (
                <a key={c.url} className="cite" href={c.url} target="_blank" rel="noreferrer noopener" title={c.url}>
                  <span className="n">{i + 1}</span>
                  <span className="site">{siteOf(c.url)}</span>
                  <span className="ct">{c.title}</span>
                </a>
              ) : (
                <span key={c.url + i} className="cite" title={c.url}>
                  <span className="n">{i + 1}</span>
                  <span className="site">{siteOf(c.url)}</span>
                  <span className="ct">{c.title}</span>
                </span>
              ),
            )}
          </div>
        )}
        {/* the answer, once the turn is over (never narration or a stream) */}
        {it.stats && it.text && <LinkCards text={it.text} exclude={it.asked} />}
        {extra}
        {!!saved && (
          <button type="button" className="linkbtn reply-receipt" onClick={() => openDesk("memory", { agent: it.agent, input: it.turnInput })}>
            <Brain size={13} aria-hidden />{t("pm.savedTurn", { n: saved })}
          </button>
        )}
        {!meeting && it.stats && <ReplyStats stats={it.stats} />}
        {!post && <Reactions target={it.id} />}
        {!post && actions}
        {it.stats && feedSession && <AutoDraftSlot session={feedSession} item={it.id} />}
        {it.stats && feedSession && <SkillDraftSlot session={feedSession} item={it.id} />}
    </Wrap>
  );
}

/** A message's frame: avatar and column, or nothing inside a turn. */
function Wrap({ bare, final, agent, seq, children }: { bare?: boolean; final?: boolean; agent?: AgentView; seq?: string; children: ReactNode }) {
  if (bare) return <div className="tans" data-seq={seq}>{children}</div>;
  return (
    <div className={"m-agent" + (final ? " final" : "")} data-seq={seq}>
      <Avatar agent={agent} size={28} />
      <div style={{ minWidth: 0 }}>{children}</div>
    </div>
  );
}

/** One agent's turn: one header, then what it did in order: its work as
 *  timeline segments (thinking, short narration and tool calls; see
 *  timeline.tsx), longer words and cards in view, and its answer; while it
 *  runs, what it thinks rolls at the end of the timeline and the text being
 *  written grows below it. */
export function TurnMsg({ it, agent }: { it: Extract<FeedItem, { k: "turn" }>; agent?: AgentView; showModel?: boolean }) {
  const feedCtx = useContext(FeedCtx);
  const models = feedCtx ? feedCtx.models : getState().models;
  const sid = useContext(SessionCtx);
  const meeting = feedCtx?.session === sid && feedCtx.meetingReplies?.has(it.id);
  const live = useStream(it.open ? sid + "|" + it.agent : "");
  const waiting = feedCtx ? feedCtx.pendingApprovalAgents.has(it.agent) : false;
  // between steps, with nothing being written yet: say it is working
  const lastPart = it.parts[it.parts.length - 1];
  const stepRunning = lastPart?.k === "steps" && lastPart.steps.some((x) => !x.result);
  const working = it.open && agent?.status === "running" && !waiting && !stepRunning && !live?.text;
  // Stream updates do not change the already recorded parts of a turn.
  const { pieces, opened, last, answer, firstMedia } = useMemo(() => turnView(it.parts, !!it.open), [it.parts, it.open]);
  const foldAfter = !it.open && firstMedia >= 0 ? firstMedia : pieces.length;
  const showResults = !it.open && !!answer;
  const dsCards = useMemo(() => showResults ? turnDataResults(it.parts) : [], [showResults, it.parts]);
  const hoistDsCards = dsCards.length > 0;
  const sm = last?.model ? shortModelEffort(models, last.model) : null;
  const lastPiece = pieces[pieces.length - 1];
  // what it is doing now, at the end of the timeline: thinking (rolling),
  // or 思考中 between steps before anything streams
  const thinkingNow = live?.thinking ?? "";
  const liveNode =
    it.open && (thinkingNow || working) ? (
      <LiveThought key="live" thinking={thinkingNow} writing={!!live?.text} agent={it.agent} label={working && agent ? detailLabel(agent.detail) : ""} />
    ) : null;
  return (
    <div className={"m-agent turn" + (answer ? " final" : "")}>
      <Avatar agent={agent} size={28} animated={!!it.open} />
      <div style={{ minWidth: 0 }}>
        <div className="mh">
          <b>{agent ? speaker(agent) : it.agent}</b>
          <span className="t">{hhmm(it.time)}</span>
          {!meeting && desktop()?.readReply && <ReadLiveReply streaming={it.open} text={it.open ? live?.text ?? "" : answer?.text ?? last?.text ?? ""} />}
          {/* while it works, which model; a finished turn names it in its footer */}
          {!meeting && sm && last?.model && !answer && (
            <span className="via" title={modelLabel(models, last.model)}>
              {sm.name}
              {sm.effort && <span className="effs">{sm.effort}</span>}
            </span>
          )}
        </div>
        {pieces.map((p, i, all) =>
          p.k === "viewed" ? (
            <ViewedFiles key={p.id} agent={it.agent} files={p.files} />
          ) : p.k === "seg" ? (
            <Segment key={p.id} items={p.items} live={!!it.open} active={!!it.open && i === all.length - 1 && !live?.text} agent={it.agent} tail={i === all.length - 1 ? liveNode : null} after={i < all.length - 1} suppressDsCard={hoistDsCards} />
          ) : // after the pictures they made, the words are a click away
          p.k === "msg" && p.narration && p.it.text && i > foldAfter ? (
            <FoldedWords key={p.it.id} text={p.it.text}>
              <div className="narr">
                <div className="mt">
                  <Markdown text={p.it.text} />
                </div>
              </div>
            </FoldedWords>
          ) : p.k === "steps" ? null : p.k === "media" ? (
            <Suspense key={p.id} fallback={null}>
              <MediaCard it={p.m} inTurn />
            </Suspense>
          ) : p.k === "preview" ? (
            <PreviewLine key={p.id} p={p.p} session={sid} />
          ) : p.k === "artifact" ? (
            <Suspense key={p.id} fallback={null}>
              <ArtifactCard a={p.a} session={sid} />
            </Suspense>
          ) : p.k === "page" ? (
            <Suspense key={p.id} fallback={null}>
              <PageCard p={p.p} session={sid} />
            </Suspense>
          ) : p.narration ? (
            p.it.text || p.it.searches.length ? (
              <div className={"narr" + (it.open ? " fresh" : "")} key={p.it.id}>
                {p.it.searches.map((q, i) => (
                  <div className="srvtool" key={i}>
                    <SearchIcon size={13} />
                    <span>{t("chat.searched", { q })}</span>
                  </div>
                ))}
                {p.it.text && (
                  <div className="mt">
                    <Markdown text={p.it.text} />
                  </div>
                )}
              </div>
            ) : null
          ) : it.greeting ? (
            <AgentMsg
              key={p.it.id}
              it={{ ...p.it, text: splitStarters(p.it.text).text }}
              meeting={meeting}
              agent={agent}
              showModel={false}
              bare
              opened={opened}
              extra={it.starters && !it.open && agent ? <Starters agent={agent} items={splitStarters(p.it.text).starters} /> : null}
            />
          ) : (
            <AgentMsg
              key={p.it.id}
              it={it.superseded ? { ...p.it, superseded: it.superseded } : p.it}
              meeting={meeting}
              agent={agent}
              showModel={false}
              bare
              opened={opened}
              fold={i > foldAfter}
              extra={
                hoistDsCards && p.it.id === answer?.id ? (
                  <Suspense fallback={null}>
                    <ChatQueryResults cards={dsCards} defaultQuestion={p.it.asked} />
                  </Suspense>
                ) : null
              }
            />
          ),
        )}
        {liveNode && lastPiece?.k !== "seg" && <div className="tl">{liveNode}</div>}
        {live?.text && (
          <div className="tans">
            <div className="mt streaming">
              <StreamMarkdown text={live.text} />
            </div>
          </div>
        )}
        {!it.open && agent && <LibrarySources parts={it.parts} agent={agent} />}
        {!meeting && !it.open && <TurnTrace parts={it.parts} stats={answer?.stats} turnStart={it.time} />}
      </div>
    </div>
  );
}

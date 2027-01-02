import { api } from "../../api/client";
import { acknowledgeComposer, emptyComposer, updatePicks, type ComposerDraft } from "../../lib/composerDraft";
import { acceptsSuggestion, ghostText } from "../../lib/suggestions";
import { ownSend } from "../../lib/ownSend";
import { channelMentionAt, channelPlan, channelSuggestion, memberHandles, mentionHandle, recipientRange } from "../../lib/channelRouting";
import { ReplyChip } from "../MsgExtras";
import { runShortcut } from "../../actions";
import { comboLabel, enterSends, keyLabel } from "../../shortcuts";
import { isComposing } from "../../ime";
import { useSuggestionActivity } from "./useSuggestionActivity";
import { Suspense, useEffect, useLayoutEffect, useMemo, useRef, useState, type CSSProperties } from "react";
import { lazyRetry } from "../../lib/chunks";
import { ArrowUp, Check, ChevronDown, ChevronRight, ChevronLeft, ClipboardList, Folder, KeyRound, Mic, Minimize2, Plus, MicOff, Square, Sparkles, Paperclip, Swords, Target, X } from "lucide-react";
import { useSSH } from "../../lib/ssh";
import { API, ArenaAPI, desktop, parseRef, refString, type AgentView, type ChannelView, type ModelRef, type SlashPick } from "../../api";
import { mayContainSecret } from "../../lib/secretFastCheck";
import type { SecretGuardItem, StoreSecretsResult } from "../../lib/secretGuard";
import { slashAt, type SlashItem, type SlashNavHandle } from "../SlashLite";
import { t, type Key } from "../../i18n";
import { getState, hasModels, loadSuggestions, newChat, openConnect, openSettings, setDraftState, settleSuggestionOf, updateComposer, setModelOverride, setReply, setState, stopAgent, toast, toastError, topicKey, useDraft, useStore } from "../../store";
import { cloudVoice, dictationSupported, primeVoice } from "../../voiceSupport";
import { addFiles, removeFiles, filesFrom, PendingChips } from "../Attachments";
import { activeModel, modeLabel, shortModelEffort, quotaWarning } from "../../format";
import { Avatar, bubbleColor, bubbleVars } from "../Avatar";
import { Popover, useMenu } from "../Popover";
import { ProviderMark } from "../ProviderMark";
import { SlotIcon, runCommand, useSlot } from "../UISlots";
import { shortPath, dirName } from "./util";
import { DirMenu, ModeIcon, QueueStack } from "./composerParts";
import { ARENA_MIN, rememberArena } from "./arenaUtil";
import { errMsg } from "../../lib/errors";

const ModelPicker = lazyRetry(() => import("../ModelPicker").then((m) => ({ default: m.ModelPicker })));
const SlashMenuPanel = lazyRetry(() => import("../SlashMenu").then((m) => ({ default: m.SlashMenuPanel })));
const PickChips = lazyRetry(() => import("../SlashMenu").then((m) => ({ default: m.PickChips })));
const RunLocation = lazyRetry(() => import("./RunLocation"));
const ContextMap = lazyRetry(() => import("../ContextMap").then((m) => ({ default: m.ContextMap })));
const ArenaBar = lazyRetry(() => import("./Arena").then((m) => ({ default: m.ArenaBar })));
const SuggestHint = lazyRetry(() => import("./SuggestHint"));
const SecretGuardDialog = lazyRetry(() => import("./SecretGuardDialog"));

/** pastes this long (bytes) become a text attachment */
const LONG_PASTE = 32 * 1024;

function pastedFile(text: string): File {
  let ext = "txt";
  let type = "text/plain";
  const head = text.trimStart()[0];
  if (head === "{" || head === "[") {
    try {
      JSON.parse(text);
      ext = "json";
      type = "application/json";
    } catch {}
  }
  const when = new Date().toLocaleString("sv").replace(/[: ]/g, (c) => (c === ":" ? "." : " "));
  return new File([text], `${t("att.pasted")} ${when}.${ext}`, { type });
}

const fmtKB = (text: string) => {
  const n = new Blob([text]).size;
  return n >= 1 << 20 ? `${(n / (1 << 20)).toFixed(1)} MB` : `${Math.round(n / 1024)} KB`;
};

// ---------------------------------------------------------------- composer

interface Mention {
  start: number;
  end?: number;
  q: string;
  fromButton?: boolean;
}

type MentionItem = { kind: "agent"; agent: AgentView } | { kind: "goal" };

/** "@xx" right before the caret (letters, digits, _ and -, like the daemon). */
function mentionAt(text: string, caret: number): Mention | null {
  const m = /(^|\s)@([\p{L}\p{N}_-]*)$/u.exec(text.slice(0, caret));
  if (!m) return null;
  return { start: caret - m[2].length - 1, q: m[2].toLowerCase() };
}

const INLINE_GOAL_RE = /^@goal(?:\s+|$)/i;
const INLINE_PLAN_RE = /^\/plan(?:\s+|$)/i;

const NO_FILES: never[] = [];
// Topic panes remount when switching threads. Keep only selection offsets
// in memory, with the same key as the text draft.
const topicSelections = new Map<string, [number, number]>();

export function Composer({
  sessionId,
  agent,
  channel,
  meeting = false,
  ctx,
  lastModel,
  stuck,
  thread,
}: {
  sessionId: string;
  agent: AgentView;
  channel?: ChannelView;
  meeting?: boolean;
  ctx?: { tokens: number; window: number; model?: ModelRef };
  lastModel?: ModelRef;
  /** the model this conversation fell over to, kept until a new task */
  stuck?: ModelRef;
  /** a channel topic's composer (话题): its root, and who a message without @ goes to */
  thread?: { root: number; agents: string[]; heading: string };
}) {
  // a topic's composer keeps its own draft, quote and options
  const key = thread ? topicKey(sessionId, thread.root) : sessionId;
  const agents = useStore((s) => s.agents);
  const noModels = useStore((s) => hasModels(s) === false);
  const [mention, setMention] = useState<Mention | null>(null);
  const [typedEnd, setTypedEnd] = useState<number>();
  const [msel, setMsel] = useState(0);
  const mentionRef = useRef<HTMLDivElement>(null);
  // the / menu (one-to-one conversations): its query, the row chosen, and
  // the skills / tool families picked for the next message
  const [slash, setSlash] = useState<string | null>(null);
  const slashNav = useRef<SlashNavHandle>(null);
  const options = useStore((s) => s.composers[key] ?? emptyComposer);
  const { picks, args, sending } = options;
  const [missing, setMissing] = useState<string | null>(null);
  const remote = useSSH(sessionId);
  const arena = !remote && Array.isArray(options.mode) ? options.mode : null;
  const goalMode = !remote && options.mode === "goal";
  const planMode = options.mode === "plan";
  const setDraftMode = (mode: ComposerDraft["mode"]) => updateComposer(key, (o) => ({ ...o, mode }));
  const setSending = (value: boolean) => updateComposer(key, (o) => ({ ...o, sending: value }));
  const setPicks = (change: (list: SlashPick[]) => SlashPick[], defs?: SlashItem["args"]) =>
    updateComposer(key, (o) => updatePicks(o, change(o.picks), defs));
  // Secret paste/send guard: pauses sending when high-confidence plaintext
  // secrets are detected so the user can store them in Vault and send safe
  // vault:crewbase/<name> references instead.
  const keyRef = useRef(key);
  keyRef.current = key;
  const guardReqRef = useRef(0);
  const [secretGuard, setSecretGuard] = useState<{
    key: string;
    mode: "send" | "replace";
    steer: boolean;
    sourceText: string;
    partialText?: string;
    items: SecretGuardItem[];
    existingNames: Set<string>;
    canStore: boolean;
    unavailableReason?: string;
    busy: boolean;
    error?: string;
  } | null>(null);
  const [pasteSecrets, setPasteSecrets] = useState(0);
  const [checkingSecrets, setCheckingSecrets] = useState(false);
  const draft = useDraft(key);
  const override = useStore((s) => s.overrides[agent.id] ?? null);
  const hostConfirm = useStore((s) => s.hostConfirm === agent.id);
  const models = useStore((s) => s.models);
  const composerActions = useSlot("composer.action");
  const manage = useStore((s) => s.tier === "desktop");
  const plain = !channel && agent.kind === "chat" && !agent.localAgent;
  const projectPath = agent.projectRoot || agent.sharedWorkspace || "";
  const folderBadge = dirName(projectPath || agent.workspace, !!projectPath) + (agent.worktreeBranch ? ` (${agent.worktreeBranch.replace(/^crew\//, "")})` : "");
  const viewer = useStore((s) => s.tier === "viewer");
  const bubbles = useStore((s) => s.bubbles);
  const [hostBusy, setHostBusy] = useState(false);
  const pending = useStore((s) => s.attach[sessionId]) ?? NO_FILES;
  const fileIn = useRef<HTMLInputElement>(null);
  const ta = useRef<HTMLTextAreaElement>(null);
  const isThread = !!thread;
  useLayoutEffect(() => {
    const el = ta.current;
    if (!el || !isThread) return;
    const end = el.value.length;
    const [start, stop] = topicSelections.get(key) ?? [end, end];
    topicSelections.delete(key);
    el.setSelectionRange(start, stop);
    return () => {
      if (!el.value) return;
      if (topicSelections.size >= 100) topicSelections.delete(topicSelections.keys().next().value!);
      topicSelections.set(key, [el.selectionStart, el.selectionEnd]);
    };
  }, [key, isThread]);
  const permM = useMenu();
  // the environment panel's folder page
  const [envDir, setEnvDir] = useState(false);
  const modelM = useMenu();
  const ctxM = useMenu();
  // 预测下一句: the daemon's guess at the next message (lib/suggestions)
  const held = useStore((s) => s.suggestions[key]);
  const suggestOn = useStore((s) => s.profile.promptSuggestions !== false);
  const [composing, setComposing] = useState(false);
  // A short typing lease for private reports. Never transmit draft content.
  const lastPulse = useRef(0);
  useEffect(() => {
    if (!manage || !agent.primary || !draft || sessionId !== agent.session || document.hidden || Date.now() - lastPulse.current < 2500) return;
    lastPulse.current = Date.now();
    void api("POST", "/api/primary", { action: "composing", session: sessionId }).catch(() => {});
  }, [agent.primary, agent.session, draft, manage, sessionId]);
  useSuggestionActivity(sessionId, thread?.root ?? 0, suggestOn && !viewer, !draft && !composing && !pending.length);
  useEffect(() => {
    if (suggestOn) void loadSuggestions(sessionId);
  }, [sessionId, suggestOn]);

  useEffect(() => {
    ta.current?.focus();
    guardReqRef.current++;
    setCheckingSecrets(false);
    setSlash(null);
    setMention(null);
    setSecretGuard(null);
    setPasteSecrets(0);
  }, [key]);

  useEffect(() => {
    const focus = (event: Event) => {
      if ((event as CustomEvent<string>).detail !== key) return;
      guardReqRef.current++;
      setCheckingSecrets(false);
      setSlash(null);
      setMention(null);
      setSecretGuard(null);
      setPasteSecrets(0);
      setTypedEnd(undefined);
      ta.current?.focus();
      requestAnimationFrame(() => {
        const el = ta.current;
        if (el && document.activeElement === el) el.setSelectionRange(el.value.length, el.value.length);
      });
    };
    window.addEventListener("crewbase:draft-inserted", focus);
    return () => window.removeEventListener("crewbase:draft-inserted", focus);
  }, [key]);

  // Bidirectional context from the native Built-in Side Browser ("引用到对话"):
  // inserts structured URL + selection + console/network errors into the draft
  // and attaches the captured PNG screenshot!
  useEffect(() => {
    const dt = desktop();
    if (!dt?.onBrowserContext || thread) return;
    return dt.onBrowserContext((bctx) => {
      const parts: string[] = [];
      // plain text in the person's message (nothing parses it back): in their language
      if (bctx.title || bctx.url) parts.push(t("brs.ctxPage", { page: `${bctx.title ? `${bctx.title} — ` : ""}${bctx.url}` }));
      if (bctx.selection) parts.push(`${t("brs.ctxSelection")}\n> ${bctx.selection.replace(/\n/g, "\n> ")}`);
      if (bctx.errors && bctx.errors.length > 0) parts.push(`${t("brs.ctxErrors")}\n${bctx.errors.map((e) => "- " + e).join("\n")}`);
      const block = parts.join("\n\n");
      if (block) {
        const cur = getState().drafts[key] ?? "";
        setDraftState(key, cur ? `${cur}\n\n${block}\n` : `${block}\n\n`);
      }
      if (bctx.screenshot && !channel) {
        try {
          const bin = atob(bctx.screenshot);
          const arr = new Uint8Array(bin.length);
          for (let i = 0; i < bin.length; i++) arr[i] = bin.charCodeAt(i);
          const f = new File([arr], `browser-context-${Date.now()}.png`, { type: "image/png" });
          addFiles(sessionId, agent.id, [f]);
        } catch {
          /* ignore screenshot decode issue */
        }
      }
      toast(t("brs.contextAdded"));
      ta.current?.focus();
    });
  }, [sessionId, key, agent.id, channel, thread]);

  const setDraft = (v: string) => {
    guardReqRef.current++;
    setCheckingSecrets(false);
    setSecretGuard(null);
    if (pasteSecrets > 0) {
      if (!v || !mayContainSecret(v)) {
        setPasteSecrets(0);
      } else {
        const targetKey = key;
        void import("../../lib/secretDetect")
          .then(({ detectSecrets }) => {
            if (keyRef.current === targetKey && getState().drafts[targetKey] === v) {
              setPasteSecrets(detectSecrets(v).length);
            }
          })
          .catch(() => {});
      }
    }
    setTypedEnd(undefined);
    setDraftState(key, v);
  };
  const overrideRef = override && !channel ? parseRef(override) : null;
  const handles = useMemo(() => memberHandles(channel?.members.map((id) => agents[id] ?? { id, name: id }) ?? []), [channel, agents]);
  const quote = useStore((s) => s.replyTo[key]);
  const quotedEvent = useStore((s) => channel && quote ? s.events[sessionId]?.find((e) => e.seq === quote.seq) : undefined);
  const waitingForQuote = channel && quote && !quotedEvent;
  const author = quotedEvent?.type === "message/assistant" ? quotedEvent.agent : undefined;
  const replyAuthor = author && channel?.members.includes(author) ? author : undefined;
  const topicAgents = thread?.agents;
  const plan = useMemo(() => channel && channelPlan(draft.trim(), handles, channel.owner, replyAuthor, topicAgents), [channel, draft, handles, replyAuthor, topicAgents]);
  // The recipient button may replace one leading @. Never rewrite mentions
  // embedded in the body or silently discard multiple recipients.
  const leading = plan ? recipientRange(draft, typedEnd, handles) : undefined;
  const unmatched = plan?.fallback && plan.unknown.length
    ? leading ? draft.slice(0, leading).trim() : "@" + plan.unknown[0]
    : plan?.fallback && leading && draft.slice(0, leading).trim() === "@" ? "@" : "";
  const candidate = unmatched ? handles.get(unmatched.slice(1).toLowerCase()) : undefined;
  // Skills and model controls concern the first assignee only.
  const target = (plan?.targets[0] && agents[plan.targets[0]]) || agent;
  const recipientNames = (ids: string[]) => ids.map((id) => {
    const a = agents[id];
    if (!a) return id;
    return handles.get(a.name.toLowerCase()) === id ? a.name : a.name + " (@" + id + ")";
  }).join(" · ");
  // the handle still being typed (the picker is open for it) is no mistake yet
  const unknown = plan ? plan.unknown.filter((h) => !mention || h.toLowerCase() !== mention.q.toLowerCase()) : [];
  // Count the entire topic queue, including a pending handover. In the
  // main feed, ordinary posts already have visible delivery receipts.
  const waiting = channel?.members.flatMap((id) => {
    const a = agents[id];
    const n = a?.queue.filter((q) => q.session === sessionId && (q.thread ?? 0) === (thread?.root ?? 0) && (!!thread || !q.logged) && !q.resumed).length;
    if (!n) return [];
    return [t(a.paused ? "ch.waitPaused" : "ch.waitQueued", { name: recipientNames([id]), n })];
  });
  // after a failover the conversation stays on the model it switched to
  // (while that one holds), as the router does
  const kept = target === agent && stuck ? stuck : null;
  const shown = overrideRef ?? kept ?? activeModel(models, target) ?? (target === agent ? lastModel : undefined) ?? null;
  const compactAt = agent.compactAt || 80;
  const pct = ctx && ctx.window > 0 ? Math.min(100, Math.round((ctx.tokens / ctx.window) * 100)) : null;

  const archived = channel?.state === "archived";
  const placeholder = archived ? t("ch.archivedPh")
    : goalMode ? t("goal.composerPh")
    : planMode ? t("plan.composerPh")
    : arena ? t("arena.ph", { n: arena.length })
    : thread ? t("topic.ph")
    : channel ? t("chat.placeholderChannel", { name: channel.title || channel.id })
    : meeting ? t("primary.reply")
    : plain ? t("chat.chatPh")
    : t("chat.placeholder", { name: agent.name });

  const agentBusy = !channel && (agent.status === "running" || agent.status === "waiting");
  const busy = agentBusy && (!agent.statusSession || agent.statusSession === sessionId);
  const guess = ghostText(held, {
    enabled: suggestOn && !quote,
    draft,
    picker: slash !== null || mention !== null,
    composing,
    busy,
    sending,
    special: !!arena || goalMode || planMode || archived || !!secretGuard,
    extras: picks.length > 0 || pending.length > 0,
  });
  const ghost = plan && guess ? channelSuggestion(guess, held?.agent ? agents[held.agent] : undefined, handles, plan.targets) : guess;
  /** Tab or →: the guess goes into the box, to edit or send (never sent as is) */
  const acceptGhost = () => {
    if (!ghost) return;
    settleSuggestionOf(key);
    setDraft(ghost);
    caretAfter.current = ghost.length;
  };
  const shownPlaceholder = ghost || placeholder;

  // Older webviews need manual sizing. CSS caps both paths at eight lines.
  useLayoutEffect(() => {
    const el = ta.current;
    if (!el || CSS.supports("field-sizing", "content")) return;
    el.style.height = "auto";
    el.style.height = el.scrollHeight + "px";
  }, [draft, shownPlaceholder]);

  const canGoal = !remote && !channel && !plain && manage && !archived;

  const mentionItems: MentionItem[] = useMemo(() => {
    if (!mention) return [];
    if (channel) {
      return channel.members
        .map((id) => agents[id])
        .filter((a): a is AgentView => !!a && (!mention.q || a.name.toLowerCase().startsWith(mention.q) || a.id.toLowerCase().startsWith(mention.q)))
        .map((agent) => ({ kind: "agent" as const, agent }));
    }
    if (canGoal && (!mention.q || "goal".startsWith(mention.q) || "目标".startsWith(mention.q))) {
      return [{ kind: "goal" as const }];
    }
    return [];
  }, [channel, canGoal, mention, agents]);

  useEffect(() => {
    mentionRef.current?.querySelector<HTMLElement>('[aria-selected="true"]')?.scrollIntoView({ block: "nearest" });
  }, [msel, mentionItems]);

  const pickMention = (item: MentionItem) => {
    const el = ta.current;
    if (!el || !mention) return;
    const caret = el.selectionStart ?? draft.length;
    if (item.kind === "goal") {
      const before = draft.slice(0, mention.start);
      const after = draft.slice(caret).replace(/^\s+/, "");
      const next = before && after && !/\s$/.test(before) ? before + " " + after : before + after;
      setDraft(next);
      setMention(null);
      setDraftMode("goal");
      caretAfter.current = before.length;
      return;
    }
    const a = item.agent;
    const handle = mentionHandle(a, handles);
    const next = draft.slice(0, mention.start) + "@" + handle + " " + draft.slice(mention.end ?? caret);
    setDraft(next);
    setMention(null);
    if (next === draft) {
      el.focus();
      return;
    }
    // placed when the new text is rendered, before any further keystroke:
    // a caret set a frame later moved behind letters typed in between
    caretAfter.current = mention.fromButton && caret > (mention.end ?? 0) ? caret + next.length - draft.length : mention.start + handle.length + 2;
  };
  const caretAfter = useRef<number | null>(null);
  useLayoutEffect(() => {
    const el = ta.current;
    const pos = caretAfter.current;
    if (!el || pos === null) return;
    caretAfter.current = null;
    el.focus();
    el.setSelectionRange(pos, pos);
  }, [draft]);

  // dictation appends to the draft; interim words show live and are
  // replaced by the final transcript
  const [listening, setListening] = useState(false);
  const stopRec = useRef<null | (() => void)>(null);
  const baseDraft = useRef("");
  const toggleDictation = () => {
    if (listening) {
      stopRec.current?.();
      return;
    }
    if (!dictationSupported()) {
      toast(t("voice.unsupported"));
      return;
    }
    baseDraft.current = draft && !/\s$/.test(draft) ? draft + " " : draft;
    setListening(true);
    let aborted = false;
    stopRec.current = () => {
      aborted = true;
      setListening(false);
      stopRec.current = null;
    };
    void import("../../voice")
      .then(({ dictate }) => {
        if (aborted) return;
        stopRec.current = dictate(
          (fin, interim) => setDraft(baseDraft.current + fin + interim),
          (error) => {
            setListening(false);
            stopRec.current = null;
            if (error === "denied") toast(t("voice.denied"));
            else if (error && error !== "silence" && error !== "aborted") toast(t("voice.failed", { error }));
            ta.current?.focus();
          },
        );
      })
      .catch((e) => {
        if (aborted) return;
        setListening(false);
        stopRec.current = null;
        toastError(e);
      });
  };
  useEffect(() => {
    void primeVoice();
  }, []);
  useEffect(() => {
    return () => {
      stopRec.current?.();
      stopRec.current = null;
      setListening(false);
    };
  }, [key]);

  const sendKey = comboLabel(enterSends() ? "enter" : "mod+enter");
  const blocked = waitingForQuote ? t("ch.waitQuote") : !arena && unmatched
    ? candidate ? t("ch.confirmMember", { handle: unmatched }) : unmatched === "@" ? t("ch.mention") : t("ch.chooseMember", { handle: unmatched })
    : pending.some((f) => f.state === "err") ? t("att.resolve") : pending.some((f) => f.state === "up") ? t("att.waitUpload") : "";
  const canSend = !blocked && (arena ? !!draft.trim() && arena.length >= ARENA_MIN : !plan?.ambiguous && (!!draft.trim() || picks.length > 0 || pending.some((f) => f.state === "ok")));
  const openArena = () => {
    void import("./Arena").then((m) => {
      if (ta.current && (getState().composers[key] ?? emptyComposer) === options) setDraftMode(m.defaultArena(models, shown, channel, agents));
    });
    setTimeout(() => ta.current?.focus(), 0);
  };
  const toggleGoalMode = () => {
    setDraftMode(goalMode ? null : "goal");
    setTimeout(() => ta.current?.focus(), 0);
  };
  const togglePlanMode = () => {
    setDraftMode(planMode ? null : "plan");
    setTimeout(() => ta.current?.focus(), 0);
  };

  const attach = (files: File[]) => {
    if (!files.length) return;
    if (channel) {
      toast(t("att.channel"));
      return;
    }
    return addFiles(sessionId, agent.id, files);
  };

  const openSecretGuard = async (sourceText: string, mode: "send" | "replace", steer: boolean): Promise<boolean> => {
    const reqId = ++guardReqRef.current;
    const targetKey = key;
    if (!mayContainSecret(sourceText)) {
      setPasteSecrets(0);
      return false;
    }
    const isStale = () =>
      guardReqRef.current !== reqId || keyRef.current !== targetKey || getState().drafts[targetKey] !== sourceText;
    setCheckingSecrets(true);
    try {
      const { detectSecrets } = await import("../../lib/secretDetect");
      if (isStale()) return true;
      const detected = detectSecrets(sourceText);
      if (detected.length === 0) {
        setPasteSecrets(0);
        return false;
      }
      let canStore = manage;
      let existingIds: string[] = [];
      let unavailableReason: string | undefined;
      if (manage) {
        try {
          const r = await API.vault();
          existingIds = (r.items ?? []).map((it) => it.id);
        } catch (e) {
          canStore = false;
          unavailableReason = errMsg(e);
        }
      }
      if (isStale()) return true;
      const { prepareSecretGuardItems } = await import("../../lib/secretGuard");
      if (isStale()) return true;
      const { items, existingNames } = prepareSecretGuardItems(sourceText, existingIds, canStore);
      if (items.length === 0) {
        setPasteSecrets(0);
        return false;
      }
      setPasteSecrets(0);
      setSecretGuard({
        key: targetKey,
        mode,
        steer,
        sourceText,
        items,
        existingNames,
        canStore,
        unavailableReason,
        busy: false,
      });
      return true;
    } catch (e) {
      if (!isStale()) toastError(e);
      return true;
    } finally {
      if (guardReqRef.current === reqId) setCheckingSecrets(false);
    }
  };

  /** While the agent works a message waits for the turn to end (排队);
   *  steer: it joins the running turn at its next step instead (插话). */
  const send = async (steer = false, opts?: { overrideText?: string; baseDraft?: string; bypassSecretCheck?: boolean }) => {
    if (blocked) {
      toast(blocked);
      return;
    }
    if (secretGuard && !opts?.bypassSecretCheck) return;
    const queue = !steer;
    const rawText = opts?.overrideText ?? draft;
    const expectedDraft = opts?.baseDraft ?? draft;
    const text = rawText.trim();
    const ready = pending.filter((f) => f.state === "ok" && f.att);
    const reply = getState().replyTo[key];
    const acknowledge = () => {
      const state = getState();
      const cur = state.drafts[key] ?? "";
      if (cur === expectedDraft) {
        setDraft("");
        setMention(null);
        setSlash(null);
      } else if (expectedDraft && cur.startsWith(expectedDraft)) {
        // typed on while it was sending: keep only what came after
        setDraft(cur.slice(expectedDraft.length).replace(/^\s+/, ""));
      }
      if (reply && state.replyTo[key] === reply) setReply(key, null);
      removeFiles(sessionId, ready.map((file) => file.id));
      updateComposer(key, (current) => acknowledgeComposer(current, options));
    };
    const finish = () => {
      setSending(false);
      if (document.activeElement === document.body && !document.querySelector('[aria-modal="true"]')) ta.current?.focus();
    };
    if (arena) {
      // the same task to each picked model, side by side
      if (!text || sending || archived) return;
      if (arena.length < ARENA_MIN) {
        toast(t("arena.needMin", { n: ARENA_MIN }));
        return;
      }
      if (ready.length || picks.length) {
        toast(t("arena.noExtras"));
        return;
      }
      if (!opts?.bypassSecretCheck && (await openSecretGuard(rawText, "send", steer))) return;
      setSending(true);
      try {
        await ArenaAPI.start(sessionId, { text, models: arena, agent: channel ? undefined : agent.id });
        rememberArena(arena);
        acknowledge();
      } catch (e) {
        toast(t("arena.startFailed", { error: errMsg(e) }), "error");
      } finally {
        finish();
      }
      return;
    }
    if ((!text && !ready.length && !picks.length) || sending || archived) return;
    if (plan?.ambiguous) {
      toast(t("ch.ambiguous", { handle: plan.ambiguous }), "error");
      return;
    }
    if (!opts?.bypassSecretCheck && text && (await openSecretGuard(rawText, "send", steer))) return;
    for (const p of picks) {
      const need = p.kind === "prompt" ? (args[p.name] ?? []).find((a) => a.required && !p.args?.[a.name]?.trim()) : undefined;
      if (need) {
        setMissing(p.name + "/" + need.name);
        toast(t("slash.needArg", { arg: need.name, name: p.name.slice(p.name.indexOf("/") + 1) }));
        return;
      }
    }
    setMissing(null);
    const inlineGoal = canGoal && !goalMode && !planMode && INLINE_GOAL_RE.test(text);
    const asGoal = canGoal && (goalMode || inlineGoal);
    const canPlan = !channel && !plain;
    const inlinePlan = canPlan && !asGoal && !planMode && INLINE_PLAN_RE.test(text);
    const asPlan = canPlan && !asGoal && (planMode || inlinePlan);
    const sendText = inlineGoal
      ? text.replace(INLINE_GOAL_RE, "").trim()
      : inlinePlan
        ? text.replace(INLINE_PLAN_RE, "").trim()
        : text;
    if (asGoal && !sendText) {
      if (inlineGoal) {
        setDraftMode("goal");
        setDraft("");
        setMention(null);
        ta.current?.focus();
      } else {
        toast(t("goal.errObjective"));
      }
      return;
    }
    if (asPlan && !sendText) {
      if (inlinePlan) {
        setDraftMode("plan");
        setDraft("");
        setSlash(null);
        ta.current?.focus();
      } else {
        toast(t("plan.errEmpty"));
      }
      return;
    }
    setSending(true);
    ownSend(key);
    if (channel) {
      try {
        // Validate the preview even when an unmentioned topic changes hands.
        const expected = plan?.targets;
        const r = await API.postChannel(sessionId, text, reply, picks.length ? picks : undefined, expected, thread?.root);
        acknowledge();
        // The channel shows successful deliveries inline. A toast here
        // would cover the next approval card after a fast handoff.
        if (r.failed?.length) {
          const sent = recipientNames(r.agents ?? [r.agent]);
          toast(t("ch.partial", { sent, failed: recipientNames(r.failed) }), "error");
        }
      } catch (e) {
        const error = errMsg(e);
        toast(error.startsWith("channel recipients changed") ? t("ch.changed") : t("chat.sendFailed", { error }), "error");
      } finally {
        finish();
      }
      return;
    }
    try {
      const wasBusy = agent.status === "running" || agent.queue.length > 0;
      if (asGoal) {
        await API.setGoal(sessionId, {
          objective: sendText,
          agent: agent.id,
          authorize: true,
          kickoff: false,
        });
      }
      const effectivePicks: SlashPick[] = asPlan && !picks.some((p) => p.kind === "plan") ? [...picks, { kind: "plan", name: "plan" }] : picks;
      await API.send(agent.id, {
        text: sendText,
        queue: queue && agentBusy ? true : undefined,
        model: override ?? undefined,
        remote: remote?.id,
        session: !remote && sessionId === agent.session ? undefined : sessionId,
        attachments: ready.length ? ready.map((f) => ({ path: f.att!.path, name: f.att!.name })) : undefined,
        reply,
        use: effectivePicks.length ? effectivePicks : undefined,
      });
      acknowledge();
      if (asGoal) {
        toast(t("goal.startedToast"));
      } else if (wasBusy && busy && !queue) {
        // a queued message shows above the composer; say only what is not seen there
        toast(t("steer.sent", { name: agent.name }));
      }
    } catch (e) {
      toast(t("chat.sendFailed", { error: errMsg(e) }), "error");
    } finally {
      finish();
    }
  };

  const setMode = async (m: string) => {
    permM.close();
    if (m === "host") {
      setState({ hostConfirm: agent.id });
      return;
    }
    try {
      await API.patchAgent(agent.id, { mode: m });
      toast(t("comp.modeSet", { name: agent.name, mode: modeLabel(m) }));
    } catch (e) {
      toastError(e);
    }
  };

  const cancelSecretGuard = () => {
    if (!secretGuard || secretGuard.busy) return;
    guardReqRef.current++;
    if (
      secretGuard.key === keyRef.current &&
      secretGuard.partialText &&
      getState().drafts[secretGuard.key] === secretGuard.sourceText
    ) {
      setDraftState(secretGuard.key, secretGuard.partialText);
    }
    setSecretGuard(null);
    requestAnimationFrame(() => ta.current?.focus());
  };

  const storeSecretsAndSend = async () => {
    if (!secretGuard || secretGuard.busy || secretGuard.key !== keyRef.current) return;
    const guard = secretGuard;
    const reqId = ++guardReqRef.current;
    setSecretGuard((g) => (g && g.key === guard.key ? { ...g, busy: true, error: undefined } : g));
    let res: StoreSecretsResult;
    try {
      const { storeAndReplaceSecrets } = await import("../../lib/secretGuard");
      res = await storeAndReplaceSecrets(
        guard.sourceText,
        guard.items,
        { addSecret: API.addSecret, replaceSecret: API.replaceSecret },
        { overwriteAllowed: guard.existingNames, formatError: errMsg },
      );
    } catch (e) {
      if (guardReqRef.current !== reqId || keyRef.current !== guard.key) return;
      const message = t("sec.guardStoreFailed", { error: errMsg(e) });
      toast(message, "error");
      setSecretGuard((g) => (g && g.key === guard.key ? { ...g, busy: false, error: message } : g));
      return;
    }
    if (guardReqRef.current !== reqId || keyRef.current !== guard.key) return;
    if (!res.ok) {
      const message = t("sec.guardStoreFailed", { error: res.error ?? "" });
      toast(message, "error");
      setSecretGuard((g) =>
        g && g.key === guard.key
          ? { ...g, busy: false, items: res.items, partialText: res.text, error: message }
          : g,
      );
      return;
    }
    const sanitized = res.text;
    const totalStored = res.items.filter((it) => it.checked && it.saved).length;
    setSecretGuard(null);
    setPasteSecrets(0);
    if (getState().drafts[guard.key] !== guard.sourceText) return;
    setDraftState(guard.key, sanitized);
    if (guard.mode === "replace") {
      toast(t("sec.guardReplacedToast", { n: totalStored }));
      requestAnimationFrame(() => ta.current?.focus());
      return;
    }
    toast(t("sec.guardSavedToast", { n: totalStored }));
    await send(guard.steer, { overrideText: sanitized, baseDraft: sanitized, bypassSecretCheck: true });
  };

  const confirmHost = async () => {
    if (hostBusy) return;
    setHostBusy(true);
    try {
      await API.patchAgent(agent.id, { mode: "host" });
      toast(t("comp.hostEnabled", { name: agent.name }));
      setState({ hostConfirm: null });
    } catch (e) {
      toastError(e);
    } finally {
      setHostBusy(false);
    }
  };

  // The pick becomes the first model of the agent the message is for (kept
  // by the daemon: the panel, other devices and a reload agree; the rest of
  // its order stays as fallbacks). 按模型顺序 clears a one-to-one override.
  const setOverride = (r: ModelRef | null) => {
    if (!r) {
      setModelOverride(agent.id, null);
      const confirmAuto = () => toast(t("chat.modelChosen", { agent: target.name, to: t("comp.modelAuto") }));
      if (target.localAgent) {
        void API.patchAgent(target.id, { localAgent: "", session: sessionId })
          .then((u) => {
            setState((s) => ({ agents: { ...s.agents, [u.id]: u } }));
            confirmAuto();
          })
          .catch((e: unknown) => toastError(e));
      } else if (overrideRef) confirmAuto();
      return;
    }
    if (!channel) setModelOverride(agent.id, null);
    if (r.provider === "local") {
      void API.patchAgent(target.id, { localAgent: r.model, session: sessionId })
        .then((u) => {
          setState((s) => ({ agents: { ...s.agents, [u.id]: u } }));
          toast(t("comp.localAgentSet", { name: target.name, model: shortModelEffort(models, r).name }));
        })
        .catch((e: unknown) => toastError(e));
      return;
    }
    const rest = (target.models ?? []).filter((m) => !(m.provider === r.provider && m.model === r.model));
    void API.patchAgent(target.id, { localAgent: "", modelRefs: [refString(r), ...rest.map((m) => refString(m))], session: sessionId })
      .then((u) => {
        setState((s) => ({ agents: { ...s.agents, [u.id]: u } }));
        const { name, effort } = shortModelEffort(models, r);
        toast(t("chat.modelChosen", { agent: target.name, to: effort ? `${name} · ${effort}` : name }));
      })
      .catch((e: unknown) => toastError(e));
  };

  const mode = agent.effectiveMode || agent.mode || "sandbox";
  // Keep non-default authority and remote targets visible. Explicit
  // /mode and /model commands still have a trigger to anchor their menus.
  const simple = meeting && !remote && mode === "sandbox" && !projectPath && !planMode && !goalMode && !arena;

  // ---- the / menu
  const slashOpen = slash !== null && !archived;
  const commands: SlashItem[] = slashOpen
    ? [
        { key: "cmd:new", kind: "cmd", name: "new", desc: t("slash.cmd.new"), icon: <Plus size={14} />, run: () => void newChat() },
        { key: "cmd:model", kind: "cmd", name: "model", desc: t("slash.cmd.model"), icon: <Sparkles size={14} />, run: () => setTimeout(() => modelM.setOpen(true), 0) },
        ...(canGoal ? [{ key: "cmd:goal", kind: "cmd" as const, name: "goal", desc: t("slash.cmd.goal"), icon: <Target size={14} />, run: toggleGoalMode }] : []),
        ...(!channel && !plain ? [{ key: "cmd:plan", kind: "cmd" as const, name: "plan", desc: t("slash.cmd.plan"), icon: <ClipboardList size={14} />, run: togglePlanMode }] : []),
        ...(remote || arena || thread ? [] : [{ key: "cmd:arena", kind: "cmd" as const, name: "arena", desc: t("slash.cmd.arena"), icon: <Swords size={14} />, run: openArena }]),
        ...(!plain && !channel && manage ? [{ key: "cmd:mode", kind: "cmd" as const, name: "mode", desc: t("slash.cmd.mode"), icon: <ModeIcon mode={mode} size={14} />, run: () => setTimeout(() => permM.setOpen(true), 0) }] : []),
        ...(channel ? [] : [{ key: "cmd:attach", kind: "cmd" as const, name: "attach", desc: t("slash.cmd.attach"), icon: <Paperclip size={14} />, run: () => fileIn.current?.click() }]),
        ...(!channel && ctx && ctx.tokens > 0 ? [{ key: "cmd:compact", kind: "cmd" as const, name: "compact", desc: t("slash.cmd.compact"), icon: <Minimize2 size={14} />, run: () => void API.compact(agent.id, sessionId).then(() => toast(t("ctx.compacted", { name: agent.name })), (e) => toastError(e)) }] : []),
        ...(busy ? [{ key: "cmd:stop", kind: "cmd" as const, name: "stop", desc: t("slash.cmd.stop"), icon: <Square size={14} />, run: () => void stopAgent(agent) }] : []),
        ...composerActions.map((c) => ({ key: "slot:" + c.key, kind: "cmd" as const, name: c.key.replace(/^.*[/:]/, ""), desc: c.desc || c.title, icon: <SlotIcon name={c.icon} />, run: () => void runCommand(c, sessionId) })),
      ]
    : [];
  const pickSlash = (it: SlashItem, p: SlashPick | null) => {
    const el = ta.current;
    const caret = el?.selectionStart ?? draft.length;
    // the "/query" goes; what follows it stays
    const rest = draft.slice(caret).replace(/^\s+/, "");
    setDraft(rest);
    setSlash(null);
    caretAfter.current = 0;
    if (it.kind === "cmd") it.run?.();
    else {
      if (!p) return;
      setPicks((l) => (l.some((x) => x.kind === p.kind && x.name === p.name) ? l : [...l, p]), it.args);
      // a template with arguments: its first field
      if (it.args?.length) setTimeout(() => document.querySelector<HTMLInputElement>(".pickchip.withargs:last-child .pkarg input")?.focus(), 30);
    }
  };

  if (viewer)
    return (
      <div className="cwrap">
        <p className="tiernote viewnote">{t("team.viewerComposer")}</p>
      </div>
    );
  return (
    <div className="cwrap" data-bubbles={bubbles} style={bubbleVars(bubbles, bubbleColor(agent, channel)) as CSSProperties | undefined}>
      {hostConfirm && !thread && (
        <div className="confirmbar">
          <p>
            <b>{t("comp.hostConfirm", { name: agent.name })}</b> {t("comp.hostConfirmDesc")}
          </p>
          <button className="btn" type="button" disabled={hostBusy} onClick={() => setState({ hostConfirm: null })}>
            {t("comp.hostKeep")}
          </button>
          <button className="btn dng" type="button" disabled={hostBusy} onClick={() => void confirmHost()}>
            {t("comp.hostOk")}
          </button>
        </div>
      )}
      {secretGuard && (
        <Suspense fallback={null}>
          <SecretGuardDialog
            items={secretGuard.items}
            existingNames={secretGuard.existingNames}
            canStore={secretGuard.canStore}
            unavailableReason={secretGuard.unavailableReason}
            mode={secretGuard.mode}
            busy={secretGuard.busy}
            error={secretGuard.error}
            onChangeItems={(updater) => setSecretGuard((g) => (g ? { ...g, items: updater(g.items), error: undefined } : null))}
            onStore={() => void storeSecretsAndSend()}
            onSendRaw={() => {
              if (!secretGuard || secretGuard.busy || secretGuard.key !== keyRef.current) return;
              const { key: guardKey, steer, sourceText, partialText } = secretGuard;
              guardReqRef.current++;
              const toSend = partialText ?? sourceText;
              setSecretGuard(null);
              setPasteSecrets(0);
              if (getState().drafts[guardKey] !== sourceText) return;
              if (partialText) setDraftState(guardKey, partialText);
              void send(steer, { overrideText: toSend, baseDraft: partialText ?? sourceText, bypassSecretCheck: true });
            }}
            onCancel={cancelSecretGuard}
          />
        </Suspense>
      )}
      {noModels && !archived && !thread && (
        <div className="confirmbar nomodel">
          <p>
            <b>{t("conn.none")}</b> {t("conn.noneDesc")}
          </p>
          <button className="btn pri" type="button" onClick={openConnect}>
            {t("conn.connect")}
          </button>
        </div>
      )}
      {waiting && waiting.length > 0 && <div className="channel-plan" role="status">{waiting.join(" · ")}</div>}
      {!channel && <QueueStack agent={agent} session={sessionId} busy={busy} />}
      <form
        className={"composer" + (goalMode ? " goal-on" : "") + (planMode ? " plan-on" : "")}
        data-key={key}
        onSubmit={(e) => {
          e.preventDefault();
          void send();
        }}
      >
        {thread && !quote && <div className="tp-destination" title={thread.heading}>{t("topic.replyHere", { name: thread.heading })}</div>}
        <ReplyChip session={sessionId} draftKey={key} topic={thread?.root} channel={!!channel} />
        <PendingChips session={sessionId} files={pending} />
        {picks.length > 0 && (
          <Suspense fallback={null}>
            <PickChips
              picks={picks}
              missing={missing}
              argsOf={(p) => args[p.name]}
              onRemove={(p) => setPicks((l) => l.filter((x) => x !== p))}
              onArgs={(p, args) => {
                setMissing(null);
                setPicks((l) => l.map((x) => (x === p ? { ...x, args } : x)));
              }}
            />
          </Suspense>
        )}
        {arena && (
          <Suspense fallback={null}>
            <ArenaBar picked={arena} setPicked={setDraftMode} draft={draft} onClose={() => setDraftMode(null)} />
          </Suspense>
        )}
        {slashOpen && (
          <Suspense fallback={null}>
            <SlashMenuPanel
              agentId={target.id}
              query={slash ?? ""}
              commands={commands}
              picks={picks}
              forWho={channel ? target.name : undefined}
              onPick={pickSlash}
              navRef={slashNav}
              empty={
                <>
                  {t("slash.none", { q: slash ?? "" })}{" "}
                  <button type="button" className="linkbtn" onClick={() => (setSlash(null), openSettings("market"))}>
                    {t("slash.getSkills")}
                  </button>
                </>
              }
            />
          </Suspense>
        )}
        {mentionItems.length > 0 && (
          <div className="mention" ref={mentionRef} role="listbox" aria-label={channel ? t("ch.mention") : t("goal.mentionGroup")} onMouseDown={(e) => e.preventDefault()}>
            <div className="mlbl">{channel ? t("ch.mention") : t("goal.mentionGroup")}</div>
            {mentionItems.map((item, i) =>
              item.kind === "goal" ? (
                <button
                  key="goal"
                  type="button"
                  role="option"
                  aria-selected={i === msel % mentionItems.length}
                  className="mi"
                  onMouseEnter={() => setMsel(i)}
                  onClick={() => pickMention(item)}
                >
                  <span className="mic">
                    <Target size={14} />
                  </span>
                  <span className="g">
                    <b>{t("goal.short")}</b>
                    <span>{t("goal.mentionDesc")}</span>
                  </span>
                </button>
              ) : (
                <button
                  key={item.agent.id}
                  type="button"
                  role="option"
                  aria-selected={i === msel % mentionItems.length}
                  className="mi"
                  onMouseEnter={() => setMsel(i)}
                  onClick={() => pickMention(item)}
                >
                  <Avatar agent={item.agent} size={22} status />
                  <span className="g">
                    <b>{item.agent.name}</b>
                    <span>
                      {[item.agent.role, "@" + item.agent.id].filter(Boolean).join(" · ")}
                      {item.agent.id === channel?.owner ? ` · ${t("ch.owner")}` : ""}
                      {item.agent.queue.length ? ` · ${t("ch.queueLen", { n: item.agent.queue.length })}` : ""}
                    </span>
                  </span>
                </button>
              ),
            )}
          </div>
        )}
        <textarea
          ref={ta}
          rows={1}
          value={draft}
          disabled={archived}
          placeholder={shownPlaceholder}
          aria-label={placeholder}
          aria-describedby={ghost ? "suggest-" + key : undefined}
          onCompositionStart={() => setComposing(true)}
          onCompositionEnd={() => setComposing(false)}
          onSelect={(e) => {
            if (channel && mention && !mention.fromButton && (e.currentTarget.selectionStart !== mention.end || e.currentTarget.selectionEnd !== mention.end)) setMention(null);
          }}
          onChange={(e) => {
            setDraft(e.target.value);
            // typing anything else dismisses the guess for good
            if (e.target.value && held && !held.done) settleSuggestionOf(key);
            {
              const q = slashAt(e.target.value, e.target.selectionStart ?? e.target.value.length);
              setSlash(q);
            }
            if (channel || canGoal) {
              const m = (channel ? channelMentionAt : mentionAt)(e.target.value, e.target.selectionStart ?? e.target.value.length);
              if (channel && m?.start === 0 && m.end && m.end < e.target.value.length) setTypedEnd(m.end);
              setMention(m);
              setMsel(0);
            }
          }}
          onBlur={() => {
            setMention(null);
            setSlash(null);
          }}
          onPaste={(e) => {
            const files = filesFrom(e.clipboardData);
            if (files.length) {
              e.preventDefault();
              attach(files);
              return;
            }
            // a long paste (a log, a document, a file's code) is sent as a
            // text file instead of filling the box
            const text = e.clipboardData.getData("text/plain");
            if (!channel && text.length * 3 >= LONG_PASTE && new Blob([text]).size >= LONG_PASTE) {
              e.preventDefault();
              if (attach([pastedFile(text)])) {
                toast(t("att.longPaste", { size: fmtKB(text) }));
                if (mayContainSecret(text)) {
                  void import("../../lib/secretDetect")
                    .then(({ detectSecrets }) => {
                      const found = detectSecrets(text);
                      if (found.length > 0) toast(t("sec.longPasteWarn", { n: found.length }), "error");
                    })
                    .catch(() => {});
                }
              }
              return;
            }
            if (text) {
              const el = e.currentTarget;
              const start = el.selectionStart ?? draft.length;
              const end = el.selectionEnd ?? draft.length;
              const nextDraft = draft.slice(0, start) + text + draft.slice(end);
              if (mayContainSecret(nextDraft)) {
                const targetKey = key;
                void import("../../lib/secretDetect")
                  .then(({ detectSecrets }) => {
                    if (keyRef.current !== targetKey || getState().drafts[targetKey] !== nextDraft) return;
                    const found = detectSecrets(nextDraft);
                    if (found.length > 0) setPasteSecrets(found.length);
                  })
                  .catch(() => {});
              }
            }
          }}
          onKeyDown={(e) => {
            if (isComposing(e)) return;
            if (ghost && acceptsSuggestion(e)) {
              e.preventDefault();
              acceptGhost();
              return;
            }
            if (ghost && e.key === "Escape") {
              e.preventDefault();
              e.stopPropagation();
              settleSuggestionOf(key);
              return;
            }
            if (slashOpen) {
              if (e.key === "ArrowDown" || e.key === "ArrowUp") {
                e.preventDefault();
                slashNav.current?.move(e.key === "ArrowDown" ? 1 : -1);
                return;
              }
              if ((e.key === "Enter" || e.key === "Tab") && !e.shiftKey) {
                if (slashNav.current?.accept()) {
                  e.preventDefault();
                  return;
                }
              }
              if (e.key === "Escape") {
                e.preventDefault();
                e.stopPropagation();
                setSlash(null);
                return;
              }
            }
            // Backspace at the very start takes back the last pick, or exits Goal mode
            if (e.key === "Backspace" && e.currentTarget.selectionStart === 0 && e.currentTarget.selectionEnd === 0) {
              if (picks.length) {
                e.preventDefault();
                setPicks((l) => l.slice(0, -1));
                return;
              }
              if (goalMode) {
                e.preventDefault();
                setDraftMode(null);
                return;
              }
              if (planMode) {
                e.preventDefault();
                setDraftMode(null);
                return;
              }
            }
            if (mentionItems.length > 0) {
              if (e.key === "ArrowDown" || e.key === "ArrowUp") {
                e.preventDefault();
                setMsel((i) => (i + (e.key === "ArrowDown" ? 1 : mentionItems.length - 1)) % mentionItems.length);
                return;
              }
              if (e.key === "Enter" || e.key === "Tab") {
                e.preventDefault();
                pickMention(mentionItems[msel % mentionItems.length]);
                return;
              }
              if (e.key === "Escape") {
                e.preventDefault();
                e.stopPropagation();
                setMention(null);
                return;
              }
            }
            if (e.key === "Escape" && getState().replyTo[key]) {
              e.preventDefault();
              e.stopPropagation();
              setReply(key, null);
              return;
            }
            if (e.key === "Escape" && (goalMode || planMode || arena)) {
              e.preventDefault();
              e.stopPropagation();
              setDraftMode(null);
              return;
            }
            // ⌘Enter sends; with 「Enter 发送」 on, plain Enter sends and
            // Shift+Enter starts a new line
            // while the agent works a message queues; ⌥Enter joins the running turn (插话)
            if (e.key === "Enter" && busy && e.altKey && !e.shiftKey) {
              e.preventDefault();
              void send(true);
              return;
            }
            if (e.key === "Enter" && ((e.metaKey || e.ctrlKey) || (enterSends() && !e.shiftKey && !e.altKey))) {
              e.preventDefault();
              void send();
            }
          }}
        />
        {plan && !arena && !archived && (thread || quote || draft.trim() || picks.length > 0) && (
          <div className="channel-plan" role="status">
            {waitingForQuote ? <span className="issue">{blocked}</span> : plan.ambiguous ? <span className="issue">{t("ch.ambiguous", { handle: plan.ambiguous })}</span> : (
              <>
                {plan.fallback || leading ? (
                  <button type="button" className={unmatched ? "topic-to pending" : "topic-to"} title={t("ch.mention")} aria-haspopup="listbox" aria-expanded={!!mention?.fromButton}
                    onMouseDown={(e) => e.preventDefault()}
                    onClick={() => {
                      ta.current?.focus();
                      setSlash(null);
                      const selected = candidate || plan.targets[0];
                      setMsel(Math.max(0, channel?.members.filter((id) => agents[id]).indexOf(selected) ?? 0));
                      setMention(mention?.fromButton ? null : { start: 0, end: leading ?? 0, q: "", fromButton: true });
                    }}>
                    {unmatched ? blocked : t(!plan.fallback ? "ch.toMembers" : thread || replyAuthor ? "topic.toAgents" : "ch.toOwner", { names: recipientNames(plan.targets) })}
                    <ChevronDown size={12} aria-hidden />
                  </button>
                ) : t("ch.toMembers", { names: recipientNames(plan.targets) })}
                {!unmatched && unknown.length > 0 && <span className="issue"> · {t("ch.unknown", { handles: "@" + unknown.join(" @") })}</span>}
              </>
            )}
          </div>
        )}
        <div className="crow">
          {!channel && (
            <button className="cbtn round" type="button" aria-label={t("chat.attach")} title={t("chat.attach")} onClick={() => fileIn.current?.click()}>
              <Plus size={20} />
            </button>
          )}
          <input
            ref={fileIn}
            type="file"
            hidden
            multiple
            onChange={(e) => {
              attach(Array.from(e.target.files ?? []));
              e.target.value = "";
            }}
          />
          {manage && !archived && !thread && <Suspense fallback={null}><RunLocation agent={agent.id} session={sessionId} locked={agentBusy || !!agent.queue.length || sending} allowSSH={!plain && !channel} hideLocal={simple} /></Suspense>}
          {(!simple || permM.open) && !plain && !thread && (<>
          {/* where and how it runs, in one chip: permission · folder */}
          <button
            className={"cbtn envchip" + (mode === "host" ? " danger" : "")}
            type="button"
            ref={permM.ref}
            onClick={permM.toggle}
            aria-haspopup="dialog"
            disabled={!manage}
            title={manage ? t("env.title", { name: agent.name }) : t("tier.mobileMode")}
          >
            <ModeIcon mode={mode} size={16} />
            <span className="lbl">
              {modeLabel(mode)}
              {!remote && !channel && <span className="envdir"> · {folderBadge}</span>}
            </span>
            <ChevronDown size={14} />
          </button>
          </>)}
          {/* 计划模式 (/plan): shown only when selected via /plan; click to exit */}
          {!plain && !channel && !archived && planMode && (
            <button
              className="cbtn planbtn on"
              type="button"
              aria-pressed={true}
              title={t("plan.toggleTitle")}
              onClick={togglePlanMode}
            >
              <ClipboardList size={15} />
              <span className="lbl">{t("plan.short")}</span>
              <X size={12} aria-hidden="true" />
            </button>
          )}
          {/* 目标模式: shown only when selected via @goal (or /goal); click to exit */}
          {canGoal && goalMode && (
            <button
              className="cbtn goalbtn on"
              type="button"
              aria-pressed={true}
              title={t("goal.toggleTitle")}
              onClick={toggleGoalMode}
            >
              <Target size={15} />
              <span className="lbl">{t("goal.short")}</span>
              <X size={12} aria-hidden="true" />
            </button>
          )}
          {!thread && composerActions.map((c) => (
            <button key={c.key} className="cbtn" type="button" title={c.desc || c.title} onClick={() => void runCommand(c, sessionId)}>
              <SlotIcon name={c.icon} />
              <span className="lbl">{c.title}</span>
            </button>
          ))}
          {ghost && (
            <Suspense fallback={null}>
              <SuggestHint id={"suggest-" + key} onAccept={acceptGhost} />
            </Suspense>
          )}
          <span className="sp" />
          {(!meeting || modelM.open) && (() => {
            const shownEx = shown ? quotaWarning(models, shown) : null;
            const baseTitle = channel ? t("ch.modelOf", { name: target.name }) : t("comp.modelTitle");
            const warnTitle = shownEx?.title ?? "";
            return (
              <button
                className={"cbtn cmodel" + (override && !channel ? " ov" : "")}
                type="button"
                ref={modelM.ref}
                onClick={modelM.toggle}
                title={warnTitle ? `${baseTitle} — ${warnTitle}` : baseTitle}
                aria-haspopup="menu"
              >
                {shown ? (
                  <>
                    <ProviderMark provider={shown.provider} model={shown.model} size={12} />
                    <span className="lbl">{shortModelEffort(models, shown).name}</span>
                    {shortModelEffort(models, shown).effort && <span className="eff">{shortModelEffort(models, shown).effort}</span>}
                    {shownEx && <span className="cmodel-warn" aria-label={warnTitle} />}
                  </>
                ) : (
                  <span className="lbl">{t("na.modelNone")}</span>
                )}
                <ChevronDown size={14} />
              </button>
            );
          })()}
          {/* how full the context is: a ring; hidden for local CLI agents that manage their own window */}
          {!meeting && !target.localAgent && !thread && (
            <button
              className={"cbtn round ctxbtn" + (pct !== null && pct >= compactAt ? " hi" : "")}
              type="button"
              ref={ctxM.ref}
              onClick={ctxM.toggle}
              aria-haspopup="menu"
              title={pct === null ? t("comp.contextNone") : t("comp.context", { pct })}
              aria-label={pct === null ? t("comp.contextNone") : t("comp.context", { pct })}
            >
              <i className={"ring" + (pct !== null && pct >= compactAt ? " hi" : "")} style={{ "--p": pct ?? 0 } as CSSProperties} />
              {pct !== null && pct >= compactAt ? <span className="lbl">{pct}%</span> : null}
            </button>
          )}
          <button
            className={"cbtn round ghost" + (listening ? " rec" : "")}
            type="button"
            aria-label={listening ? t("voice.stopDictation") : t("chat.voice")}
            aria-pressed={listening}
            title={!dictationSupported() ? t("voice.unsupported") : listening ? t("voice.stopDictation") : cloudVoice() ? t("voice.cloud") : t("chat.voice")}
            disabled={archived}
            onClick={toggleDictation}
          >
            {listening ? <MicOff size={18} /> : <Mic size={18} />}
          </button>
          {busy && !canSend ? (
            // the agent is working and nothing is typed: the button stops it
            // (typed text still sends: it joins the running turn)
            <button className="send on stop" type="button" onClick={() => runShortcut("stop")} aria-label={t("keys.stop")} title={t("keys.stop") + " · " + keyLabel("stop")}>
              <Square size={12} fill="currentColor" />
            </button>
          ) : (
            <>
              {busy && canSend ? (
                // while it works the message queues; ⌥Enter (or 插话 on a queued one) joins the turn
                <button
                  className="send on"
                  type="submit"
                  disabled={sending || checkingSecrets}
                  aria-busy={sending || checkingSecrets}
                  aria-label={t("steer.queueTitle", { key: sendKey })}
                  title={t("steer.queueTitle", { key: sendKey }) + "\n" + t("steer.sendTitle", { key: comboLabel("alt+enter") })}
                >
                  <ArrowUp size={20} strokeWidth={2.25} />
                </button>
              ) : (
                <button
                  className={"send" + (canSend ? " on" : "")}
                  type="submit"
                  disabled={!canSend || sending || checkingSecrets}
                  aria-busy={sending || checkingSecrets}
                  aria-label={arena ? t("arena.send", { n: arena.length }) : t("chat.send", { key: sendKey })}
                  title={blocked || (arena ? t("arena.send", { n: arena.length }) : t("chat.send", { key: sendKey }))}
                >
                  {arena ? <Swords size={18} /> : <ArrowUp size={20} strokeWidth={2.25} />}
                </button>
              )}
            </>
          )}
        </div>
        {/* a plain chat has no tools: say so before a link is sent to it */}
        {plain && /https?:\/\/\S/.test(draft) && (
          <div className="cfoot">
            <span className="small muted cnote">{t("chat.plainNoLinks")}</span>
          </div>
        )}
        {pasteSecrets > 0 && draft.trim() && (
          <div className="cfoot sec-hint" role="status">
            <span className="cnote">
              <KeyRound size={13} aria-hidden="true" />
              {t(manage ? "sec.pasteHint" : "sec.pasteHintNoVault", { n: pasteSecrets })}
            </span>
            {manage && (
              <button
                type="button"
                className="linkbtn"
                onClick={() => void openSecretGuard(draft, "replace", false)}
              >
                {t("sec.pasteStoreNow")}
              </button>
            )}
            <button
              type="button"
              className="ix"
              aria-label={t("common.close")}
              onClick={() => setPasteSecrets(0)}
            >
              <X size={13} />
            </button>
          </div>
        )}
      </form>

      <Popover anchor={permM.anchor} open={permM.open} onClose={() => (permM.close(), setEnvDir(false))} placement="top" width={340}>
        {envDir ? (
          <>
            <button className="mi flback" type="button" onClick={() => setEnvDir(false)}>
              <ChevronLeft size={14} />
              <span className="g">{t("env.title", { name: agent.name })}</span>
            </button>
            <DirMenu agent={agent} onDone={() => (permM.close(), setEnvDir(false))} />
          </>
        ) : (
          <>
            <div className="mlbl">{t("env.perm")}</div>
            {(["ask", "sandbox", "host"] as const).map((m) => (
              <button key={m} className={"mi" + (m === "host" ? " envhost" : "")} type="button" onClick={() => setMode(m)}>
                <ModeIcon mode={m} size={16} />
                <span className="g">
                  {modeLabel(m)}
                  <span>{t(`mode.${m}.desc` as Key)}</span>
                </span>
                <span className="ck">{(mode === m || (mode === "read-only" && m === "ask")) && <Check size={14} />}</span>
              </button>
            ))}
            {!remote && !channel && (
              <>
                <hr />
                <div className="mlbl">{t("env.folder")}</div>
                <button className="mi" type="button" onClick={() => setEnvDir(true)}>
                  <Folder size={16} />
                  <span className="g">
                    {folderBadge}
                    <span className="mono">{shortPath(agent.workspace)}</span>
                  </span>
                  <ChevronRight size={14} className="muted" />
                </button>
              </>
            )}
            <p className="small" style={{ margin: "6px 9px 6px" }}>
              {t("comp.permRules")}
            </p>
          </>
        )}
      </Popover>

      <Popover anchor={modelM.anchor} open={modelM.open} onClose={modelM.close} placement="top" align="end" width={260}>
        {modelM.open && (
          <Suspense fallback={null}>
            <ModelPicker models={models} agent={target} override={overrideRef} shown={shown} setOverride={setOverride} close={modelM.close} />
          </Suspense>
        )}
      </Popover>

      {ctxM.open && (
        <Suspense fallback={null}>
          <ContextMap agent={agent} sessionId={sessionId} channel={!!channel} ctx={ctx} onClose={ctxM.close} />
        </Suspense>
      )}
    </div>
  );
}

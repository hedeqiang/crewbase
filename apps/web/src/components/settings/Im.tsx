import { PairRow, usePairing } from "./ImPairing";
import { ChatModePicker, DestinationPicker } from "./ImChatMode";
import { eligibleAgents, groupAccessPatch, groupDefault, groupIds, groupMembers, hasPrivateChat, matchingOpenId, notificationTarget, perGroup, splitMemberIds, unrestricted, validGroupId, type ChatMode, type Destination } from "./imGroups";
import { BotAvatar, FeishuBot, FirstGroupPicker, type BotHeader } from "./ImBotGroups";
import { ImMemberPicker } from "./ImMemberPicker";
import { Switch } from "./Switch";
import { Skeleton } from "../Skeleton";
import { Check, ChevronDown, ChevronUp, ExternalLink, KeyRound, Loader2, MessagesSquare, MoreHorizontal, Pause, Pencil, Play, Plus, Send, Sparkles, Trash2, X } from "lucide-react";
import { useEffect, useRef, useState, type ReactNode } from "react";
import { API, type ImGateway, type ImPlatform, type ImRegion, type LarkAuthInfo, teamOf } from "../../api";
import { getLang, t, type Key, uiLocale } from "../../i18n";
import { isComposing } from "../../ime";
import { setState, toast, toastError, useStore } from "../../store";
import { Popover, useMenu } from "../Popover";
import { Head } from "../Settings";
import { ImMark } from "../ImMark";
import { confirmDialog } from "../Confirm";
import { Dialog } from "../Dialog";
import { usePolling } from "../../lib/usePolling";
import { errMsg, errStatus } from "../../lib/errors";

const en = () => getLang() === "en";
/** The platform's name in the interface language ("飞书 / Lark", "Feishu / Lark"). */
const pname = (p: ImPlatform) => (en() && p.nameEn) || p.name;
const rname = (r: ImRegion) => (en() && r.nameEn) || r.name;
const rbrand = (r: ImRegion) => (en() && r.brandEn) || r.brand;
const regionOf = (p: ImPlatform, id?: string) => p.regions?.find((r) => r.id === id) ?? p.regions?.[0];
/** Where to create the bot: the region's developer console, if it has regions. */
const docOf = (p: ImPlatform, region?: string) => regionOf(p, region)?.tokenDoc ?? p.tokenDoc;
const channelPh = (p: ImPlatform) => (en() && p.channelEn) || p.channel;

/** A gateway's name for people: the product (飞书 or Lark for the merged
 *  platform) — used by the notification table's columns too. */
export function imGatewayName(g: ImGateway, platforms: ImPlatform[]): string {
  const p = platforms.find((x) => x.id === g.platform);
  if (!p) return g.id;
  const r = p.regions?.length ? regionOf(p, g.region) : undefined;
  return r ? rbrand(r) : pname(p);
}

/** A gateway error in words; a token missing from the vault is the common one. */
const errText = (e = "") => (/credentials: not found/.test(e) ? t("imx.errNoToken") : e);

type Load = { platforms: ImPlatform[]; gateways: ImGateway[] };

/** 设置 › 即时通讯: Feishu and Lark put group access under each bot. */
export function Im() {
  const [data, setData] = useState<Load | null>(null);
  const [err, setErr] = useState("");
  const [dlg, setDlg] = useState<{ p: ImPlatform; g?: ImGateway; mainName?: string; enablePrivate?: boolean } | null>(null);
  const [closed, setClosed] = useState<Record<string, boolean>>({});

  // A slow status poll must not roll back a newer permission change.
  const revision = useRef(0);
  const load = async (updated?: ImGateway) => {
    const request = ++revision.current;
    if (updated) {
      setData((prev) => prev && { ...prev, gateways: prev.gateways.map((g) => g.id === updated.id ? updated : g) });
      return;
    }
    try {
      const config = await API.imConfig();
      if (request !== revision.current) return;
      setData(config);
      setErr("");
    } catch (e) {
      if (request === revision.current) setErr(errStatus(e) === 404 ? t("dev.old") : errMsg(e));
    }
  };
  useEffect(() => {
    void load();
  }, []);
  const tab = useStore((s) => s.settingsTab);
  useEffect(() => {
    if (!data || !(tab === "new/feishu" || tab?.startsWith("bot/"))) return;
    const p = data.platforms.find((p) => p.id === "feishu");
    const g = data.gateways.find((g) => g.id === tab.slice(4));
    if (p && (tab === "new/feishu" || g)) {
      setDlg({ p, g, enablePrivate: g?.enabled && !g.error && !g.briefOnly && !hasPrivateChat(g) });
    }
    setState({ settingsTab: null });
  }, [tab, data]);
  const pairing = usePairing(data?.gateways ?? [], load);
  // a gateway that was just enabled takes a few seconds to reach its platform
  const pending = !!data?.gateways.some((g) => g.enabled && g.running && !g.connected && !g.error);
  const [gaveUp, setGaveUp] = useState(false);
  useEffect(() => {
    setGaveUp(false);
    if (!pending) return;
    const stop = window.setTimeout(() => setGaveUp(true), 60_000);
    return () => window.clearTimeout(stop);
  }, [pending]);
  usePolling(load, pairing.ticket ? 2000 : pending && !gaveUp ? 3000 : 15000, { enabled: !!data?.gateways.some((g) => g.running), immediate: false });

  const gateways = data?.gateways ?? [];
  const connected = new Set(gateways.map((g) => g.platform));
  const agentId = tab?.startsWith("agent/") ? tab.slice(6) : "";
  const focusAgent = useStore((s) => s.agents[agentId]);
  const rank = (p: ImPlatform) => focusAgent && p.id === "feishu" ? 2 : Number(connected.has(p.id));
  const platforms = data?.platforms.slice().sort((a, b) => rank(b) - rank(a));
  return (
    <>
      <Head title={t("set.im")} sub={t("imx.sub")} />
      <div className="vb im-page">
        {err && <p className="small errt">{err}</p>}
        {focusAgent && <div className="im-focus-bar">
          <MessagesSquare size={16} />
          <span>{t("imx.forAgent", { name: focusAgent.name })}</span>
          <button type="button" className="ix" aria-label={t("common.close")} onClick={() => setState({ settingsTab: null })}><X size={14} /></button>
        </div>}
        {data && gateways.length === 0 && (
          <div className="imintro">
            <span className="imintro-i">
              <MessagesSquare size={18} />
            </span>
            <span className="g">
              <b>{t("imx.introTitle")}</b>
              <span>{t("imx.intro")}</span>
            </span>
          </div>
        )}
        <div className="tcards">
          {!data && !err && <Skeleton />}
          {platforms?.map((p) => {
            const mine = gateways.filter((g) => g.platform === p.id);
            return (
              <PlatformCard
                key={p.id}
                p={p}
                list={mine}
                pairing={pairing}
                open={mine.length > 0 && !closed[p.id]}
                onToggle={() => setClosed({ ...closed, [p.id]: !closed[p.id] })}
                onConnect={(g, mainName) => setDlg({ p, g, mainName })}
                onChanged={load}
              />
            );
          })}
        </div>
        {data && (
          <p className="small muted tnote">
            {t("imx.foot")}
            {en() ? " " : ""}
            <button type="button" className="linkbtn" onClick={() => setState({ settings: "notify" })}>
              {t("imx.toNotify")}
            </button>
          </p>
        )}
      </div>
      {dlg && data && (
        <ConnectDialog
          p={dlg.p}
          g={dlg.g}
          mainName={dlg.mainName}
          enablePrivate={dlg.enablePrivate}
          gateways={gateways}
          onClose={() => setDlg(null)}
          onSaved={async () => {
            setDlg(null);
            pairing.clear();
            setClosed({ ...closed, [dlg.p.id]: false });
            await load();
          }}
        />
      )}
    </>
  );
}

/** "已连接 2 个群" / "出错：…" / "未连接" for a platform. */
function platformStatus(p: ImPlatform, list: ImGateway[]): { text: string; tone: "" | "ok" | "red" | "amber" } {
  if (!list.length) return { text: t("imx.st.none"), tone: "" };
  const bad = list.find((g) => g.enabled && g.error);
  if (bad) return { text: t("imx.st.error", { error: errText(bad.error) }), tone: "red" };
  const n = list.reduce((sum, g) => sum + (g.deliveryIssues?.length ?? 0), 0);
  if (n) return { text: t("imx.pending", { n }), tone: "amber" };
  const on = list.filter((g) => g.enabled);
  if (!on.length) return { text: t("imx.st.paused"), tone: "amber" };
  const up = on.filter((g) => g.connected).length;
  if (!up) return { text: t("imx.st.connecting"), tone: "" };
  if (p.id === "feishu") return { text: t("imx.st.bots", { n: up }), tone: "ok" };
  const unit = p.id === "slack" || p.id === "discord" ? "imx.st.channels" : "imx.st.groups";
  return { text: t(unit, { n: up }), tone: "ok" };
}

function PlatformCard({
  p,
  list,
  pairing,
  open,
  onToggle,
  onConnect,
  onChanged,
}: {
  p: ImPlatform;
  list: ImGateway[];
  pairing: ReturnType<typeof usePairing>;
  open: boolean;
  onToggle: () => void;
  onConnect: (g?: ImGateway, mainName?: string) => void;
  onChanged: (updated?: ImGateway) => Promise<void>;
}) {
  const st = platformStatus(p, list);
  const connected = list.length > 0;
  const bots = connected && p.id === "feishu";
  const act = () => {
    if (connected) onToggle();
    else onConnect();
  };
  return (
    <div className={"tcard imcard" + (open ? " open" : "") + (bots ? " im-bots" : "")}>
      <div className="tcardh">
        <button type="button" className="im-platform" aria-expanded={connected ? open : undefined} onClick={act}>
          <ImMark platform={p.id} label={pname(p)} size={28} />
          <b>{pname(p)}</b>
          <span className={"small imst" + (st.tone ? " " + st.tone : "")} title={st.text}>
            {st.tone && <i className={"sdot " + (st.tone === "red" ? "err" : st.tone)} />}
            {st.text}
          </span>
        </button>
        {bots && open && (
          <button className="btn sm im-newbot" type="button" onClick={() => onConnect()}>
            <Plus size={14} />{t("imx.addBot")}
          </button>
        )}
        <button className={bots && open ? "ix" : "btn sm"} type="button"
          aria-expanded={connected ? open : undefined} onClick={act}
          aria-label={bots && open ? t("imx.collapse") : undefined}>
          {bots && open ? <ChevronUp size={16} /> : t(connected ? "imx.manage" : "imx.connect")}
        </button>
      </div>
      {open && (
        <div className="tbody">
          <div className="tlist">
            {list.map((g, index) => {
              const row = { p, g, onEdit: (name?: string) => onConnect(g, name), onChanged };
              const compact = g.chatMode === "both" && pairing.ticket?.gateway !== g.id && (g.privateLink || g.canPair);
              return p.id === "feishu" ? (
                <FeishuBot key={[g.id, g.region, g.appId, g.chatMode].join("/")} g={g} placeholder={channelPh(p)}
                  initiallyOpen={index === 0 && g.enabled && g.hasToken} onChanged={onChanged}>
                  {(bot) => <>
                    <GatewayRow {...row} bot={bot}>
                      {compact && <PairRow g={g} name={bot.name} pairing={pairing} compact />}
                    </GatewayRow>
                    {!compact && hasPrivateChat(g) && <PairRow g={g} name={bot.name} pairing={pairing} />}
                  </>}
                </FeishuBot>
              ) : <GatewayRow key={g.id} {...row} />;
            })}
            {!bots && (
              <button className="taddrow" type="button" onClick={() => onConnect()}>
                <Plus size={14} />
                {t(p.id === "slack" || p.id === "discord" ? "imx.addChannel" : "imx.addGroup")}
              </button>
            )}
          </div>
        </div>
      )}
    </div>
  );
}

function GatewayRow({ p, g, bot, onEdit, onChanged, children }: { children?: ReactNode; p: ImPlatform; g: ImGateway; bot?: BotHeader; onEdit: (name?: string) => void; onChanged: () => Promise<void> }) {
  const botName = bot?.name;
  const more = useMenu();
  const [busy, setBusy] = useState(false);
  const resolve = async (job: string, chat: string, retry: boolean) => {
    if (busy || !(await confirmDialog(t(retry ? "imx.retryConfirm" : "imx.dismissConfirm", { chat })))) return;
    setBusy(true);
    try {
      await (retry ? API.retryIm : API.dismissIm)(g.id, job);
      toast(t(retry ? "imx.resent" : "imx.dismissed"));
    } catch (e) {
      if (retry) toast(t("imx.retryFailed"), "error");
      else toastError(e);
    } finally {
      await onChanged();
      setBusy(false);
    }
  };
  const agents = useStore((s) => s.agents);
  const teams = useStore((s) => s.teams);
  const r = p.regions?.length ? regionOf(p, g.region) : undefined;
  const team = g.team ? teams.find((x) => x.id === g.team)?.name ?? g.team : "";
  const listener = g.listen?.agent ? agents[g.listen.agent]?.name ?? g.listen.agent : "";
  const dfltName = groupDefault(g, {}, eligibleAgents(g, Object.values(agents)))?.name;
  const dot = !g.enabled ? "idle" : g.error ? "err" : g.connected ? "ok" : "wait";
  const state = !g.enabled ? t("imx.paused") : g.error ? t("imx.st.error", { error: errText(g.error) }) : g.connected ? t("imx.live") : t("imx.st.connecting");
  const meta = [
    g.chatMode && t(g.chatMode === "private" ? "imx.modePrivate" : g.chatMode === "both" ? "imx.modeBoth" : "imx.modeGroups"),
    !g.briefOnly && g.notifyTarget && !(bot && g.notifyTarget === "group") && t(g.notifyTarget === "private" ? "imx.notifyPrivate" : g.notifyTarget === "group" ? "imx.notifyGroup" : "imx.notifyOff"),
    ...(g.chatMode === "private" ? [] : [
      teams.length > 1 ? (team ? t("imx.inTeam", { team }) : t("imx.anyTeam")) : "",
      bot ? t("imx.botGroups", { n: bot.count }) : t("imx.allowN", { n: g.allowUsers.length }),
      dfltName && t("imx.defaultIs", { name: dfltName }),
      listener && t("imx.listening", { name: listener }),
      g.relayReplies && !g.chatMode ? t("imx.relayOn") : "",
    ]),
  ].filter(Boolean);

  const save = async (b: Record<string, unknown>, ok?: string) => {
    try {
      await API.saveIm(g.id, b);
      if (ok) toast(ok);
    } catch (e) {
      toastError(e);
    }
    await onChanged();
  };
  const test = async () => {
    more.close();
    try {
      const res = await API.testIm(g.id);
      toast(res.ok ? t("imx.testOk") : t("imx.testFailed", { error: res.error ?? "" }));
    } catch (e) {
      toast(t("imx.testFailed", { error: errMsg(e) }), "error");
    }
  };
  const remove = async () => {
    more.close();
    if (!(await confirmDialog(t(botName ? "imx.removeBotConfirm" : "imx.removeConfirm", { name: botName || g.channel })))) return;
    await API.removeIm(g.id).catch((e) => toastError(e));
    await onChanged();
  };
  return (
    <div className={"trow imgw" + (g.enabled ? "" : " off")}>
      {bot ? (
        <span className="imbot-avatar" title={state} aria-label={state}>
          <BotAvatar g={g} />
          <span className={"sd " + dot} />
        </span>
      ) : <span className={"sd " + dot} title={state} aria-label={state} />}
      <span className="g">
        <b>
          <span className={botName ? "imch" : "mono imch"} title={botName ? g.appId : g.channel}>{botName || g.channel}</span>
          {r && <span className="pill sm">{rbrand(r)}</span>}
          {!g.enabled && <span className="pill sm amber">{t("imx.paused")}</span>}
        </b>
        {g.enabled && g.error ? <span className="small errt imerr">{state}</span> : <span className="small muted im-meta">{meta.join(" · ")}</span>}
        {g.briefRuns?.map((r) => (
          <span className="small" key={r.chat + ":" + r.metric}>
            {r.day} · {r.metric} · {r.chat} · {t((`imx.run.${r.state}`) as Key)}
          </span>
        ))}
        {g.deliveryIssues?.map((j) => (
          <span className="imissue small" key={j.id}>
            <span>{new Date(j.created).toLocaleString(uiLocale())} · {t(j.waiting ? "imx.waiting" : "imx.issue", { agent: agents[j.agent]?.name ?? j.agent, chat: j.chat, n: j.remaining })}</span>
            {j.reason && <span>{t(`imx.delivery.${j.reason}` as Key)}</span>}
            {!j.waiting && <button type="button" className="btn sm" disabled={busy} onClick={() => void resolve(j.id, j.chat, true)}>{t("imx.retry")}</button>}
            <button type="button" className="btn sm ghost" disabled={busy} onClick={() => void resolve(j.id, j.chat, false)}>{t("imx.dismiss")}</button>
          </span>
        ))}
      </span>
      {children}
      {bot && <button className="btn sm ghost im-settings" type="button" disabled={bot.busy} onClick={() => onEdit(bot.mainName)} aria-label={t("imx.editBot")} title={t("imx.editBot")}>
        <Pencil size={14} /><span>{t("imx.editBot")}</span>
      </button>}
      <button className="ix" type="button" ref={more.ref} disabled={bot?.busy} aria-label={botName ? botName + " · " + t("rm.more") : t("rm.more")} title={t("rm.more")} onClick={more.toggle}>
        <MoreHorizontal size={15} />
      </button>
      <Popover anchor={more.anchor} open={more.open} onClose={more.close} width={200} align="end">
        {!bot && <button
          className="mi"
          type="button"
          onClick={() => {
            more.close();
            onEdit();
          }}
        >
          <Pencil size={15} />
          <span className="g">{t("imx.edit")}</span>
        </button>}
        {!g.briefOnly && g.notifyTarget !== "off" && <button className="mi" type="button"
          disabled={!g.running || (g.notifyTarget === "private" && !g.privateLink)} onClick={() => void test()}>
          <Send size={15} />
          <span className="g">{t(botName ? "imx.testNotify" : "imx.test")}</span>
        </button>}
        <button
          className="mi"
          type="button"
          onClick={() => {
            more.close();
            void save({ enabled: !g.enabled }, g.enabled ? t("imx.pausedToast", { name: botName || g.channel }) : undefined);
          }}
        >
          {g.enabled ? <Pause size={15} /> : <Play size={15} />}
          <span className="g">{g.enabled ? t("imx.pause") : t("imx.resume")}</span>
        </button>
        <button className="mi dng" type="button" onClick={() => void remove()}>
          <Trash2 size={15} />
          <span className="g">{t(botName ? "imx.removeBot" : "imx.remove")}</span>
        </button>
      </Popover>
    </div>
  );
}

/** A free gateway id: the product (feishu / lark, slack…), then -2, -3. */
function newId(p: ImPlatform, region: string | undefined, taken: string[]) {
  const base = p.id === "feishu" && region === "intl" ? "lark" : p.id;
  if (!taken.includes(base)) return base;
  for (let i = 2; ; i++) if (!taken.includes(`${base}-${i}`)) return `${base}-${i}`;
}

const BOT_STEPS = ["imx.modeStep", "imx.step2", "imx.accessStep"] as const;
const STEPS = ["imx.step1", "imx.step2", "imx.step3"] as const;

function parseGroupRules(text: string) {
  const rules: Record<string, string[]> = Object.create(null);
  for (const line of text.split("\n").filter((s) => s.trim())) {
    const [chat, ids, extra] = line.split("=").map((s) => s.trim());
    if (!chat || ids === undefined || extra !== undefined || chat in rules) return null;
    rules[chat] = splitMemberIds(ids);
  }
  return rules;
}

function formatGroupRules(rules: Record<string, string[]>) {
  return Object.entries(rules).map(([chat, ids]) => chat + "=" + ids.join(", ")).join("\n");
}

function ConnectDialog({ p, g, mainName, gateways, enablePrivate, onClose, onSaved }: { p: ImPlatform; g?: ImGateway; mainName?: string; enablePrivate?: boolean; gateways: ImGateway[]; onClose: () => void; onSaved: () => void }) {
  const editing = !!g;
  const editingBot = editing && p.id === "feishu";
  const agents = useStore((s) => s.agents);
  const teams = useStore((s) => s.teams);
  const team = Object.values(agents).filter((a) => a.kind !== "chat" && !a.primary && !a.ephemeral);
  const [mode, setMode] = useState<ChatMode | undefined>(enablePrivate ? "both" : p.id === "feishu" && !g ? "private" : g?.chatMode);
  const [destination, setDestination] = useState<Destination | undefined>(g?.notifyTarget);
  const privateOnly = mode === "private";
  const target = notificationTarget(mode, destination);
  const [step, setStep] = useState(editing ? 2 : 0);
  const [region, setRegion] = useState(g?.region ?? p.regions?.[0]?.id);
  const [appId, setAppId] = useState(g?.appId ?? "");
  const [bot, setBot] = useState("");
  const [app, setApp] = useState("");
  const [check, setCheck] = useState<{ busy?: boolean; ok?: boolean; bot?: string; msg?: string } | null>(null);
  const [channel, setChannel] = useState(g?.channel ?? "");
  const [users, setUsers] = useState((g?.allowUsers ?? []).join(", "));
  const [chats, setChats] = useState<string | null>(null);
  const [members, setMembers] = useState<string | null>(null);
  const [approvers, setApprovers] = useState<string[]>(g?.approvers ?? g?.allowUsers ?? []);
  const [briefOnly, setBriefOnly] = useState(g?.briefOnly ?? false);
  const [teamId, setTeamId] = useState(g?.team ?? "");
  const [dflt, setDflt] = useState(g?.defaultAgent ?? "");
  const defaultChoices = team.filter((a) => !teamId || teamOf(a) === teamId);
  const defaultAvailable = !!dflt && defaultChoices.some((a) => a.id === dflt);
  const [listen, setListen] = useState(g?.listen?.agent ?? "");
  const [keywords, setKeywords] = useState((g?.listen?.keywords ?? []).join(", "));
  const [relay, setRelay] = useState(enablePrivate || (g?.relayReplies ?? true));
  const [approvals, setApprovals] = useState(g?.approvals ?? true);
  const [busy, setBusy] = useState(false);
  const [err, setErr] = useState("");
  const [larkAuth, setLarkAuth] = useState<LarkAuthInfo | null>(null);
  const [reusedFromLark, setReusedFromLark] = useState(false);
  const first = useRef<HTMLInputElement>(null);
  const botRef = useRef<HTMLInputElement>(null);
  useEffect(() => first.current?.focus(), [step]);
  useEffect(() => {
    if (p.id !== "feishu") return;
    let live = true;
    API.lark().then(
      (st) => {
        if (live && st?.installed && st.auth?.configured && st.auth.appId) setLarkAuth(st.auth);
      },
      () => {},
    );
    return () => {
      live = false;
    };
  }, [p.id]);
  useEffect(() => {
    const k = (e: KeyboardEvent) => {
      if (e.defaultPrevented || isComposing(e)) return;
      if (e.key === "Escape") onClose();
    };
    window.addEventListener("keydown", k);
    return () => window.removeEventListener("keydown", k);
  }, [onClose]);

  const r = regionOf(p, region);
  const brand = r ? rbrand(r) : pname(p);
  const credsOk = (!!bot.trim() || !!g?.hasToken) && (!p.app || !!app.trim() || !!g?.hasAppToken) && (!p.appId || !!appId.trim());
  const regionChanged = editing && !!p.regions?.length && region !== g?.region;
  const duplicate = p.id === "feishu" && !!appId.trim() && (appId.trim() !== g?.appId || regionChanged) &&
    gateways.some((x) => x.id !== g?.id && x.platform === p.id && regionOf(p, x.region)?.id === region && x.appId === appId.trim());
  const invalidGroup = p.id === "feishu" && !privateOnly && !g?.channel && !!channel.trim() && !validGroupId(channel.trim());

  const canSave = !busy && credsOk && !duplicate && !invalidGroup && (privateOnly || !!channel.trim());
  const restrictLegacy = !!(mode && !privateOnly && g && !g.chatMode && !g.allowChats?.length && !g.briefOnly);
  const appChanged = !!g && (regionChanged || appId.trim() !== g.appId);
  const chatList = chats ?? (g?.allowChats?.length || (!mode && g) ? g.allowChats?.join(", ") ?? "" : channel);

  const query = { id: g?.id, platform: p.id, region, appId: appId.trim() || undefined, botToken: bot.trim() || undefined };
  const chatUsers = members === null ? g?.chatUsers : parseGroupRules(members);
  const allowed = splitMemberIds(users);
  const draft = g?.channel && p.id === "feishu" ? { ...g, allowUsers: allowed, chatUsers: chatUsers ?? undefined } : undefined;
  const scoped = draft && (perGroup(draft) || (!unrestricted(draft) && groupIds(draft).length > 1));
  const selected = scoped ? groupMembers(draft, channel) : allowed;
  const selectMembers = (next: string[], approvals?: string[]) => {
    if (scoped) {
      const patch = groupAccessPatch(draft, channel, next);
      // Don't persist a newly selected ID if it was unchecked again before saving.
      const keep = new Set([...(g?.allowUsers ?? []), ...Object.values(patch.chatUsers ?? {}).flat()]);
      setUsers((patch.allowUsers ?? allowed).filter((id) => keep.has(id) || !selected.includes(id)).join(", "));
      if (patch.chatUsers) setMembers(formatGroupRules(patch.chatUsers));
    } else {
      setUsers(next.join(", "));
    }
    setApprovers(approvals ?? approvers.filter((id) => selected.includes(id) && next.includes(id)));
  };
  const changeGroup = (id: string) => {
    if (id.trim() !== channel.trim()) {
      setUsers("");
      setApprovers([]);
      setMembers(null);
      setChats(null);
    }
    setChannel(id);
  };

  const verify = async () => {
    setCheck({ busy: true });
    try {
      const res = await API.verifyIm({ platform: p.id, region, appId: appId.trim() || undefined, botToken: bot.trim() || undefined, appToken: app.trim() || undefined, id: g?.id });
      setCheck(res.ok ? { ok: true, bot: res.bot, msg: res.bot ? t("imx.checkOkAs", { bot: res.bot }) : t("imx.checkOk") } : { ok: false, msg: res.error ?? "" });
    } catch (e) {
      setCheck({ ok: false, msg: errMsg(e) });
    }
  };
  const save = async () => {
    if (!canSave || check?.busy) return;
    if (g?.briefOnly && mode === "both" && !(await confirmDialog(t("imx.endBriefConfirm")))) return;
    if (restrictLegacy && !(await confirmDialog(t("imx.limitLegacyConfirm")))) return;
    if (privateOnly && g?.channel && !(await confirmDialog(t("imx.dropGroups")))) return;
    if (g?.privateLink && (mode === "groups" || appChanged) && !(await confirmDialog(t("imx.unlinkConfirm")))) return;
    setBusy(true);
    setErr("");
    try {
      const id = g?.id ?? newId(p, region, gateways.map((x) => x.id));
      if (!privateOnly && chatUsers === null) throw new Error(t("imx.membersHint"));
      let botName = check?.bot;
      if (mode && !botName && (!g?.botName || appChanged || bot.trim())) {
        // Name lookup needs no group directory permission. Offline setups
        // can still be saved and will use their app ID until verified.
        const info = await API.verifyIm({ platform: p.id, region, appId: appId.trim(), botToken: bot.trim() || undefined, id: g?.id }).catch(() => null);
        if (info?.ok) botName = info.bot;
      }
      await API.saveIm(id, {
        platform: p.id,
        region: p.regions?.length ? region : undefined,
        appId: p.appId ? appId.trim() || undefined : undefined,
        botToken: bot.trim() || undefined,
        appToken: (p.app && app.trim()) || undefined,
        chatMode: mode,
        notifyTarget: mode ? target : undefined,
        botName,
        channel: privateOnly ? "" : channel.trim(),
        ...(privateOnly ? {} : {
          allowUsers: p.id === "feishu" ? allowed : [users],
          ...(p.id === "feishu" ? {
            ...(!g?.channel || chats !== null || (mode && !g.allowChats?.length) ? { allowChats: [chatList] } : {}),
            ...(members !== null ? { chatUsers } : {}),
            ...(g && approvers === (g.approvers ?? g.allowUsers) && users === g.allowUsers.join(", ") ? {} : { approvers }),
            ...(g?.briefOnly && mode === "both" ? { primaryGroups: [] } : {}),
            briefOnly: mode === "both" ? false : briefOnly,
          } : {}),
          team: teamId,
          defaultAgent: dflt,
          listen: { ...(g?.listen ?? {}), agent: listen, keywords: listen ? [keywords] : [] },
          relayReplies: mode === "both" || relay,
          approvals: target === "group" && approvals,
        }),
        ...(editing ? {} : { enabled: true }),
      });
      toast(editing ? t("imx.savedEdit") : t("imx.saved", { name: brand }));
      onSaved();
    } catch (e) {
      setErr(errMsg(e));
    } finally {
      setBusy(false);
    }
  };
  const credChange = (set: (v: string) => void) => (e: { target: { value: string } }) => {
    set(e.target.value);
    setCheck(null);
  };

  const reuseLark = () => {
    if (!larkAuth?.appId) return;
    const nextRegion = larkAuth.brand === "lark" ? "intl" : "cn";
    if (!g?.channel && (nextRegion !== region || appId !== larkAuth.appId)) changeGroup("");
    setRegion(nextRegion);
    setAppId(larkAuth.appId);
    setCheck(null);
    setReusedFromLark(true);
    if (step === 0) setStep(1);
    toast(t("imx.larkReused"));
    window.setTimeout(() => botRef.current?.focus(), 60);
  };

  const larkBrandLabel = larkAuth?.brand === "lark" ? "Lark" : t("imx.feishu");
  const larkReuseBanner = !!larkAuth?.appId && step < 2 && (
    <div className="imreuse">
      <span className="imreuse-ic" aria-hidden>
        <Sparkles size={14} />
      </span>
      <span className="g">
        <b>{t("imx.larkFound")}</b>
        <span className="small muted">
          <span className="mono">{larkAuth.appId}</span> · {larkBrandLabel}
          {larkAuth.userName ? ` · ${larkAuth.userName}` : larkAuth.openId ? ` · ${larkAuth.openId}` : ""}
        </span>
      </span>
      <button type="button" className="btn sm" onClick={reuseLark}>
        {t("imx.larkReuseBtn")}
      </button>
    </div>
  );
  const feishuCredsUrl = p.id === "feishu" && appId.trim() ? `${(r?.domain ?? "https://open.feishu.cn").replace(/\/+$/, "")}/app/${encodeURIComponent(appId.trim())}/baseinfo` : "";
  const openId = matchingOpenId(larkAuth, appId, region);
  const changeMode = (value: ChatMode) => {
    setMode(value);
    setErr("");
    if (value !== "groups") {
      setBriefOnly(false);
      setRelay(true);
    }
  };

  const regionPicker = !!p.regions?.length && step < 2 && (
    <label className="im-edition">
      <select value={region} aria-label={t("imx.region")} onChange={(e) => {
        if (!g?.channel) changeGroup("");
        setRegion(e.target.value);
        setCheck(null);
        setReusedFromLark(false);
      }}>
        {p.regions.map((x) => (
          <option key={x.id} value={x.id}>{rbrand(x)} · {rname(x)}</option>
        ))}
      </select>
      <ChevronDown size={13} aria-hidden />
    </label>
  );

  const canNext = step === 0 || (step === 1 && credsOk && !duplicate);
  const stepsKey = privateOnly ? "imx.how.private" : `imx.how.${p.id}` as Key;
  return (
    <>
      <Dialog onClose={onClose} className="imdlg" labelledBy="imTitle">
        <div className="mhd">
          {editingBot ? <BotAvatar g={g} /> : <ImMark platform={p.id} label={brand} size={24} />}
          <h3 id="imTitle">{editingBot ? t(step === 1 ? "imx.botCredentials" : "imx.editBot") : editing ? t("imx.editTitle", { name: brand }) : regionPicker ? t("imx.connectBot") : t("imx.connectTitle", { name: brand })}</h3>
          {regionPicker}
          <button className="ix" type="button" aria-label={t("common.close")} onClick={onClose}>
            <X size={15} />
          </button>
        </div>
        <div className="mbd" key={step}>
          {!editingBot && <ol className="imsteps">
            {(p.id === "feishu" ? BOT_STEPS : STEPS).map((k, i) => (
              <li key={k} className={i === step ? "on" : i < step ? "done" : ""}>
                <button type="button" disabled={i > step && !(i === 2 && credsOk && !duplicate && step === 1)} onClick={() => setStep(i)} aria-current={i === step ? "step" : undefined}>
                  <span className="wnum">{i < step ? <Check size={12} /> : i + 1}</span>
                  <span className="imstep-l">{t(k)}</span>
                </button>
              </li>
            ))}
          </ol>}
          {step === 0 && p.id === "feishu" && <ChatModePicker mode={mode} change={changeMode} />}
          {larkReuseBanner}

          {step === 0 && (
            <div className="impane">
              <ol className="imhow">
                {t(stepsKey)
                  .split("\n")
                  .map((line, i) => (
                    <li key={i}>{line}</li>
                  ))}
                {mode === "both" && <li>{t("imx.bothPermission")}</li>}
              </ol>
              <a className="btn sm imdoc" href={docOf(p, region)} target="_blank" rel="noreferrer noopener">
                {t("imx.openDoc", { site: new URL(docOf(p, region)).host })} <ExternalLink size={12} />
              </a>
            </div>
          )}

          {step === 1 && (
            <form
              className="impane"
              onKeyDown={(e) => {
                if (isComposing(e) && e.key === "Enter") e.preventDefault();
              }}
              onSubmit={(e) => {
                e.preventDefault();
                if (credsOk && !duplicate) setStep(2);
              }}
            >
              {p.appId && (
                <>
                  <label className="fl" htmlFor="im-appid">
                    App ID
                  </label>
                  <input id="im-appid" ref={first} className="fi sm mono" value={appId} placeholder="cli_…" autoComplete="off" onChange={credChange((id) => { if (!g?.channel && id.trim() !== appId.trim()) changeGroup(""); setAppId(id); })} />
                </>
              )}
              <div className="imlabelrow">
                <label className="fl" htmlFor="im-bot">
                  {p.appId ? "App Secret" : t("imx.botToken")}
                </label>
                {feishuCredsUrl && (
                  <a className="linkbtn small imopenapp" href={feishuCredsUrl} target="_blank" rel="noreferrer noopener">
                    {t("imx.openAppCreds")} <ExternalLink size={11} />
                  </a>
                )}
              </div>
              <input
                id="im-bot"
                ref={(el) => {
                  botRef.current = el;
                  if (!p.appId) first.current = el;
                }}
                className="fi sm mono"
                type="password"
                autoComplete="off"
                value={bot}
                placeholder={editing && g?.hasToken ? t("imx.keepSaved") : p.id === "slack" ? "xoxb-…" : ""}
                onChange={credChange(setBot)}
              />
              {p.app && (
                <>
                  <label className="fl" htmlFor="im-app">
                    {t("imx.appToken")}
                  </label>
                  <input
                    id="im-app"
                    className="fi sm mono"
                    type="password"
                    autoComplete="off"
                    value={app}
                    placeholder={editing && g?.hasAppToken ? t("imx.keepSaved") : "xapp-…"}
                    onChange={credChange(setApp)}
                  />
                </>
              )}
              <div className="imcheck">
                <button className="btn sm" type="button" disabled={check?.busy || !credsOk} onClick={() => void verify()}>
                  {check?.busy ? <Loader2 size={13} className="spin" /> : <KeyRound size={13} />}
                  {t("imx.check")}
                </button>
                {check && !check.busy && (
                  <span className={"small " + (check.ok ? "okt" : "errt")} role="status">
                    {check.ok ? <Check size={12} /> : <X size={12} />} {check.msg}
                  </span>
                )}
              </div>
              {duplicate && <div className="ferr">{t("imx.botExists")}</div>}
              {regionChanged && <p className="small muted">{t("imx.regionChanged")}</p>}
              {reusedFromLark && <p className="small muted imreusetip">{t(privateOnly ? "imx.privatePermission" : "imx.larkReuseTip")}</p>}
              <p className="small muted imkeynote">{t("imx.keyNote")}</p>
              <button type="submit" hidden />
            </form>
          )}

          {step === 2 && (
            <form
              className="impane"
              onKeyDown={(e) => {
                if (isComposing(e) && e.key === "Enter") e.preventDefault();
              }}
              onSubmit={(e) => {
                e.preventDefault();
                void save();
              }}
            >
              {p.id === "feishu" && <>
                {editing && <ChatModePicker mode={mode} change={changeMode} />}
                {mode && <div className="im-summary">
                  <b>{check?.bot || (!appChanged && g?.botName) || appId}</b>
                  <span className="small muted">{brand} · {t(privateOnly ? "imx.modePrivate" : mode === "both" ? "imx.modeBoth" : "imx.modeGroups")}</span>
                  {mode !== "groups" && (!g?.privateLink || appChanged) && <span className="small">{t("imx.afterSave")}</span>}
                  {restrictLegacy && <span className="small muted">{t("imx.limitLegacy")}</span>}
                  {editing && mode !== "groups" && (!g?.chatMode || g.chatMode === "groups") && <span className="small muted">{t("imx.privatePermission")}</span>}
                </div>}
                {mode && !briefOnly && <DestinationPicker mode={mode} target={target} change={setDestination} />}
              </>}
              {!privateOnly && <>
              {p.id === "feishu" ? (
                g?.channel ? (
                  <div className="im-notify">
                    {!mode && <span className="small muted">{brand} · {appId}</span>}
                    <span className="fl">{t(target === "group" && !briefOnly ? "imx.notifyGroup" : "imx.mainGroup")}</span>
                    <span className="imch" title={channel}>{(!appChanged && mainName) || channel}</span>
                    <span className="small muted">{t("imx.manageGroupsHint")}</span>
                  </div>
                ) : (
                  <FirstGroupPicker
                    mainOnly={briefOnly || target !== "group"}
                    query={query}
                    value={channel}
                    onChange={changeGroup}
                    placeholder={channelPh(p)}
                  />
                )
              ) : (
                <>
                  <label className="fl" htmlFor="im-ch">
                    {t(p.id === "slack" || p.id === "discord" ? "imx.channel" : "imx.group")}
                  </label>
                  <input id="im-ch" ref={first} className="fi sm mono" value={channel} placeholder={channelPh(p)} onChange={(e) => setChannel(e.target.value)} />
                  <div className="small muted imhint">{t(`imx.chHint.${p.id}` as Key)}</div>
                </>
              )}

              {invalidGroup && <div className="ferr">{t("imx.invalidGroup")}</div>}
              {p.id !== "feishu" ? <>
                <label className="fl" htmlFor="im-users">{t("imx.users")}</label>
                <input id="im-users" className="fi sm mono" value={users} placeholder={t("imx.usersPh")} onChange={(e) => setUsers(e.target.value)} />
                <div className="small muted imhint">{t("imx.usersHint")}</div>
              </> : <>
                {chatUsers === null ? <span className="small errt">{t("imx.membersHint")}</span> :
                  <ImMemberPicker query={query} chatId={channel.trim()} mine={openId}
                    value={selected} onChange={selectMembers} known={g?.allowUsers}
                    title={t(scoped ? "imx.mainAccess" : "imx.groupUsers")}
                    hint={t(scoped ? "imx.mainAccessHint" : draft && unrestricted(draft) ? "imx.globalAccessHint" : "imx.groupUsersHint")}
                    approvers={!briefOnly && target === "group" && approvals ? approvers.filter((id) => selected.includes(id)) : undefined} />}
                <details className="im-extended">
                  <summary>{t("imx.advancedScope")}</summary>
                  <label className="fl" htmlFor="im-chats">{t("imx.chats")}</label>
                  <input id="im-chats" className="fi sm mono" value={chatList} onChange={(e) => setChats(e.target.value)} />
                  <div className="small muted imhint">{t(mode ? "imx.explicitScopeHint" : "imx.openScopeHint")}</div>
                  <label className="fl" htmlFor="im-allowed">{t("imx.botAllowList")}</label>
                  <input id="im-allowed" className="fi sm mono" value={users} onChange={(e) => {
                    setUsers(e.target.value);
                    const ids = splitMemberIds(e.target.value);
                    setApprovers(approvers.filter((id) => ids.includes(id)));
                  }} />
                  <label className="fl" htmlFor="im-members">{t("imx.members")}</label>
                  <textarea id="im-members" className="fi sm mono" rows={2} value={members ?? formatGroupRules(g?.chatUsers ?? {})} onChange={(e) => setMembers(e.target.value)} />
                  <div className="small muted imhint">{t("imx.membersHint")}</div>
                </details>
                {mode !== "both" && <label className="imtg">
                  <span className="g"><b>{t("imx.briefOnly")}</b><span>{t("imx.briefOnlyHint")}</span></span>
                  <Switch checked={briefOnly} aria-label={t("imx.briefOnly")} onToggle={() => { setBriefOnly(!briefOnly); if (!briefOnly) { setRelay(true); setApprovals(false); } }} />
                </label>}
              </>}

              <label className="fl" htmlFor="im-default">
                {t("imx.default")}
              </label>
              <span className="ssel imdflt">
                <select id="im-default" value={dflt} onChange={(e) => setDflt(e.target.value)}>
                  <option value="">{t("imx.defaultNone")}</option>
                  {dflt && !defaultAvailable && (
                    <option disabled value={dflt}>{t("imx.agentUnavailable")}</option>
                  )}
                  {defaultChoices.map((a) => (
                    <option key={a.id} value={a.id}>{a.name}</option>
                  ))}
                </select>
              </span>
              <div className="small muted imhint">{defaultAvailable ? t(p.id === "feishu" ? "imx.groupDefaultHint" : "imx.defaultHint", { name: agents[dflt]?.name ?? dflt }) : t(p.id === "feishu" ? "imx.groupDefaultOffHint" : "imx.defaultOffHint")}</div>

              <div className="imtwo">
                {teams.length > 1 && (
                  <div>
                    <label className="fl" htmlFor="im-team">
                      {t("imx.team")}
                    </label>
                    <span className="ssel">
                      <select
                        id="im-team"
                        value={teamId}
                        onChange={(e) => {
                          const next = e.target.value;
                          setTeamId(next);
                          if (next && dflt) {
                            const a = agents[dflt];
                            if (!a || teamOf(a) !== next) setDflt("");
                          }
                        }}
                      >
                        <option value="">{t("imx.teamAny")}</option>
                        {teams.map((tm) => (
                          <option key={tm.id} value={tm.id}>
                            {tm.name}
                          </option>
                        ))}
                      </select>
                    </span>
                    <div className="small muted imhint">{t("imx.teamHint")}</div>
                  </div>
                )}
                <div>
                  <label className="fl" htmlFor="im-listen" title={t("imx.listenHelp")}>
                    {t("imx.listen")}
                  </label>
                  <span className="ssel">
                    <select id="im-listen" value={listen} onChange={(e) => setListen(e.target.value)}>
                      <option value="">{t("imx.listenOff")}</option>
                      {team.map((a) => (
                        <option key={a.id} value={a.id}>
                          {a.name}
                        </option>
                      ))}
                    </select>
                  </span>
                </div>
              </div>
              {listen ? (
                <>
                  <input className="fi sm imkw" value={keywords} placeholder={t("imx.listenKeywords")} aria-label={t("imx.listenKeywords")} onChange={(e) => setKeywords(e.target.value)} />
                  <div className="small muted imhint">{t("imx.listenHelp")}</div>
                </>
              ) : null}

              <div className="imtoggles">
                <label className="imtg">
                  <span className="g">
                    <b>{t("imx.relay")}</b>
                    <span>{t("imx.relayDesc")}</span>
                    {p.id === "feishu" && relay && <span>{t("imx.feishuReactions")}</span>}
                  </span>
                  <Switch disabled={briefOnly || mode === "both"} checked={relay} aria-label={t("imx.relay")} onToggle={() => setRelay(!relay)} />
                </label>
                <label className="imtg">
                  <span className="g">
                    <b>{t("imx.approvals")}</b>
                    <span>{t(target === "group" ? "imx.approvalsDesc" : "imx.approvalsOff")}</span>
                  </span>
                  <Switch disabled={briefOnly || target !== "group"} checked={target === "group" && approvals} aria-label={t("imx.approvals")} onToggle={() => setApprovals(!approvals)} />
                </label>
              </div>
              </>}
              <button type="submit" hidden />
            </form>
          )}

        </div>
        {err && <div className="ferr" role="alert">{err}</div>}
        <div className="mft">
          {step > (editingBot ? 1 : 0) && (
            <button className="btn" type="button" onClick={() => setStep(step - 1)}>
              {editingBot ? <><KeyRound size={14} />{t("imx.botCredentials")}</> : t("imx.back")}
            </button>
          )}
          <span className="sp" />
          <button className="btn" type="button" onClick={onClose}>
            {t("common.cancel")}
          </button>
          {step < 2 ? (
            <button className="btn pri" type="button" disabled={!canNext} onClick={() => setStep(step + 1)}>
              {editingBot ? t("imx.editBot") : step === 0 ? t("imx.haveBot") : t("imx.next")}
            </button>
          ) : (
            <button className="btn pri" type="button" disabled={!canSave || check?.busy} onClick={() => void save()}>
              {busy && <Loader2 size={13} className="spin" />}
              {editing ? t("common.save") : t("imx.save")}
            </button>
          )}
        </div>
      </Dialog>
    </>
  );
}

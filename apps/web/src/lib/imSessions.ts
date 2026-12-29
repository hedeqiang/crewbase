import { teamOf, type AgentView, type SessionMeta, type SessionSummary } from "../api/types";
import { plainPreview } from "../format";
import { t } from "../i18n";

/** Lark can supply only an Open ID. Keep senders distinguishable without
 * requiring a directory lookup or displaying an entire ID on every bubble. */
export function imSender(from: string) {
  return /^ou_[a-zA-Z0-9]{16,}$/.test(from) ? t("im.senderId", { id: from.slice(-6) }) : from;
}

type IMOwner = Pick<AgentView, "name"> & Partial<Pick<AgentView, "statusSession" | "status">>;

/** Old sessions have a "Platform · Agent" title. Their chat type, when
 * known, comes from the summary rather than the stored metadata. */
export function imRow(m: SessionMeta, summary?: SessionSummary, agent?: IMOwner) {
  const [platform, ...names] = (m.title ?? "").split(" · ");
  const app = m.imPlatform || platform;
  const type = m.imChatType ?? summary?.imChatType;
  const key = app.trim().toLowerCase();
  const provider = key === "feishu / lark" || key === "lark" ? "feishu" : key;
  const brand = provider === "feishu" ? t("tool.larkCli") : app || t("im.history");
  const chat = type === "private" ? t("im.dm") : type === "group" ? t("im.groupChat") : "";
  const label = [brand, chat].filter(Boolean).join(" · ");
  const owner = agent?.name || names.join(" · ");
  const source = [label, owner].filter(Boolean).join(" · ");
  const status = agent?.statusSession === m.id && (agent.status === "running" || agent.status === "waiting") ? agent.status : undefined;
  const preview = plainPreview(summary?.last?.text ?? "");
  const title = summary?.topic || m.topic || preview || t("im.historyEmpty");
  return { id: m.id, agentId: m.agents?.[0], provider, brand, title, label, source, preview, status, updated: summary?.updated || m.created };
}

/** Keep each thread's own session ID, even for the same agent and chat.
 * The session list, not a possibly stale summary, determines visibility. */
export function imRows(sessions: Record<string, SessionMeta>, summaries: Record<string, SessionSummary>, agents: Record<string, IMOwner>, team: string, query: string, agentId?: string) {
  const q = query.trim().toLowerCase();
  return Object.values(sessions)
    .filter((m) => m.kind === "im" && teamOf(m) === team && (!agentId || m.agents?.[0] === agentId))
    .map((m) => imRow(m, summaries[m.id], agents[m.agents?.[0] ?? ""]))
    .filter((row) => !q || [row.source, row.title, row.preview, sessions[row.id].title, t("im.history")].some((x) => x?.toLowerCase().includes(q)))
    .sort((a, b) => Number(!!b.status) - Number(!!a.status) || b.updated.localeCompare(a.updated));
}

import type { AgentView, ModelInfo, ModelKind, ModelPricing, ModelRef, ModelsResponse, ProviderView, UserProvider } from "./api";
import { t, uiLocale, type Key } from "./i18n";
import type { Activity } from "./lib/agentActivity";
import type { TurnStats, Usage } from "./projection";

export function modeLabel(m: string | undefined): string {
  if (m === "ask" || m === "sandbox" || m === "host") return t(`mode.${m}` as Key);
  if (m === "read-only") return t("mode.ask");
  return t("mode.sandbox");
}

export function statusLabel(s: string): string {
  return t(`status.${s}` as Key) || s;
}

export function activityLabel(phase: Activity): string {
  switch (phase) {
    case "thinking": return t("chat.thinkingNow");
    case "executing": return t("hd.executing");
    case "writing": return t("hd.writing");
    case "failed": return t("hd.failed");
    default: return statusLabel(phase);
  }
}

export function statusTone(s: string): "run" | "wait" | "err" | "idle" | "ok" {
  switch (s) {
    case "running":
      return "run";
    case "waiting":
      return "wait";
    case "failed":
      return "err";
    default:
      return "idle";
  }
}

/** Human text for an agent's status detail ("takeover:<reason>", "approval:<id>"). */
/** A failure because no model is set up (wording from core/llm). */
export const NO_MODEL = /provider not configured|no (usable |available )?(model|provider)s?\b|unknown provider/i;
/** A failure because the account or plan behind a model cannot use it
 *  (llm.ErrModelUnavailable; e.g. Codex on a ChatGPT account). Checked
 *  before NO_MODEL: "no available model: …: model_unavailable: …" is this. */
export const MODEL_UNAVAILABLE = /\bmodel_unavailable\b|not supported when using Codex with a ChatGPT account/i;

export function detailLabel(detail?: string): string {
  if (!detail) return "";
  if (MODEL_UNAVAILABLE.test(detail)) return t("conn.modelUnavailable");
  if (NO_MODEL.test(detail)) return t("conn.none");
  if (detail.startsWith("takeover:")) return t("status.takeover", { reason: detail.slice(9) || "login" });
  if (detail.startsWith("approval:")) return t("hd.waitApprove");
  return detail;
}

export function pillTone(s: string): string {
  return { running: "blue", waiting: "amber", failed: "red" }[s] ?? "";
}

export const GPT_PREFERENCE = ["gpt-6.3", "gpt-6.2", "gpt-6.1", "gpt-6"] as const;

export const DEFAULT_EFFORTS = ["low", "medium", "high", "xhigh", "max"] as const;
// Extended levels require explicit provider support.
export const MODEL_EFFORTS: readonly string[] = ["minimal", ...DEFAULT_EFFORTS, "ultra", "persistent"];

export function effortLabel(e?: string): string {
  return e && MODEL_EFFORTS.includes(e) ? t(`effort.${e}` as Key) : "";
}

// toLocaleTimeString builds a formatter on every call: one per message on
// every render of a long feed (most of a streamed reply's render time)
// Formatters follow the interface language, so each is kept per locale.
let hhmmFmt: { locale: string; fmt: Intl.DateTimeFormat } | undefined;
export function hhmm(iso: string): string {
  const locale = uiLocale();
  if (hhmmFmt?.locale !== locale) hhmmFmt = { locale, fmt: new Intl.DateTimeFormat(locale, { hour: "2-digit", minute: "2-digit", hour12: false }) };
  return hhmmFmt.fmt.format(new Date(iso));
}

let numFmt: { locale: string; fmt: Intl.NumberFormat } | undefined;
/** n.toLocaleString(uiLocale()), with one formatter kept. */
export function numLocale(n: number): string {
  const locale = uiLocale();
  if (numFmt?.locale !== locale) numFmt = { locale, fmt: new Intl.NumberFormat(locale) };
  return numFmt.fmt.format(n);
}

export function dayLabel(iso: string): string {
  const d = new Date(iso);
  const now = new Date();
  const same = (a: Date, b: Date) => a.toDateString() === b.toDateString();
  const y = new Date(now);
  y.setDate(now.getDate() - 1);
  if (same(d, now)) return `${t("time.today")} ${hhmm(iso)}`;
  if (same(d, y)) return `${t("time.yesterday")} ${hhmm(iso)}`;
  return t("time.date", { m: d.getMonth() + 1, d: d.getDate(), time: hhmm(iso) });
}

export function ago(iso: string, now = Date.now()): string {
  const s = Math.max(0, (now - new Date(iso).getTime()) / 1000);
  if (s < 60) return t("time.justNow");
  if (s < 3600) return t("time.minutes", { n: Math.floor(s / 60) });
  if (s < 86400) return t("time.hours", { n: Math.floor(s / 3600) });
  return t("time.days", { n: Math.floor(s / 86400) });
}

export function until(iso: string): string {
  const s = (new Date(iso).getTime() - Date.now()) / 1000;
  if (s <= 0) return t("time.justNow");
  if (s < 3600) return t("time.minutes", { n: Math.ceil(s / 60) });
  if (s < 86400) return t("time.hours", { n: Math.round(s / 3600) });
  return t("time.days", { n: Math.round(s / 86400) });
}

export function kfmt(n: number): string {
  if (n >= 1_000_000) return (n / 1_000_000).toFixed(1).replace(/\.0$/, "") + "M";
  if (n >= 1000) return (n / 1000).toFixed(n >= 10000 ? 0 : 1).replace(/\.0$/, "") + "K";
  return String(n);
}

// ---------------------------------------------------------------- models

/** "$3", "$0.15", "$0.075" — a USD price, short. */
export function usd(n: number): string {
  if (n >= 100) return "$" + Math.round(n);
  if (n >= 1) return "$" + n.toFixed(2).replace(/\.?0+$/, "");
  return "$" + Number(n.toPrecision(2)).toString();
}

/** "$3 / $15" (input / output per million tokens) or "$0.13 / 张" for an
 *  image model priced per image; "" when unknown. */
export function priceShort(p: ModelPricing | undefined): string {
  if (!p) return "";
  if (p.input || p.output) return t("mc.perMShort", { price: `${p.input ? usd(p.input) : "—"} / ${p.output ? usd(p.output) : "—"}` });
  if (p.image) return t("mc.perImage", { price: usd(p.image) });
  return "";
}

/** Full price for a tooltip: "输入 $3 · 输出 $15 · 缓存读 $0.3（每百万 token）". */
export function priceLong(p: ModelPricing | undefined): string {
  if (!p) return "";
  const parts: string[] = [];
  if (p.input) parts.push(t("mc.in", { price: usd(p.input) }));
  if (p.output) parts.push(t("mc.out", { price: usd(p.output) }));
  if (p.cacheRead) parts.push(t("mc.cacheRead", { price: usd(p.cacheRead) }));
  if (p.cacheWrite) parts.push(t("mc.cacheWrite", { price: usd(p.cacheWrite) }));
  let s = parts.length ? t("mc.perM", { parts: parts.join(" · ") }) : "";
  if (p.image) s = (s ? s + " · " : "") + t("mc.perImage", { price: usd(p.image) });
  if (s && p.source) s += " · " + t("mc.source", { source: p.source === "openrouter" ? "OpenRouter" : p.source === "litellm" ? "LiteLLM" : p.source });
  return s;
}

/** "200K · $3 / $15" — context window and list price, what is known. */
export function modelMeta(m: Pick<ModelInfo, "contextWindow" | "pricing" | "kind"> | undefined): string {
  if (!m) return "";
  const parts: string[] = [];
  if (m.contextWindow && modelKind(m) === "chat") parts.push(kfmt(m.contextWindow));
  const p = priceShort(m.pricing);
  if (p) parts.push(p);
  return parts.join(" · ");
}

export function findModel(models: ModelsResponse | null, r: ModelRef): ModelInfo | undefined {
  const p = models?.providers.find((x) => x.id === r.provider);
  return p?.models.find((m) => m.id === r.model);
}

export function findProvider(models: ModelsResponse | null, id: string): ProviderView | undefined {
  return models?.providers.find((x) => x.id === id);
}

const PROVIDER_NAMES: Record<string, string> = {
  anthropic: "Anthropic",
  openai: "OpenAI",
  gemini: "Gemini",
  deepseek: "DeepSeek",
  ollama: "Ollama",
  lmstudio: "LM Studio",
  omlx: "oMLX",
  gpustack: "GPUStack",
  "mlx-serve": "MLX-Serve",
  "llama-cpp": "llama.cpp",
  vllm: "vLLM",
  magpie: "magpie",
  grok: "Grok",
  qwen: "Qwen",
  kimi: "Kimi",
  moonshot: "Moonshot",
  openrouter: "OpenRouter",
  mock: "Mock",
};

// Providers added from the UI: their chosen name and icon (GET /api/providers).
const userProviders = new Map<string, UserProvider>();

export function setUserProviders(list: UserProvider[]) {
  userProviders.clear();
  for (const p of list) userProviders.set(p.id, p);
}

export function userProvider(id: string) {
  return userProviders.get(id);
}

const LOCAL_AGENT_LABELS: Record<string, string> = {
  "claude-code": "Claude Code",
  codex: "Codex",
  antigravity: "Antigravity",
};

export function localAgentLabel(id: string): string {
  return LOCAL_AGENT_LABELS[id] || id;
}

export function providerName(id: string): string {
  if (id === "local") return t("la.badge");
  return userProvider(id)?.name || PROVIDER_NAMES[id] || id.replace(/(^|-)(\w)/g, (_, a, b) => (a ? " " : "") + b.toUpperCase());
}

export function modelLabel(models: ModelsResponse | null, r: ModelRef): string {
  if (r.provider === "local") return localAgentLabel(r.model);
  const m = findModel(models, r);
  if (m?.name) return m.name;
  return `${providerName(r.provider)} · ${r.model}`;
}

export function isExhausted(models: ModelsResponse | null, r: ModelRef): { until: string; reason: string } | null {
  const key = `${r.provider}/${r.model}`;
  const st = models?.exhausted?.find((x) => x.model === key || x.model === r.provider);
  if (st) return { until: st.until, reason: st.reason };
  const p = findProvider(models, r.provider);
  if (p?.quota?.known && p.quota.remaining <= 0) return { until: p.quota.resetsAt ?? "", reason: "quota_exhausted" };
  return null;
}

export function modelFailureReason(reason: string): string {
  switch (reason) {
    case "quota_exhausted":
    case "rate_limited":
    case "unavailable":
    case "model_unavailable":
    case "model_not_found":
      return t(`chat.reason.${reason}`);
    default:
      return t("chat.reason.other");
  }
}

/** What an exhausted model's pill says: a limit only when it is one. */
export function exhaustedLabel(ex: { until: string; reason: string }): string {
  switch (ex.reason) {
    case "quota_exhausted":
    case "rate_limited":
      return t("comp.modelExhausted");
    case "auth":
      return t("comp.modelAuth");
    case "model_not_found":
      return t("comp.modelGone");
    case "model_unavailable":
      return t("conn.modelUnavailable");
    default:
      return t("comp.modelDown");
  }
}

/** Its tooltip: when it is tried again. */
export function exhaustedHint(ex: { until: string; reason: string }): string {
  return ex.until ? t("comp.modelRetry", { time: until(ex.until) }) : "";
}

/** The model the agent would use next (first non-exhausted in its order). */
export function activeModel(models: ModelsResponse | null, a: AgentView | undefined): ModelRef | null {
  if (a?.localAgent) return { provider: "local", model: a.localAgent };
  const order = a?.models ?? [];
  // a provider that is gone or a model switched off is skipped, as the
  // router does
  const usable = (r: ModelRef) => {
    if (!models) return true;
    const p = findProvider(models, r.provider);
    if (!p) return false;
    const m = p.models.find((x) => x.id === r.model);
    // a model the provider does not list is not what runs (the router moves
    // past it); "default" is the provider's own pick
    if (!m) return p.models.length === 0 || r.model === "default";
    return m.enabled !== false;
  };
  for (const r of order) if (usable(r) && !isExhausted(models, r)) return r;
  for (const r of order) if (usable(r)) return r;
  return order[0] ?? null;
}

/** What a model produces (chat when the provider does not say). */
export function modelKind(m: Pick<ModelInfo, "kind"> | undefined): ModelKind {
  return m?.kind === "image" || m?.kind === "video" || m?.kind === "embedding" ? m.kind : "chat";
}

/** The daemon's id rules (core/llm ClassifyModel), for ids typed by hand. */
export function classifyModelId(id: string): ModelKind {
  const l = id.toLowerCase().split("/").pop() ?? "";
  const base = l.includes(":") ? l.slice(0, l.indexOf(":")) : l;
  if (/^(gpt-image|chatgpt-image|dall-e|imagen|gemini-nano-banana)/.test(l) || (l.startsWith("gemini-") && l.includes("-image"))) return "image";
  if (/^(sora-|veo-|gemini-omni)/.test(l)) return "video";
  if (
    base === "embedding" ||
    /^(text-embedding|gemini-embedding|embedding-|bge-|nomic-embed|mxbai-embed|gte-|snowflake-arctic-embed|jina-embeddings|all-minilm|multilingual-e5)/.test(base) ||
    base.includes("-embedding") ||
    base.endsWith("-embed") ||
    base.includes("-embed-")
  ) {
    return "embedding";
  }
  return "chat";
}

/** Enabled models of one kind (chat by default: conversation pickers never
 *  offer image / video models) from every provider, as refs. */
export function allModels(models: ModelsResponse | null, kind: ModelKind | "all" = "chat"): { ref: ModelRef; info: ModelInfo; provider: ProviderView }[] {
  const out: { ref: ModelRef; info: ModelInfo; provider: ProviderView }[] = [];
  for (const p of models?.providers ?? []) {
    for (const m of p.models ?? []) {
      if (m.enabled === false) continue;
      if (kind !== "all" && modelKind(m) !== kind) continue;
      out.push({ ref: { provider: p.id, model: m.id }, info: m, provider: p });
    }
  }
  return out;
}

/** Whether ref's model was switched off in Settings › Models (listed with
 *  enabled=false). Off models are offered by no picker. */
export function modelOff(models: ModelsResponse | null, ref: ModelRef): boolean {
  const p = models?.providers?.find((x) => x.id === ref.provider);
  return !!p?.models?.some((m) => m.id === ref.model && m.enabled === false);
}

export function sameRef(a: ModelRef | null | undefined, b: ModelRef | null | undefined): boolean {
  return !!a && !!b && a.provider === b.provider && a.model === b.model;
}

export function clamp(n: number, lo: number, hi: number) {
  return Math.max(lo, Math.min(hi, n));
}

/** Compact time for list rows: 14:05 today, 昨天, then M/D. */
export function listTime(iso: string): string {
  const d = new Date(iso);
  if (isNaN(d.getTime())) return "";
  const now = new Date();
  if (d.toDateString() === now.toDateString()) return hhmm(iso);
  const y = new Date(now);
  y.setDate(now.getDate() - 1);
  if (d.toDateString() === y.toDateString()) return t("time.yesterday");
  return `${d.getMonth() + 1}/${d.getDate()}`;
}

/** "3 小时 12 分" style duration since iso. */
export function sinceLabel(iso: string, now = Date.now()): string {
  const m = Math.max(0, Math.floor((now - new Date(iso).getTime()) / 60000));
  if (m < 60) return t("dur.m", { n: Math.max(1, m) });
  if (m < 1440) return m % 60 ? t("dur.hm", { h: Math.floor(m / 60), m: m % 60 }) : t("dur.h", { n: m / 60 });
  return t("dur.d", { n: Math.floor(m / 1440) });
}

/** Model display name without the provider / gateway suffix, e.g.
 *  "GPT-6.1 Sol · AlchemyPay-OpenAI" → "GPT-6.1 Sol". */
export function shortModel(models: ModelsResponse | null, r: ModelRef): string {
  if (r.provider === "local") return localAgentLabel(r.model);
  const m = findModel(models, r);
  const name = m?.name || r.model.split("/").pop() || r.model;
  return tidyModelName(name.split(" · ")[0].replace(/\s*\((?:via|through)[^)]*\)\s*$/i, "").trim());
}

/** Friendly model names, keeping the version the full name has (so the
 *  short name matches the model list): "DeepSeek-V4.1-Flash" →
 *  "DeepSeek V4.1 Flash", "deepseek-flash" → "DeepSeek Flash",
 *  "claude-opus-5-6" → "Claude Opus 5.6". */
export function tidyModelName(n: string): string {
  const ds = /^deepseek[-\s]?(?:(v[\d.]+)[-\s])?(flash|pro|chat|reasoner)(?:[-\s].*)?$/i.exec(n);
  if (ds) return "DeepSeek " + (ds[1] ? ds[1].toUpperCase() + " " : "") + ds[2][0].toUpperCase() + ds[2].slice(1).toLowerCase();
  const cl = /^claude-(opus|sonnet|haiku|fable|mythos)-(\d+)(?:[.-](\d+))?$/i.exec(n);
  if (cl) return `Claude ${cl[1][0].toUpperCase()}${cl[1].slice(1)} ${cl[2]}${cl[3] ? "." + cl[3] : ""}`;
  if (/^[a-z0-9]+(?:-[a-z0-9.]+)+$/.test(n) && !/\d{4}/.test(n)) {
    // plain ids like "gpt-6.1-sol" → "GPT-6.1 Sol"
    const parts = n.split("-");
    const head = /^gpt|^o\d/.test(parts[0]) ? parts[0].toUpperCase() + (parts[1] && /^[\d.]+$/.test(parts[1]) ? "-" + parts.splice(1, 1)[0] : "") : parts[0][0].toUpperCase() + parts[0].slice(1);
    return [head, ...parts.slice(1).map((p) => (/^\d/.test(p) ? p : p[0].toUpperCase() + p.slice(1)))].join(" ");
  }
  return n;
}

/** Short label plus a tiny effort suffix when not the default/medium. */
export function shortModelEffort(models: ModelsResponse | null, r: ModelRef): { name: string; effort: string } {
  return { name: shortModel(models, r), effort: r.effort && r.effort !== "medium" ? effortLabel(r.effort) : "" };
}

/** Next 08:00 local time after now. */
export function nextMorning(): Date {
  const d = new Date();
  d.setDate(d.getDate() + (d.getHours() >= 8 ? 1 : 0));
  d.setHours(8, 0, 0, 0);
  return d;
}

// ---------------------------------------------------------------- reply usage

/** "812", "48.2k", "1.3M": a token count. */
export function tokfmt(n: number): string {
  if (n >= 1_000_000) return (n / 1_000_000).toFixed(1).replace(/\.0$/, "") + "M";
  if (n >= 1000) return (n / 1000).toFixed(n >= 100_000 ? 0 : 1).replace(/\.0$/, "") + "k";
  return String(n);
}

/** "$0.2709", "$1.24", "<$0.0001": what one reply cost. */
export function costfmt(usd: number): string {
  if (usd > 0 && usd < 0.0001) return "<$0.0001";
  if (usd >= 1) return "$" + usd.toFixed(2);
  return "$" + usd.toFixed(4);
}

/** USD for usage at a list price (core/llm Pricing.Cost). */
export function priceCost(p: ModelPricing, u: Usage): number {
  let input = u.input;
  let cost = 0;
  if (p.cacheRead && u.cacheRead) {
    input -= u.cacheRead;
    cost += u.cacheRead * p.cacheRead;
  }
  if (p.cacheWrite && u.cacheWrite) {
    input -= u.cacheWrite;
    cost += u.cacheWrite * p.cacheWrite;
  }
  cost += Math.max(0, input) * (p.input ?? 0) + u.output * (p.output ?? 0);
  return cost / 1e6;
}

export type Billing = "api" | "local" | "unknown";

/** How calls to a model are paid for: a local model, a priced API model,
 *  or an API model with no known price. */
export function billingOf(models: ModelsResponse | null, r: ModelRef | undefined): Billing {
  if (!r) return "unknown";
  const kind = findProvider(models, r.provider)?.kind;
  if (kind === "local" || r.provider === "ollama" || r.provider === "lmstudio") return "local";
  const p = findModel(models, r)?.pricing;
  return p && (p.input || p.output) ? "api" : "unknown";
}

export interface ReplyUsage {
  model?: ModelRef;
  calls: number;
  input: number;
  output: number;
  cacheRead: number;
  /** USD, set only when every call of the turn has a known price or is
   *  free to this person (local), and one was priced */
  cost?: number;
  /** set when no call was priced and all ran on a local model */
  local?: boolean;
  /** output tokens per second of model time; unset when the timing does
   *  not support it (no step timing, or too short) */
  speed?: number;
}

/** What a whole turn (every model call from turn/start to turn/end) used. */
export function replyUsage(models: ModelsResponse | null, stats: TurnStats): ReplyUsage {
  const out: ReplyUsage = { calls: stats.steps.length, input: 0, output: 0, cacheRead: 0 };
  let cost = 0;
  let priced = 0;
  let unknown = 0;
  let local = 0;
  let ms = 0;
  let timedOut = 0;
  let timing = true;
  for (const s of stats.steps) {
    if (s.model) out.model = s.model;
    out.input += s.usage.input;
    out.output += s.usage.output;
    out.cacheRead += s.usage.cacheRead ?? 0;
    const b = billingOf(models, s.model);
    const price = b === "api" && s.model ? findModel(models, s.model)?.pricing : undefined;
    if (price) {
      cost += priceCost(price, s.usage);
      priced++;
    } else if (b === "unknown" || b === "api") unknown++;
    else local++;
    if (s.ms === undefined) timing = false;
    else {
      ms += s.ms;
      timedOut += s.usage.output;
    }
  }
  if (!unknown && priced) out.cost = cost;
  else if (!unknown && !priced && local) out.local = true;
  // under half a second or a handful of tokens says little about speed
  if (timing && ms >= 500 && timedOut >= 20) out.speed = timedOut / (ms / 1000);
  return out;
}

/** One line of plain text from Markdown, for list previews: no code fences,
 *  backticks, emphasis, link syntax, heading or list markers. */
export function plainPreview(md: string): string {
  return md
    .replace(/```[\s\S]*?(```|$)/g, " ")
    .replace(/!\[([^\]]*)\]\([^)]*\)/g, "$1")
    .replace(/\[([^\]]+)\]\([^)]*\)/g, "$1")
    .replace(/`([^`]*)`/g, "$1")
    .replace(/(\*\*|__|~~)(.+?)\1/g, "$2")
    // a preview cut off inside bold text keeps its opening marker
    .replace(/\*\*|~~/g, "")
    .replace(/(^|[\s(])[*_]([^*_\n]+)[*_](?=[\s).,!?:;，。！？]|$)/g, "$1$2")
    .replace(/^\s{0,3}(#{1,6}\s+|>\s?|[-*+]\s+\[[ xX]\]\s+|[-*+]\s+|\d+[.)]\s+)/gm, "")
    .replace(/\s+/g, " ")
    .trim();
}

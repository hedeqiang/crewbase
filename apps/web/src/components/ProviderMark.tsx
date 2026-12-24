import { useEffect, useId, useMemo, useSyncExternalStore, type CSSProperties } from "react";
import { providerName, userProvider } from "../format";
import { getLang } from "../i18n";

// Model vendor icons from LobeHub Icons (@lobehub/icons-static-svg, MIT,
// https://github.com/lobehub/lobe-icons). Core providers and official local
// CLI agents are bundled eagerly for instant first paint; the remaining marks
// load on demand from ./providerMarksExtra so initial boot stays lean.
// Crewbase's own mark and agent avatars are original (see Logo.tsx).
import anthropic from "@lobehub/icons-static-svg/icons/anthropic.svg?raw";
import antigravity from "@lobehub/icons-static-svg/icons/antigravity-color.svg?raw";
import claude from "@lobehub/icons-static-svg/icons/claude-color.svg?raw";
import claudecode from "@lobehub/icons-static-svg/icons/claudecode-color.svg?raw";
import codex from "@lobehub/icons-static-svg/icons/codex-color.svg?raw";
import deepseek from "@lobehub/icons-static-svg/icons/deepseek-color.svg?raw";
import gemini from "@lobehub/icons-static-svg/icons/gemini-color.svg?raw";
import kimi from "@lobehub/icons-static-svg/icons/kimi-color.svg?raw";
import ollama from "@lobehub/icons-static-svg/icons/ollama.svg?raw";
import openai from "@lobehub/icons-static-svg/icons/openai.svg?raw";
import qwen from "@lobehub/icons-static-svg/icons/qwen-color.svg?raw";

const ICONS: Record<string, string> = {
  anthropic, antigravity, claude, claudecode, codex, deepseek, gemini, kimi, ollama, openai, qwen,
};

const KNOWN_ICONS = new Set<string>([
  "anthropic", "claude", "claudecode", "codex", "comfyui", "cursor", "deepseek", "doubao", "gemini", "grok", "groq", "kimi", "lmstudio", "magpie",
  "minimax", "mistral", "moonshot", "ollama", "openai", "opencode", "openrouter", "qwen", "siliconcloud", "vllm", "zhipu",
  "xai", "volcengine", "baichuan", "hunyuan", "stepfun", "yi", "wenxin", "spark", "together", "fireworks", "perplexity",
  "cohere", "nvidia", "azure", "bedrock", "vertexai", "cloudflare", "antigravity", "meta", "githubcopilot",
  "cerebras", "deepinfra", "sambanova", "nebius", "novita", "hyperbolic", "huggingface", "github", "vercel", "modelscope",
  "ppio", "qiniu", "infinigence", "giteeai", "aihubmix", "ai302", "zai", "xiaomimimo",
  "omlx", "gpustack", "mlx-serve", "llama-cpp",
]);

let extraLoaded = false;
let extraLoading: Promise<void> | null = null;
const extraSubs = new Set<() => void>();
const subExtra = (f: () => void) => {
  extraSubs.add(f);
  return () => void extraSubs.delete(f);
};

function loadExtraIcons() {
  if (extraLoaded || extraLoading) return;
  extraLoading = import("./providerMarksExtra")
    .then((m) => {
      Object.assign(ICONS, m.EXTRA_ICONS);
      extraLoaded = true;
      extraSubs.forEach((f) => f());
    })
    .catch(() => {
      extraLoading = null;
    });
}

/** Whether key is a known vendor icon (eager or lazy). */
export function hasMark(key: string): boolean {
  return KNOWN_ICONS.has(key);
}

/** Subscribes to an icon's raw SVG, loading the extra bundle lazily if needed. */
export function useMarkSvg(key: string | undefined): string | undefined {
  const svg = useSyncExternalStore(subExtra, () => (key ? ICONS[key] : undefined));
  useEffect(() => {
    if (key && !ICONS[key] && KNOWN_ICONS.has(key)) loadExtraIcons();
  }, [key]);
  return svg;
}

/** Scopes internal SVG defs/mask/gradient IDs (_R_0_) per component instance so
 *  multiple multi-stop brand marks on the same page never collide in the DOM. */
export function useScopedSvg(svg: string | undefined): string | undefined {
  const rawId = useId();
  const uid = useMemo(() => rawId.replace(/[^a-zA-Z0-9_-]/g, ""), [rawId]);
  return useMemo(() => (svg && svg.includes("_R_0_") ? svg.replaceAll("_R_0_", uid) : svg), [svg, uid]);
}

/** Vendor marks an agent can wear as its avatar, in groups: model makers
 *  abroad, model makers in China, then platforms, tools and local runners. */
export const AVATAR_VENDORS: { group: "intl" | "cn" | "platform"; keys: string[] }[] = [
  { group: "intl", keys: ["claude", "claudecode", "anthropic", "openai", "codex", "gemini", "grok", "xai", "meta", "mistral", "cohere", "perplexity"] },
  { group: "cn", keys: ["deepseek", "qwen", "kimi", "moonshot", "zhipu", "minimax", "doubao", "volcengine", "hunyuan", "wenxin", "baichuan", "stepfun", "yi", "spark"] },
  {
    group: "platform",
    keys: ["openrouter", "siliconcloud", "groq", "together", "fireworks", "nvidia", "azure", "bedrock", "vertexai", "cloudflare", "cursor", "opencode", "antigravity", "ollama", "lmstudio", "omlx", "gpustack", "mlx-serve", "llama-cpp", "vllm"],
  },
];

const MARK_NAMES: Record<string, string> = {
  claude: "Claude", claudecode: "Claude Code", codex: "Codex", grok: "Grok", moonshot: "Moonshot", cursor: "Cursor", opencode: "OpenCode",
  antigravity: "Antigravity", meta: "Meta", magpie: "Magpie",
};

/** A mark's display name (the vendor or product it stands for). */
export function markName(key: string): string {
  if (MARK_NAMES[key]) return MARK_NAMES[key];
  const p = PICKABLE.find((x) => x.key === key);
  if (!p) return key;
  return getLang() === "en" ? p.en ?? p.name : p.name;
}

// Marks of one maker: a fixed avatar of one stands for the others too.
const FAMILY: Record<string, string> = {
  claude: "anthropic", claudecode: "anthropic", codex: "openai", grok: "xai", kimi: "moonshot", doubao: "bytedance", volcengine: "bytedance",
  vertexai: "google", gemini: "google", antigravity: "google",
};

/** The maker an icon key belongs to ("claude" and "anthropic" are one). */
export function vendorFamily(key: string): string {
  return FAMILY[key] ?? key;
}


/** Icons a person can pick for a custom provider (vendor icons, then "mono"). */
export const PICKABLE: { key: string; name: string; en?: string }[] = [
  { key: "openai", name: "OpenAI" }, { key: "anthropic", name: "Anthropic" }, { key: "gemini", name: "Gemini" },
  { key: "deepseek", name: "DeepSeek" }, { key: "xai", name: "xAI" }, { key: "kimi", name: "Kimi" },
  { key: "zhipu", name: "智谱", en: "Zhipu" }, { key: "minimax", name: "MiniMax" }, { key: "qwen", name: "通义千问", en: "Qwen" },
  { key: "volcengine", name: "火山引擎", en: "Volcengine" }, { key: "doubao", name: "豆包", en: "Doubao" }, { key: "hunyuan", name: "混元", en: "Hunyuan" },
  { key: "wenxin", name: "文心", en: "ERNIE" }, { key: "baichuan", name: "百川", en: "Baichuan" }, { key: "stepfun", name: "阶跃星辰", en: "StepFun" },
  { key: "yi", name: "零一万物", en: "Yi" }, { key: "spark", name: "讯飞星火", en: "Spark" }, { key: "mistral", name: "Mistral" },
  { key: "openrouter", name: "OpenRouter" }, { key: "siliconcloud", name: "SiliconFlow" }, { key: "groq", name: "Groq" },
  { key: "together", name: "Together" }, { key: "fireworks", name: "Fireworks" }, { key: "perplexity", name: "Perplexity" },
  { key: "cohere", name: "Cohere" }, { key: "nvidia", name: "NVIDIA" }, { key: "azure", name: "Azure" },
  { key: "bedrock", name: "Bedrock" }, { key: "vertexai", name: "Vertex AI" }, { key: "cloudflare", name: "Cloudflare" },
  { key: "comfyui", name: "ComfyUI" }, { key: "ollama", name: "Ollama" }, { key: "lmstudio", name: "LM Studio" }, { key: "omlx", name: "oMLX" },
  { key: "gpustack", name: "GPUStack" }, { key: "mlx-serve", name: "MLX-Serve" }, { key: "llama-cpp", name: "llama.cpp" },
  { key: "vllm", name: "vLLM" },
];

// Where a custom endpoint lives says who runs it.
const BY_HOST: [RegExp, string][] = [
  [/anthropic\.com/, "anthropic"], [/openai\.com|openai\.azure/, "openai"], [/googleapis\.com|google/, "gemini"],
  [/deepseek/, "deepseek"], [/(^|\.)x\.ai$/, "xai"], [/moonshot|kimi/, "kimi"], [/bigmodel|zhipu|z\.ai$/, "zhipu"],
  [/minimax/, "minimax"], [/dashscope|aliyun|bailian/, "qwen"], [/volces|volcengine|ark\./, "volcengine"],
  [/openrouter/, "openrouter"], [/siliconflow/, "siliconcloud"], [/groq\.com/, "groq"], [/mistral\.ai/, "mistral"],
  [/together/, "together"], [/fireworks/, "fireworks"], [/perplexity/, "perplexity"], [/cohere/, "cohere"],
  [/nvidia/, "nvidia"], [/azure/, "azure"], [/bedrock|amazonaws/, "bedrock"], [/cloudflare/, "cloudflare"],
  [/baichuan/, "baichuan"], [/hunyuan|tencent/, "hunyuan"], [/stepfun/, "stepfun"], [/lingyiwanwu|01\.ai/, "yi"],
  [/baidu|qianfan|baidubce/, "wenxin"], [/xf-yun|xfyun|xunfei/, "spark"],
];

/** Picks an icon for a custom provider: from the endpoint host, the name,
 *  then the models it serves; "mono" (a letter tile) when unknown. */
export function autoIcon(baseURL: string, name = "", models: string[] = []): string {
  let host = "";
  try {
    host = new URL(baseURL).hostname.toLowerCase();
  } catch {
    /* not a URL yet */
  }
  if (host) {
    const port = (() => {
      try {
        return new URL(baseURL).port;
      } catch {
        return "";
      }
    })();
    if ((host === "127.0.0.1" || host === "localhost") && port === "11434") return "ollama";
    if ((host === "127.0.0.1" || host === "localhost") && port === "1234") return "lmstudio";
    if (/\/v1-openai/i.test(baseURL)) return "gpustack";
    for (const [re, key] of BY_HOST) if (re.test(host)) return key;
  }
  const n = name.toLowerCase();
  if (n) {
    for (const p of PICKABLE) if (n.includes(p.key) || n.includes(p.name.toLowerCase()) || (p.en && n.includes(p.en.toLowerCase()))) return p.key;
    for (const [re, key] of BY_HOST) if (re.test(n)) return key;
  }
  // the vendor most of its models come from (a gateway of one vendor)
  const votes: Record<string, number> = {};
  for (const m of models) {
    for (const [re, key] of BY_MODEL) {
      if (re.test(m)) {
        votes[key] = (votes[key] ?? 0) + 1;
        break;
      }
    }
  }
  const top = Object.entries(votes).sort((a, b) => b[1] - a[1])[0];
  if (top && top[1] * 2 > models.length) return top[0];
  return "mono";
}

/** Our own letter tile: the first letter on a soft tint picked from the
 *  provider id (stable across sessions, never a vendor's mark). */
export function MonoMark({ id, label, size = 14 }: { id: string; label: string; size?: number }) {
  let h = 0;
  for (const c of id) h = (h * 31 + c.charCodeAt(0)) >>> 0;
  const hue = [210, 160, 265, 25, 340, 190, 45, 120][h % 8];
  const ch = (label.trim() || id).replace(/^[^\p{L}\p{N}]+/u, "").charAt(0).toUpperCase() || "?";
  return (
    <span
      className="pmark mono-tile"
      title={label}
      aria-hidden
      style={{ width: size, height: size, fontSize: Math.max(8, size * 0.56), ["--h" as string]: hue } as CSSProperties}
    >
      {ch}
    </span>
  );
}

// Provider id → icon key.
const BY_PROVIDER: Record<string, string> = {
  anthropic: "anthropic",
  claude: "claude",
  openai: "openai",
  codex: "codex",
  gemini: "gemini",
  google: "gemini",
  antigravity: "antigravity",
  deepseek: "deepseek",
  comfyui: "comfyui",
  ollama: "ollama",
  lmstudio: "lmstudio",
  omlx: "omlx",
  gpustack: "gpustack",
  "mlx-serve": "mlx-serve",
  "llama-cpp": "llama-cpp",
  vllm: "vllm",
  xai: "xai",
  grok: "grok",
  qwen: "qwen",
  moonshot: "moonshot",
  kimi: "kimi",
  openrouter: "openrouter",
  cursor: "cursor",
  copilot: "githubcopilot",
  githubcopilot: "githubcopilot",
  opencode: "opencode",
  mistral: "mistral",
  groq: "groq",
  zhipu: "zhipu",
  siliconflow: "siliconcloud",
  doubao: "doubao",
  minimax: "minimax",
  volcengine: "volcengine",
  ark: "volcengine",
  magpie: "magpie",
};

// Gateways (magpie, OpenRouter) serve many vendors: recognise the vendor
// from the model id ("deepseek/deepseek-flash", "auto/claude-opus-5-5").
const BY_MODEL: [RegExp, string][] = [
  [/claude/i, "claude"],
  [/(^|\/)(gpt|o\d|chatgpt)/i, "openai"],
  [/codex/i, "codex"],
  [/gemini/i, "gemini"],
  [/deepseek/i, "deepseek"],
  [/qwen|qwq/i, "qwen"],
  [/kimi|moonshot/i, "kimi"],
  [/grok/i, "grok"],
  [/glm|zhipu/i, "zhipu"],
  [/mistral|codestral/i, "mistral"],
  [/doubao/i, "doubao"],
  [/minimax/i, "minimax"],
  [/composer|cursor/i, "cursor"],
  [/llama/i, "meta"],
];

const GATEWAYS = new Set(["magpie", "openrouter"]);

const LOCAL_ICONS: Record<string, string> = {
  "claude-code": "claudecode",
  codex: "codex",
  antigravity: "antigravity",
};

/** Icon key for a provider (and, behind a gateway, its model). */
export function vendorIcon(provider: string, model?: string): string | undefined {
  if (provider === "local" && model) {
    return LOCAL_ICONS[model] ?? BY_PROVIDER[model];
  }
  if (model && GATEWAYS.has(provider)) {
    const first = model.split("/")[0].toLowerCase();
    if (BY_PROVIDER[first] && first !== provider) return BY_PROVIDER[first];
    for (const [re, key] of BY_MODEL) if (re.test(model)) return key;
  }
  const u = userProvider(provider)?.icon;
  if (u) return u;
  return BY_PROVIDER[provider];
}

/** The mark of who made a model: its id says so first ("cursor/claude-…"
 *  is Claude, "qwen3" on Ollama is Qwen), else the provider's mark
 *  (vendorIcon). An agent's vendor avatar wears this one. */
export function modelMaker(provider: string, model?: string): string | undefined {
  if (provider === "local" && model) return vendorIcon(provider, model);
  const id = model?.split("/").pop() ?? "";
  if (id) for (const [re, key] of BY_MODEL) if (re.test(id)) return key;
  return vendorIcon(provider, model);
}

/** Renders an icon key directly (pickers, previews). */
export function IconMark({ icon, id, label, size = 14 }: { icon: string; id: string; label: string; size?: number }) {
  const svg = useScopedSvg(useMarkSvg(icon));
  if (!svg) return <MonoMark id={id} label={label} size={size} />;
  return (
    <span
      className="pmark icon"
      title={label}
      aria-hidden
      style={{ width: size, height: size, fontSize: size } as CSSProperties}
      dangerouslySetInnerHTML={{ __html: svg }}
    />
  );
}

export function ProviderMark({ provider, model, size = 14 }: { provider: string; model?: string; size?: number }) {
  const name = providerName(provider);
  const key = vendorIcon(provider, model);
  const svg = useScopedSvg(useMarkSvg(key && key !== "mono" ? key : undefined));
  if (key === "mono") return <MonoMark id={provider} label={name} size={size} />;
  if (svg) {
    return (
      <span
        className="pmark icon"
        title={name}
        aria-hidden
        style={{ width: size, height: size, fontSize: size } as CSSProperties}
        dangerouslySetInnerHTML={{ __html: svg }}
      />
    );
  }
  // Unknown vendor (or lazy icon still loading): neutral monogram (never an imitation of a brand).
  return (
    <span className="pmark" title={name} aria-hidden style={{ width: size, height: size, fontSize: Math.max(8, size * 0.6) } as CSSProperties}>
      {name.charAt(0).toUpperCase()}
    </span>
  );
}

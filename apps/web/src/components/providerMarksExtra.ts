// Lazy-loaded vendor icons (loaded on first use of a non-core provider or picker).
import codex from "@lobehub/icons-static-svg/icons/codex-color.svg?raw";
import cursor from "@lobehub/icons-static-svg/icons/cursor.svg?raw";
import githubcopilot from "@lobehub/icons-static-svg/icons/githubcopilot.svg?raw";
import doubao from "@lobehub/icons-static-svg/icons/doubao-color.svg?raw";
import grok from "@lobehub/icons-static-svg/icons/grok.svg?raw";
import groq from "@lobehub/icons-static-svg/icons/groq.svg?raw";
import lmstudio from "@lobehub/icons-static-svg/icons/lmstudio.svg?raw";
import magpie from "@lobehub/icons-static-svg/icons/magpie.svg?raw";
import minimax from "@lobehub/icons-static-svg/icons/minimax-color.svg?raw";
import mistral from "@lobehub/icons-static-svg/icons/mistral-color.svg?raw";
import moonshot from "@lobehub/icons-static-svg/icons/moonshot.svg?raw";
import opencode from "@lobehub/icons-static-svg/icons/opencode.svg?raw";
import openrouter from "@lobehub/icons-static-svg/icons/openrouter-color.svg?raw";
import siliconcloud from "@lobehub/icons-static-svg/icons/siliconcloud-color.svg?raw";
import vllm from "@lobehub/icons-static-svg/icons/vllm-color.svg?raw";
import zhipu from "@lobehub/icons-static-svg/icons/zhipu-color.svg?raw";
import xai from "@lobehub/icons-static-svg/icons/xai.svg?raw";
import volcengine from "@lobehub/icons-static-svg/icons/volcengine-color.svg?raw";
import baichuan from "@lobehub/icons-static-svg/icons/baichuan-color.svg?raw";
import hunyuan from "@lobehub/icons-static-svg/icons/hunyuan-color.svg?raw";
import stepfun from "@lobehub/icons-static-svg/icons/stepfun-color.svg?raw";
import yi from "@lobehub/icons-static-svg/icons/yi-color.svg?raw";
import wenxin from "@lobehub/icons-static-svg/icons/wenxin-color.svg?raw";
import spark from "@lobehub/icons-static-svg/icons/spark-color.svg?raw";
import together from "@lobehub/icons-static-svg/icons/together-color.svg?raw";
import fireworks from "@lobehub/icons-static-svg/icons/fireworks-color.svg?raw";
import perplexity from "@lobehub/icons-static-svg/icons/perplexity-color.svg?raw";
import cohere from "@lobehub/icons-static-svg/icons/cohere-color.svg?raw";
import nvidia from "@lobehub/icons-static-svg/icons/nvidia-color.svg?raw";
import azure from "@lobehub/icons-static-svg/icons/azure-color.svg?raw";
import bedrock from "@lobehub/icons-static-svg/icons/bedrock-color.svg?raw";
import vertexai from "@lobehub/icons-static-svg/icons/vertexai-color.svg?raw";
import cloudflare from "@lobehub/icons-static-svg/icons/cloudflare-color.svg?raw";
import antigravity from "@lobehub/icons-static-svg/icons/antigravity-color.svg?raw";
import meta from "@lobehub/icons-static-svg/icons/meta-color.svg?raw";
import cerebras from "@lobehub/icons-static-svg/icons/cerebras-color.svg?raw";
import deepinfra from "@lobehub/icons-static-svg/icons/deepinfra-color.svg?raw";
import sambanova from "@lobehub/icons-static-svg/icons/sambanova-color.svg?raw";
import nebius from "@lobehub/icons-static-svg/icons/nebius.svg?raw";
import novita from "@lobehub/icons-static-svg/icons/novita-color.svg?raw";
import hyperbolic from "@lobehub/icons-static-svg/icons/hyperbolic-color.svg?raw";
import huggingface from "@lobehub/icons-static-svg/icons/huggingface-color.svg?raw";
import github from "@lobehub/icons-static-svg/icons/github.svg?raw";
import vercel from "@lobehub/icons-static-svg/icons/vercel.svg?raw";
import modelscope from "@lobehub/icons-static-svg/icons/modelscope-color.svg?raw";
import ppio from "@lobehub/icons-static-svg/icons/ppio-color.svg?raw";
import qiniu from "@lobehub/icons-static-svg/icons/qiniu-color.svg?raw";
import infinigence from "@lobehub/icons-static-svg/icons/infinigence-color.svg?raw";
import giteeai from "@lobehub/icons-static-svg/icons/giteeai.svg?raw";
import aihubmix from "@lobehub/icons-static-svg/icons/aihubmix-color.svg?raw";
import ai302 from "@lobehub/icons-static-svg/icons/ai302-color.svg?raw";
import zai from "@lobehub/icons-static-svg/icons/zai.svg?raw";
import xiaomimimo from "@lobehub/icons-static-svg/icons/xiaomimimo.svg?raw";

// Crisp inline brand marks for local runtimes not yet shipped in @lobehub/icons-static-svg.
const omlx = `<svg viewBox="0 0 24 24" fill="none" xmlns="http://www.w3.org/2000/svg"><path d="M13.6 3.5c-2.6 0-4.6 1.8-5.1 4.4L6.7 16.5l-1.9 3c-.3.5 0 1 .6 1h9.5c2.9 0 5.1-2.2 5.1-5.2 0-1.6-.6-3.1-1.6-4.2l-.4-.4c.1-.7.2-1.4.2-2.1 0-1.1-.3-2.1-.9-2.8l2-1.1c.4-.2.3-.8-.2-.9l-2.3-.3c-.9-.6-2-1-3.2-1Z" fill="currentColor"/><circle cx="13.8" cy="7.5" r="1.2" fill="var(--surface, #fff)"/></svg>`;

const gpustack = `<svg viewBox="0 0 24 24" fill="none" xmlns="http://www.w3.org/2000/svg"><circle cx="12" cy="12" r="9.2" stroke="#1e6bff" stroke-width="2.2" stroke-dasharray="2.4 2.1" stroke-linecap="round"/><path d="M16.2 9.4A5.2 5.2 0 1 0 17.2 12h-4.6" stroke="#2563eb" stroke-width="2.4" stroke-linecap="round" stroke-linejoin="round"/><circle cx="12" cy="12" r="1.2" fill="#06b6d4"/></svg>`;

const mlxServe = `<svg viewBox="0 0 24 24" fill="none" xmlns="http://www.w3.org/2000/svg"><rect x="2.5" y="2.5" width="19" height="19" rx="4.2" fill="currentColor"/><path d="M8.2 8.2L15.8 15.8M15.8 8.2L8.2 15.8" stroke="var(--surface, #fff)" stroke-width="2.2" stroke-linecap="round"/></svg>`;

const llamaCpp = `<svg viewBox="0 0 24 24" fill="none" xmlns="http://www.w3.org/2000/svg"><path d="M9.6 3.5h4.2L9.4 14.2H5.2L9.6 3.5Z" fill="currentColor"/><path d="M9.4 14.2h9.4l-2.2 5.3H7.2l2.2-5.3Z" fill="currentColor" opacity="0.82"/></svg>`;

export const EXTRA_ICONS: Record<string, string> = {
  codex, cursor, githubcopilot, doubao, grok, groq, lmstudio, magpie,
  minimax, mistral, moonshot, opencode, openrouter, siliconcloud, vllm, zhipu,
  xai, volcengine, baichuan, hunyuan, stepfun, yi, wenxin, spark,
  together, fireworks, perplexity, cohere, nvidia, azure, bedrock, vertexai,
  cloudflare, antigravity, meta, cerebras, deepinfra, sambanova, nebius, novita,
  hyperbolic, huggingface, github, vercel, modelscope, ppio, qiniu, infinigence,
  giteeai, aihubmix, ai302, zai, xiaomimimo,
  omlx, gpustack, "mlx-serve": mlxServe, "llama-cpp": llamaCpp,
};

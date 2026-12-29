// Package providers manages model providers added from the UI (settings ›
// 模型与订阅 › 添加提供方) without restarting: each one is registered on
// the llm registry under its own kernel context, so adding, editing or
// removing a provider only rebuilds that adapter.
//
// API keys never touch the config: they are written to the credentials
// service (the vault) as vault:crewbase/provider-<id>, and only
// that reference is persisted in ${dir}/providers.json.
package providers

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/hedeqiang/crewbase/capabilities/credentials"
	"github.com/hedeqiang/crewbase/core/llm"
	"github.com/hedeqiang/crewbase/features/gateway"
	"github.com/hedeqiang/crewbase/internal/atomicfile"
	"github.com/hedeqiang/crewbase/kernel"
	"github.com/hedeqiang/crewbase/providers/llm/anthropic"
	"github.com/hedeqiang/crewbase/providers/llm/gemini"
	"github.com/hedeqiang/crewbase/providers/llm/local"
	"github.com/hedeqiang/crewbase/providers/llm/magpie"
	"github.com/hedeqiang/crewbase/providers/llm/openai"
)

const ServiceKey = "providers"

// Kinds of API the provider speaks.
const (
	APIOpenAI    = "openai"    // Chat Completions (OpenAI, DeepSeek, Qwen, …)
	APIAnthropic = "anthropic" // Messages
	APIGemini    = "gemini"
	APIOllama    = "ollama" // Native Ollama API (/api/chat, /api/embed, /api/tags)
)

// Provider is one user-added provider.
type Provider struct {
	ID      string   `json:"id"`
	Name    string   `json:"name,omitempty"`
	API     string   `json:"api"`
	Preset  string   `json:"preset,omitempty"` // openai presets: deepseek, qwen, …
	BaseURL string   `json:"baseURL,omitempty"`
	KeyRef  string   `json:"keyRef,omitempty"`
	Models  []string `json:"models,omitempty"` // enabled models; empty = all listed
	// Kinds marks models by hand as chat | image | video, for ids the
	// built-in rules (llm.ClassifyModel) do not recognise. Only models in
	// Models can be marked.
	Kinds map[string]string `json:"kinds,omitempty"`
	// Icon is a vendor icon key, "mono" for a letter tile, "" = auto.
	Icon    string    `json:"icon,omitempty"`
	Created time.Time `json:"created"`
	// Windows are the context windows the provider's own listing reported
	// for its chosen models (recorded when it is added or edited): what the
	// provider says wins over the model catalog, which only fills gaps.
	Windows map[string]int `json:"windows,omitempty"`
	// Responses is the API a custom OpenAI-compatible provider's chat
	// requests use: "auto" (OpenAI reasoning models through /responses,
	// the rest through /chat/completions), "always" (/responses), "never"
	// (/chat/completions). "" = the adapter's default (Chat Completions,
	// with its fallback to /responses when a model asks for it).
	Responses string `json:"responses,omitempty"`
	// Optional HTTP time limits (Go durations; "0" or "off" turns one off):
	// headerTimeout, idleTimeout (the stalled-stream watchdog) and
	// requestTimeout. Empty keeps the adapter's defaults. Edited in
	// providers.json; Update keeps them.
	openai.TimeoutConfig
}

// Preset is a known provider offered in the add dialog.
type Preset struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	NameEn  string `json:"nameEn,omitempty"`
	API     string `json:"api"`
	BaseURL string `json:"baseURL"`
	KeyURL  string `json:"keyURL,omitempty"` // where to get a key
	Icon    string `json:"icon,omitempty"`   // vendor icon key (LobeHub icons in the UI)
	// Group is "" for international model vendors, "cn" for Chinese vendors,
	// "platform" for aggregators/inference platforms, and "local" for
	// on-this-machine / self-hosted local model runtimes.
	Group string `json:"group,omitempty"`
	// OptionalKey marks local runtimes where an API key is not required.
	OptionalKey bool `json:"optionalKey,omitempty"`
	// ModelHint is shown when the provider cannot list its models and the
	// person types model ids.
	ModelHint   string `json:"modelHint,omitempty"`
	ModelHintEn string `json:"modelHintEn,omitempty"`
	// Desc says in a few words what it offers (shown under its name).
	Desc   string `json:"desc,omitempty"`
	DescEn string `json:"descEn,omitempty"`
}

// Presets are offered in the UI; anything else is "自定义（OpenAI 兼容）".
// Groups: "local" on-this-machine runtimes, "" international model vendors,
// "cn" Chinese model vendors (and their international endpoints),
// "platform" aggregators and inference platforms.
var Presets = []Preset{
	// on-this-machine / local model runtimes
	{ID: "ollama", Name: "Ollama", API: APIOllama, BaseURL: "http://127.0.0.1:11434", Icon: "ollama", Group: "local", OptionalKey: true, Desc: "本机开源模型与本地向量嵌入（默认 :11434）", DescEn: "Local open models & embeddings (default :11434)"},
	{ID: "lmstudio", Name: "LM Studio", API: APIOpenAI, BaseURL: "http://127.0.0.1:1234/v1", Icon: "lmstudio", Group: "local", OptionalKey: true, Desc: "桌面端本地模型运行器，OpenAI 兼容（默认 :1234）", DescEn: "Desktop local model runner, OpenAI-compatible (:1234)"},
	{ID: "omlx", Name: "oMLX", API: APIOpenAI, BaseURL: "http://127.0.0.1:8000/v1", Icon: "omlx", Group: "local", OptionalKey: true, Desc: "Apple Silicon MLX 本地推理服务，支持 KV 缓存与批处理", DescEn: "Apple Silicon MLX server with KV cache & batching (:8000)"},
	{ID: "gpustack", Name: "GPUStack", API: APIOpenAI, BaseURL: "http://127.0.0.1:80/v1-openai", Icon: "gpustack", Group: "local", OptionalKey: true, Desc: "GPU 集群与本机模型推理平台，支持多卡与 Embedding", DescEn: "GPU cluster & local inference platform with embeddings"},
	{ID: "mlx-serve", Name: "MLX-Serve", API: APIOpenAI, BaseURL: "http://127.0.0.1:8080/v1", Icon: "mlx-serve", Group: "local", OptionalKey: true, Desc: "Apple Silicon MLX 轻量本地推理服务（mlx-serve / mlx_lm）", DescEn: "Lightweight Apple Silicon MLX server (mlx-serve / mlx_lm)"},
	{ID: "llama-cpp", Name: "llama.cpp", API: APIOpenAI, BaseURL: "http://127.0.0.1:8080/v1", Icon: "llama-cpp", Group: "local", OptionalKey: true, Desc: "GGUF 轻量本地推理引擎 llama-server（默认 :8080）", DescEn: "Lightweight GGUF local server llama-server (default :8080)"},
	{ID: "vllm", Name: "vLLM", API: APIOpenAI, BaseURL: "http://127.0.0.1:8000/v1", Icon: "vllm", Group: "local", OptionalKey: true, Desc: "高吞吐开源推理引擎（OpenAI 兼容）", DescEn: "High-throughput OpenAI-compatible inference engine"},
	// international model vendors
	{ID: "anthropic", Name: "Anthropic", API: APIAnthropic, BaseURL: "https://api.anthropic.com", KeyURL: "https://console.anthropic.com/settings/keys", Icon: "anthropic", Desc: "Claude 系列，官方 API", DescEn: "Claude family, official API"},
	{ID: "openai", Name: "OpenAI", API: APIOpenAI, BaseURL: "https://api.openai.com/v1", KeyURL: "https://platform.openai.com/api-keys", Icon: "openai", Desc: "GPT 与 o 系列，官方 API", DescEn: "GPT & o-series, official API"},
	{ID: "gemini", Name: "Google Gemini", API: APIGemini, BaseURL: "https://generativelanguage.googleapis.com", KeyURL: "https://aistudio.google.com/apikey", Icon: "gemini", Desc: "Gemini 系列，Google AI Studio", DescEn: "Gemini family via Google AI Studio"},
	{ID: "xai", Name: "xAI", API: APIOpenAI, BaseURL: "https://api.x.ai/v1", KeyURL: "https://console.x.ai/", Icon: "xai", Desc: "Grok 系列", DescEn: "Grok family"},
	{ID: "mistral", Name: "Mistral", API: APIOpenAI, BaseURL: "https://api.mistral.ai/v1", KeyURL: "https://console.mistral.ai/api-keys", Icon: "mistral", Desc: "Mistral 与 Codestral", DescEn: "Mistral & Codestral"},
	{ID: "cohere", Name: "Cohere", API: APIOpenAI, BaseURL: "https://api.cohere.ai/compatibility/v1", KeyURL: "https://dashboard.cohere.com/api-keys", Icon: "cohere", Desc: "Command 系列", DescEn: "Command family"},
	{ID: "perplexity", Name: "Perplexity", API: APIOpenAI, BaseURL: "https://api.perplexity.ai", KeyURL: "https://www.perplexity.ai/settings/api", Icon: "perplexity", Desc: "Sonar 系列，自带联网搜索", DescEn: "Sonar family with built-in web search",
		ModelHint: "模型 ID，如 sonar、sonar-pro、sonar-reasoning-pro", ModelHintEn: "Model IDs such as sonar, sonar-pro, sonar-reasoning-pro"},
	// Chinese model vendors
	{ID: "deepseek", Name: "DeepSeek", API: APIOpenAI, BaseURL: "https://api.deepseek.com", KeyURL: "https://platform.deepseek.com/api_keys", Icon: "deepseek", Group: "cn", Desc: "DeepSeek V 与 R 系列，价格低", DescEn: "DeepSeek V & R series, cost-efficient"},
	{ID: "moonshot", Name: "Kimi（月之暗面）", NameEn: "Kimi (Moonshot CN)", API: APIOpenAI, BaseURL: "https://api.moonshot.cn/v1", KeyURL: "https://platform.moonshot.cn/console/api-keys", Icon: "kimi", Group: "cn", Desc: "Kimi 系列，长上下文", DescEn: "Kimi family with long context"},
	{ID: "zhipu", Name: "智谱 GLM", NameEn: "Zhipu GLM", API: APIOpenAI, BaseURL: "https://open.bigmodel.cn/api/paas/v4", KeyURL: "https://open.bigmodel.cn/usercenter/apikeys", Icon: "zhipu", Group: "cn", Desc: "GLM 系列", DescEn: "GLM family"},
	{ID: "qwen", Name: "通义千问（阿里云百炼）", NameEn: "Qwen (Alibaba Cloud)", API: APIOpenAI, BaseURL: "https://dashscope.aliyuncs.com/compatible-mode/v1", KeyURL: "https://bailian.console.aliyun.com/", Icon: "qwen", Group: "cn", Desc: "Qwen 系列，阿里云百炼", DescEn: "Qwen family via Alibaba Model Studio"},
	{ID: "volcengine", Name: "火山引擎（豆包）", NameEn: "Volcengine (Doubao)", API: APIOpenAI, BaseURL: "https://ark.cn-beijing.volces.com/api/v3", KeyURL: "https://console.volcengine.com/ark/region:ark+cn-beijing/apiKey", Icon: "volcengine", Group: "cn", Desc: "豆包与托管的开源模型", DescEn: "Doubao & hosted open models",
		ModelHint: "模型 ID（如 doubao-seed-…）或推理接入点 ID（ep-…）", ModelHintEn: "Model ID (e.g. doubao-seed-…) or endpoint ID (ep-…)"},
	{ID: "minimax", Name: "MiniMax", API: APIOpenAI, BaseURL: "https://api.minimaxi.com/v1", KeyURL: "https://platform.minimaxi.com/user-center/basic-information/interface-key", Icon: "minimax", Group: "cn", Desc: "MiniMax 系列", DescEn: "MiniMax family"},
	{ID: "baidu", Name: "百度千帆（文心）", NameEn: "Baidu Qianfan (ERNIE)", API: APIOpenAI, BaseURL: "https://qianfan.baidubce.com/v2", KeyURL: "https://console.bce.baidu.com/iam/#/iam/apikey/list", Icon: "wenxin", Group: "cn", Desc: "文心 ERNIE 与千帆托管的模型", DescEn: "ERNIE & Qianfan hosted models",
		ModelHint: "模型 ID，如 ernie-4.5-turbo-128k", ModelHintEn: "Model ID, e.g. ernie-4.5-turbo-128k"},
	{ID: "hunyuan", Name: "腾讯混元", NameEn: "Tencent Hunyuan", API: APIOpenAI, BaseURL: "https://api.hunyuan.cloud.tencent.com/v1", KeyURL: "https://console.cloud.tencent.com/hunyuan/api-key", Icon: "hunyuan", Group: "cn", Desc: "混元系列", DescEn: "Hunyuan family",
		ModelHint: "模型 ID，如 hunyuan-turbos-latest", ModelHintEn: "Model ID, e.g. hunyuan-turbos-latest"},
	{ID: "stepfun", Name: "阶跃星辰", NameEn: "StepFun", API: APIOpenAI, BaseURL: "https://api.stepfun.com/v1", KeyURL: "https://platform.stepfun.com/interface-key", Icon: "stepfun", Group: "cn", Desc: "Step 系列，多模态", DescEn: "Step multimodal family"},
	{ID: "baichuan", Name: "百川智能", NameEn: "Baichuan", API: APIOpenAI, BaseURL: "https://api.baichuan-ai.com/v1", KeyURL: "https://platform.baichuan-ai.com/console/apikey", Icon: "baichuan", Group: "cn", Desc: "Baichuan 系列", DescEn: "Baichuan family"},
	{ID: "spark", Name: "讯飞星火", NameEn: "iFlytek Spark", API: APIOpenAI, BaseURL: "https://spark-api-open.xf-yun.com/v1", KeyURL: "https://console.xfyun.cn/services/bm4", Icon: "spark", Group: "cn", Desc: "星火系列，Key 填控制台的 APIPassword", DescEn: "Spark family (use APIPassword as the key)",
		ModelHint: "模型 ID，如 4.0Ultra、generalv3.5、lite", ModelHintEn: "Model ID, e.g. 4.0Ultra, generalv3.5, lite"},
	{ID: "xiaomi", Name: "小米 MiMo", NameEn: "Xiaomi MiMo", API: APIOpenAI, BaseURL: "https://api.xiaomimimo.com/v1", KeyURL: "https://platform.xiaomimimo.com/", Icon: "xiaomimimo", Group: "cn", Desc: "MiMo 系列，小米开放平台", DescEn: "MiMo family via Xiaomi Open Platform",
		ModelHint: "模型 ID，如 mimo-v2-flash", ModelHintEn: "Model ID, e.g. mimo-v2-flash"},
	{ID: "moonshot-intl", Name: "Kimi（国际版）", NameEn: "Kimi (Global)", API: APIOpenAI, BaseURL: "https://api.moonshot.ai/v1", KeyURL: "https://platform.moonshot.ai/console/api-keys", Icon: "kimi", Group: "cn", Desc: "Kimi 的国际站，海外账号用", DescEn: "Kimi global endpoint"},
	{ID: "zai", Name: "Z.ai（智谱国际版）", NameEn: "Z.ai (Zhipu Global)", API: APIOpenAI, BaseURL: "https://api.z.ai/api/paas/v4", KeyURL: "https://z.ai/manage-apikey/apikey-list", Icon: "zai", Group: "cn", Desc: "GLM 系列的国际站", DescEn: "GLM global endpoint"},
	{ID: "qwen-intl", Name: "Qwen（阿里云国际版）", NameEn: "Qwen (Global)", API: APIOpenAI, BaseURL: "https://dashscope-intl.aliyuncs.com/compatible-mode/v1", KeyURL: "https://modelstudio.console.alibabacloud.com/", Icon: "qwen", Group: "cn", Desc: "Model Studio 国际站", DescEn: "Alibaba Model Studio global endpoint"},
	{ID: "minimax-intl", Name: "MiniMax（国际版）", NameEn: "MiniMax (Global)", API: APIOpenAI, BaseURL: "https://api.minimax.io/v1", KeyURL: "https://www.minimax.io/platform/user-center/basic-information/interface-key", Icon: "minimax", Group: "cn", Desc: "MiniMax 的国际站", DescEn: "MiniMax global endpoint"},
	// aggregators and inference platforms
	{ID: "openrouter", Name: "OpenRouter", API: APIOpenAI, BaseURL: "https://openrouter.ai/api/v1", KeyURL: "https://openrouter.ai/keys", Icon: "openrouter", Group: "platform", Desc: "一个 Key 用数百个模型", DescEn: "Hundreds of models behind one key"},
	{ID: "siliconflow", Name: "SiliconFlow（硅基流动）", NameEn: "SiliconFlow", API: APIOpenAI, BaseURL: "https://api.siliconflow.cn/v1", KeyURL: "https://cloud.siliconflow.cn/account/ak", Icon: "siliconcloud", Group: "platform", Desc: "开源模型推理，国内访问快", DescEn: "Fast open-model inference platform"},
	{ID: "groq", Name: "Groq", API: APIOpenAI, BaseURL: "https://api.groq.com/openai/v1", KeyURL: "https://console.groq.com/keys", Icon: "groq", Group: "platform", Desc: "推理极快的开源模型", DescEn: "Ultra-fast open-model inference"},
	{ID: "together", Name: "Together AI", API: APIOpenAI, BaseURL: "https://api.together.xyz/v1", KeyURL: "https://api.together.ai/settings/api-keys", Icon: "together", Group: "platform", Desc: "开源模型推理与微调", DescEn: "Open-model inference & fine-tuning"},
	{ID: "fireworks", Name: "Fireworks AI", API: APIOpenAI, BaseURL: "https://api.fireworks.ai/inference/v1", KeyURL: "https://fireworks.ai/account/api-keys", Icon: "fireworks", Group: "platform", Desc: "开源模型推理，速度快", DescEn: "Low-latency open-model inference"},
	{ID: "deepinfra", Name: "DeepInfra", API: APIOpenAI, BaseURL: "https://api.deepinfra.com/v1/openai", KeyURL: "https://deepinfra.com/dash/api_keys", Icon: "deepinfra", Group: "platform", Desc: "按量计费的开源模型", DescEn: "Pay-as-you-go open models"},
	{ID: "cerebras", Name: "Cerebras", API: APIOpenAI, BaseURL: "https://api.cerebras.ai/v1", KeyURL: "https://cloud.cerebras.ai/", Icon: "cerebras", Group: "platform", Desc: "晶圆级芯片，输出速度极快", DescEn: "Wafer-scale chips, extreme token speed"},
	{ID: "sambanova", Name: "SambaNova", API: APIOpenAI, BaseURL: "https://api.sambanova.ai/v1", KeyURL: "https://cloud.sambanova.ai/apis", Icon: "sambanova", Group: "platform", Desc: "高速推理的开源模型", DescEn: "High-speed open-model inference"},
	{ID: "nebius", Name: "Nebius AI Studio", API: APIOpenAI, BaseURL: "https://api.studio.nebius.com/v1", KeyURL: "https://studio.nebius.com/settings/api-keys", Icon: "nebius", Group: "platform", Desc: "开源模型推理", DescEn: "Open-model inference studio"},
	{ID: "novita", Name: "Novita AI", API: APIOpenAI, BaseURL: "https://api.novita.ai/v3/openai", KeyURL: "https://novita.ai/settings/key-management", Icon: "novita", Group: "platform", Desc: "开源模型推理，价格低", DescEn: "Budget-friendly open-model inference"},
	{ID: "hyperbolic", Name: "Hyperbolic", API: APIOpenAI, BaseURL: "https://api.hyperbolic.xyz/v1", KeyURL: "https://app.hyperbolic.xyz/settings", Icon: "hyperbolic", Group: "platform", Desc: "开源模型推理", DescEn: "Open-model inference"},
	{ID: "nvidia", Name: "NVIDIA NIM", API: APIOpenAI, BaseURL: "https://integrate.api.nvidia.com/v1", KeyURL: "https://build.nvidia.com/", Icon: "nvidia", Group: "platform", Desc: "NVIDIA 托管的模型，有免费额度", DescEn: "NVIDIA-hosted models with free tier"},
	{ID: "huggingface", Name: "Hugging Face", API: APIOpenAI, BaseURL: "https://router.huggingface.co/v1", KeyURL: "https://huggingface.co/settings/tokens", Icon: "huggingface", Group: "platform", Desc: "Inference Providers，一个 Token 用多家", DescEn: "Inference Providers across vendors"},
	{ID: "github-models", Name: "GitHub Models", API: APIOpenAI, BaseURL: "https://models.github.ai/inference", KeyURL: "https://github.com/settings/personal-access-tokens", Icon: "github", Group: "platform", Desc: "用 GitHub Token 试用主流模型", DescEn: "Try major models with a GitHub token",
		ModelHint: "模型 ID，如 openai/gpt-4.1、meta/llama-4-scout-17b-16e-instruct", ModelHintEn: "Model ID, e.g. openai/gpt-4.1, meta/llama-4-scout-17b-16e-instruct"},
	{ID: "vercel", Name: "Vercel AI Gateway", API: APIOpenAI, BaseURL: "https://ai-gateway.vercel.sh/v1", KeyURL: "https://vercel.com/dashboard", Icon: "vercel", Group: "platform", Desc: "一个 Key 用多家模型", DescEn: "Multi-provider gateway behind one key"},
	{ID: "modelscope", Name: "魔搭 ModelScope", NameEn: "ModelScope", API: APIOpenAI, BaseURL: "https://api-inference.modelscope.cn/v1", KeyURL: "https://modelscope.cn/my/myaccesstoken", Icon: "modelscope", Group: "platform", Desc: "阿里魔搭社区的推理 API", DescEn: "Alibaba ModelScope inference API"},
	{ID: "ppio", Name: "PPIO 派欧云", NameEn: "PPIO Cloud", API: APIOpenAI, BaseURL: "https://api.ppinfra.com/v3/openai", KeyURL: "https://ppinfra.com/settings/key-management", Icon: "ppio", Group: "platform", Desc: "国内开源模型推理", DescEn: "Open-model cloud inference"},
	{ID: "qiniu", Name: "七牛云 AI", NameEn: "Qiniu Cloud AI", API: APIOpenAI, BaseURL: "https://api.qnaigc.com/v1", KeyURL: "https://portal.qiniu.com/ai-inference/api-key", Icon: "qiniu", Group: "platform", Desc: "国内模型推理", DescEn: "Cloud model inference"},
	{ID: "infinigence", Name: "无问芯穹", NameEn: "Infinigence AI", API: APIOpenAI, BaseURL: "https://cloud.infini-ai.com/maas/v1", KeyURL: "https://cloud.infini-ai.com/iam/secret/key", Icon: "infinigence", Group: "platform", Desc: "国内模型推理", DescEn: "Cloud model inference"},
	{ID: "giteeai", Name: "模力方舟（Gitee AI）", NameEn: "Gitee AI", API: APIOpenAI, BaseURL: "https://ai.gitee.com/v1", KeyURL: "https://ai.gitee.com/dashboard/settings/tokens", Icon: "giteeai", Group: "platform", Desc: "国内开源模型推理", DescEn: "Open-model inference platform"},
	{ID: "aihubmix", Name: "AiHubMix", API: APIOpenAI, BaseURL: "https://aihubmix.com/v1", KeyURL: "https://aihubmix.com/token", Icon: "aihubmix", Group: "platform", Desc: "一个 Key 用多家模型", DescEn: "Multi-provider API gateway"},
	{ID: "ai302", Name: "302.AI", API: APIOpenAI, BaseURL: "https://api.302.ai/v1", KeyURL: "https://dash.302.ai/apis/list", Icon: "ai302", Group: "platform", Desc: "一个 Key 用多家模型", DescEn: "Multi-provider API gateway"},
}

func presetByID(id string) (Preset, bool) {
	for _, p := range Presets {
		if p.ID == id {
			return p, true
		}
	}
	return Preset{}, false
}

var (
	idRe    = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,31}$`)
	iconRe  = regexp.MustCompile(`^([a-z0-9-]{1,40})?$`)
	modelRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:/@+-]{0,159}$`)
)

// Service is the `providers` service.
type Service struct {
	c    *kernel.Context
	path string
	llms *llm.Registry

	mu    sync.Mutex
	items map[string]Provider
	live  map[string]*kernel.Context
	errs  map[string]string

	switches *switchStore // see switches.go
}

func (s *Service) creds() (*credentials.Service, error) {
	cs, ok := kernel.Lookup[*credentials.Service](s.c, credentials.ServiceKey)
	if !ok {
		return nil, errors.New("the credentials service is not available; cannot store API keys")
	}
	return cs, nil
}

func keyRef(id string) string { return "vault:crewbase/provider-" + id }

func (s *Service) bindKey(id, apiKey, ref string) (string, error) {
	cs, err := s.creds()
	if err != nil {
		return "", err
	}
	if apiKey != "" {
		dst := keyRef(id)
		if err := cs.Set(dst, apiKey); err != nil {
			return "", fmt.Errorf("store API key: %w", err)
		}
		return dst, nil
	}
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return "", nil
	}
	if strings.HasPrefix(ref, "env:") {
		if _, err := cs.Resolve(context.Background(), ref); err != nil {
			return "", fmt.Errorf("resolve %s: %w", ref, err)
		}
		return ref, nil
	}
	if strings.HasPrefix(ref, "vault:") {
		dst := keyRef(id)
		if ref == dst {
			if _, err := cs.Resolve(context.Background(), ref); err != nil {
				return "", fmt.Errorf("resolve %s: %w", ref, err)
			}
			return dst, nil
		}
		val, err := cs.Resolve(context.Background(), ref)
		if err != nil {
			return "", fmt.Errorf("resolve %s: %w", ref, err)
		}
		if err := cs.Set(dst, val); err != nil {
			return "", fmt.Errorf("store API key: %w", err)
		}
		return dst, nil
	}
	return "", errors.New("keyRef must start with vault: or env:")
}

// adapter builds the llm adapter for p (not registered).
func (s *Service) adapter(ctx *kernel.Context, p Provider) (llm.Adapter, error) {
	switch p.API {
	case APIAnthropic:
		return anthropic.New(ctx, anthropic.ProviderConfig{ID: p.ID, BaseURL: p.BaseURL, APIKeyRef: p.KeyRef, Models: specsAnthropic(p.Models), TimeoutConfig: p.TimeoutConfig}), nil
	case APIGemini:
		return gemini.New(ctx, gemini.ProviderConfig{ID: p.ID, BaseURL: p.BaseURL, APIKeyRef: p.KeyRef, Models: specsGemini(p.Models, p.Kinds), TimeoutConfig: p.TimeoutConfig}), nil
	case APIOllama:
		return local.NewOllama(ctx, local.ServerConfig{ID: p.ID, BaseURL: p.BaseURL, APIKeyRef: p.KeyRef, TimeoutConfig: p.TimeoutConfig}), nil
	default:
		pc := openai.ProviderConfig{ID: p.ID, BaseURL: p.BaseURL, APIKeyRef: p.KeyRef, Responses: openai.ResponsesMode(p.Responses), TimeoutConfig: p.TimeoutConfig}
		if pr, ok := presetByID(p.Preset); ok && pr.Group == "local" {
			pc.Kind = "local"
		} else if p.KeyRef == "" && isLocalBaseURL(p.BaseURL) {
			pc.Kind = "local"
		}
		if _, ok := openai.Presets[p.Preset]; ok {
			pc.Preset = p.Preset
		}
		for _, m := range p.Models {
			pc.Models = append(pc.Models, openai.ModelSpec{ID: m, Kind: p.Kinds[m], ContextWindow: p.Windows[m]})
		}
		return openai.New(ctx, pc)
	}
}

// mount (re)registers p under a fresh context.
func (s *Service) mount(p Provider) error {
	s.unmount(p.ID)
	if _, taken := s.llms.Get(p.ID); taken {
		return fmt.Errorf("a provider %q is already configured elsewhere (e.g. in a patch file)", p.ID)
	}
	ctx := s.c.Fork("")
	a, err := s.adapter(ctx, p)
	if err == nil {
		err = s.llms.Register(ctx, a)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err != nil {
		ctx.Dispose()
		s.errs[p.ID] = err.Error()
		return err
	}
	s.live[p.ID] = ctx
	delete(s.errs, p.ID)
	return nil
}

func (s *Service) unmount(id string) {
	s.mu.Lock()
	ctx := s.live[id]
	delete(s.live, id)
	s.mu.Unlock()
	if ctx != nil {
		ctx.Dispose()
	}
}

func (s *Service) save() error {
	if s.path == "" {
		return nil
	}
	s.mu.Lock()
	list := make([]Provider, 0, len(s.items))
	for _, p := range s.items {
		list = append(list, p)
	}
	s.mu.Unlock()
	sort.Slice(list, func(i, j int) bool { return list[i].Created.Before(list[j].Created) })
	b, _ := json.MarshalIndent(list, "", "  ")
	return atomicfile.WriteFile(s.path, b, 0o600)
}

// Input of Test / Add.
type Input struct {
	ID      string   `json:"id"`
	Name    string   `json:"name"`
	Preset  string   `json:"preset"` // a Presets id, or "" for custom
	API     string   `json:"api"`
	BaseURL string   `json:"baseURL"`
	APIKey  string   `json:"apiKey"`           // write-only; never echoed or stored in config
	KeyRef  string   `json:"keyRef,omitempty"` // optional vault:... or env:... credential reference
	Models  []string `json:"models"`
	// Kinds: see Provider.Kinds.
	Kinds map[string]string `json:"kinds,omitempty"`
	Icon  string            `json:"icon"`
	// Responses: see Provider.Responses (custom OpenAI-compatible only).
	Responses string `json:"responses,omitempty"`
}

func (in *Input) normalize() error {
	if pr, ok := presetByID(in.Preset); ok {
		if in.API == "" {
			in.API = pr.API
		}
		if in.BaseURL == "" {
			in.BaseURL = pr.BaseURL
		}
		if in.ID == "" {
			in.ID = pr.ID
		}
		if in.Name == "" {
			in.Name = pr.Name
		}
		if in.Icon == "" {
			in.Icon = pr.Icon
		}
	}
	if !iconRe.MatchString(in.Icon) {
		return errors.New("icon must be an icon key")
	}
	if len(in.Models) > 200 {
		return errors.New("too many models")
	}
	for i, m := range in.Models {
		in.Models[i] = strings.TrimSpace(m)
		if !modelRe.MatchString(in.Models[i]) {
			return fmt.Errorf("invalid model id %q", m)
		}
	}
	for m, k := range in.Kinds {
		switch k {
		case llm.KindChat, llm.KindImage, llm.KindVideo, llm.KindEmbedding:
		default:
			return fmt.Errorf("model kind must be chat, image, video or embedding (got %q)", k)
		}
		if !slices.Contains(in.Models, m) {
			return fmt.Errorf("model %q is marked %s but not in the model list", m, k)
		}
	}
	if in.API == "" {
		in.API = APIOpenAI
	}
	switch in.API {
	case APIOpenAI, APIAnthropic, APIGemini, APIOllama:
	default:
		return fmt.Errorf("unknown api %q", in.API)
	}
	in.Responses = strings.ToLower(strings.TrimSpace(in.Responses))
	switch in.Responses {
	case "", string(openai.ResponsesAuto), string(openai.ResponsesAlways), string(openai.ResponsesNever):
	default:
		return fmt.Errorf("responses must be auto, always or never (got %q)", in.Responses)
	}
	if in.API != APIOpenAI || in.Preset != "" {
		in.Responses = "" // presets keep the protocol their adapter knows
	}
	in.ID = strings.ToLower(strings.TrimSpace(in.ID))
	if !idRe.MatchString(in.ID) {
		return errors.New("id must be lower-case letters, digits and dashes (max 32)")
	}
	in.BaseURL = strings.TrimRight(strings.TrimSpace(in.BaseURL), "/")
	if in.BaseURL != "" && !strings.HasPrefix(in.BaseURL, "https://") && !isLocalBaseURL(in.BaseURL) {
		return errors.New("base URL must use https (http is only allowed for localhost or private network)")
	}
	return nil
}

// isLocalBaseURL reports whether raw is an http(s) URL pointing to loopback
// or a private LAN host (e.g. local Ollama / oMLX / GPUStack / llama.cpp).
func isLocalBaseURL(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") {
		return false
	}
	host := strings.ToLower(u.Hostname())
	if host == "localhost" || host == "127.0.0.1" || host == "::1" || strings.HasSuffix(host, ".local") {
		return true
	}
	if ip := net.ParseIP(host); ip != nil {
		return ip.IsLoopback() || ip.IsPrivate()
	}
	return false
}

func isKeyOptional(preset, baseURL string) bool {
	if pr, ok := presetByID(preset); ok && pr.OptionalKey {
		return true
	}
	return isLocalBaseURL(baseURL)
}

// TestResult reports a connection test.
type TestResult struct {
	OK        bool            `json:"ok"`
	LatencyMs int64           `json:"latencyMs"`
	Models    []llm.ModelInfo `json:"models"`
	Error     string          `json:"error,omitempty"`
	// ManualModels: the key was not refused but the model list is not
	// available; model ids may be entered by hand.
	ManualModels bool `json:"manualModels,omitempty"`
}

// Test builds a temporary adapter with the given key and lists models.
// Nothing is stored; the key is held in a throwaway in-memory credential.
func (s *Service) Test(ctx context.Context, in Input) TestResult {
	if err := in.normalize(); err != nil {
		return TestResult{Error: err.Error(), Models: []llm.ModelInfo{}}
	}
	tctx := s.c.Fork("")
	defer tctx.Dispose()
	p := Provider{ID: in.ID, API: in.API, Preset: in.Preset, BaseURL: in.BaseURL}
	var temp string
	if in.APIKey != "" {
		cs, err := s.creds()
		if err != nil {
			return TestResult{Error: err.Error(), Models: []llm.ModelInfo{}}
		}
		temp = fmt.Sprintf("mem:provider-test-%s-%d", in.ID, time.Now().UnixNano())
		if err := cs.Set(temp, in.APIKey); err != nil {
			return TestResult{Error: err.Error(), Models: []llm.ModelInfo{}}
		}
		defer cs.Delete(temp)
		p.KeyRef = temp
	} else if ref := strings.TrimSpace(in.KeyRef); ref != "" {
		cs, err := s.creds()
		if err != nil {
			return TestResult{Error: err.Error(), Models: []llm.ModelInfo{}}
		}
		if !strings.HasPrefix(ref, "vault:") && !strings.HasPrefix(ref, "env:") {
			return TestResult{Error: "keyRef must start with vault: or env:", Models: []llm.ModelInfo{}}
		}
		if _, err := cs.Resolve(ctx, ref); err != nil {
			return TestResult{Error: fmt.Sprintf("resolve %s: %v", ref, err), Models: []llm.ModelInfo{}}
		}
		p.KeyRef = ref
	} else if cur, ok := s.Get(in.ID); ok {
		p.KeyRef = cur.KeyRef // re-test an existing provider with its stored key
	}
	a, err := s.adapter(tctx, p)
	if err != nil {
		return TestResult{Error: err.Error(), Models: []llm.ModelInfo{}}
	}
	t0 := time.Now()
	cctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	ms, err := a.Models(cctx)
	res := TestResult{LatencyMs: time.Since(t0).Milliseconds(), Models: []llm.ModelInfo{}}
	if err != nil {
		res.Error = scrub(err.Error(), in.APIKey)
		// Some endpoints (Volcengine Ark, many gateways) cannot list
		// models; anything but a refused key lets the person type ids.
		res.ManualModels = llm.KindOf(err) != llm.ErrAuth && ctx.Err() == nil
		return res
	}
	sort.Slice(ms, func(i, j int) bool { return ms[i].ID < ms[j].ID })
	res.OK, res.Models = true, s.describe(in.ID, ms)
	return res
}

// describe fills in catalog metadata (context, price) for the model
// checklist, and the catalog's kind for ids the listing does not classify,
// so image / video models are pre-marked when added.
func (s *Service) describe(provider string, ms []llm.ModelInfo) []llm.ModelInfo {
	for i, m := range ms {
		if m.Kind != "" {
			continue
		}
		if e, ok := s.llms.Lookup(m.ID); ok && (e.Kind == llm.KindImage || e.Kind == llm.KindVideo || e.Kind == llm.KindEmbedding) {
			ms[i].Kind, ms[i].ContextWindow, ms[i].ContextEstimated = e.Kind, 0, false
		}
	}
	return s.llms.Enrich(provider, ms)
}

func scrub(msg, secret string) string {
	if len(secret) >= 6 {
		msg = strings.ReplaceAll(msg, secret, "[redacted]")
	}
	return msg
}

// Add stores the key in the vault, persists the provider and registers
// it. Adding an existing id updates it.
func (s *Service) Add(in Input) (Provider, error) {
	if err := in.normalize(); err != nil {
		return Provider{}, err
	}
	prev, exists := s.Get(in.ID)
	p := Provider{ID: in.ID, Name: in.Name, API: in.API, Preset: in.Preset, BaseURL: in.BaseURL, Models: in.Models, Kinds: in.Kinds, Icon: in.Icon, Responses: in.Responses, Created: time.Now().UTC()}
	if exists {
		p.Created, p.KeyRef = prev.Created, prev.KeyRef
	}
	if in.APIKey != "" || strings.TrimSpace(in.KeyRef) != "" {
		bound, err := s.bindKey(p.ID, in.APIKey, in.KeyRef)
		if err != nil {
			return Provider{}, err
		}
		p.KeyRef = bound
	}
	if p.KeyRef == "" && !isKeyOptional(p.Preset, p.BaseURL) {
		return Provider{}, errors.New("an API key is required")
	}
	if !exists {
		if _, taken := s.llms.Get(p.ID); taken {
			return Provider{}, fmt.Errorf("a provider %q already exists", p.ID)
		}
	}
	s.mu.Lock()
	s.items[p.ID] = p
	s.mu.Unlock()
	if err := s.save(); err != nil {
		return p, err
	}
	if err := s.mount(p); err != nil {
		return p, err
	}
	s.learnWindows(p.ID)
	return p, nil
}

// learnWindows records, in the background, the context windows the
// provider's listing reports for its chosen models (OpenAI-compatible APIs
// report them; a guessed or missing window is not recorded, the catalog
// fills it). A failure changes nothing.
func (s *Service) learnWindows(id string) {
	s.c.Go(func(ctx context.Context) {
		p, ok := s.Get(id)
		if !ok || p.API == APIAnthropic || p.API == APIGemini || len(p.Models) == 0 {
			return
		}
		tctx := s.c.Fork("")
		defer tctx.Dispose()
		ad, err := s.adapter(tctx, Provider{ID: p.ID, API: p.API, Preset: p.Preset, BaseURL: p.BaseURL, KeyRef: p.KeyRef})
		if err != nil {
			return
		}
		f, ok := ad.(interface {
			FetchModels(context.Context) ([]llm.ModelInfo, error)
		})
		if !ok {
			return
		}
		lctx, cancel := context.WithTimeout(ctx, 20*time.Second)
		defer cancel()
		ms, err := f.FetchModels(lctx)
		if err != nil {
			return
		}
		got := map[string]int{}
		for _, m := range ms {
			if m.ContextWindow > 0 && !m.ContextEstimated && slices.Contains(p.Models, m.ID) {
				got[m.ID] = m.ContextWindow
			}
		}
		s.mu.Lock()
		cur, ok := s.items[id]
		if !ok || maps.Equal(cur.Windows, got) || (len(got) == 0 && len(cur.Windows) == 0) {
			s.mu.Unlock()
			return
		}
		if len(got) == 0 {
			got = nil
		}
		cur.Windows = got
		s.items[id] = cur
		s.mu.Unlock()
		if s.save() == nil {
			_ = s.mount(cur)
		}
	})
}

// Patch edits an added provider; nil fields are left as they are.
type Patch struct {
	Name    *string `json:"name"`
	Icon    *string `json:"icon"`
	BaseURL *string `json:"baseURL"`
	// APIKey replaces the stored key; "" keeps the one in the vault unless KeyRef is supplied.
	APIKey string    `json:"apiKey"`
	KeyRef string    `json:"keyRef,omitempty"`
	Models *[]string `json:"models"`
	// Kinds replaces the per-model kind marks (with Models or alone).
	Kinds *map[string]string `json:"kinds"`
	// Responses: see Provider.Responses.
	Responses *string `json:"responses"`
}

// Update edits provider id (name, icon, base URL, key, models, kinds)
// and re-mounts it at once. Its id, API and preset do not change.
func (s *Service) Update(id string, pt Patch) (Provider, error) {
	cur, ok := s.Get(id)
	if !ok {
		return Provider{}, errNotFound
	}
	in := Input{ID: cur.ID, Name: cur.Name, Preset: cur.Preset, API: cur.API, BaseURL: cur.BaseURL,
		Models: append([]string(nil), cur.Models...), Kinds: map[string]string{}, Icon: cur.Icon, Responses: cur.Responses}
	for m, k := range cur.Kinds {
		in.Kinds[m] = k
	}
	if pt.Name != nil {
		in.Name = strings.TrimSpace(*pt.Name)
	}
	if pt.Icon != nil {
		in.Icon = *pt.Icon
	}
	if pt.BaseURL != nil {
		in.BaseURL = *pt.BaseURL
		if strings.TrimSpace(in.BaseURL) == "" {
			if pr, ok := presetByID(cur.Preset); ok {
				in.BaseURL = pr.BaseURL
			} else {
				return Provider{}, errors.New("a base URL is required")
			}
		}
	}
	if pt.Models != nil {
		in.Models = append([]string{}, (*pt.Models)...)
		for m := range in.Kinds { // marks of removed models go
			if !slices.Contains(in.Models, strings.TrimSpace(m)) {
				delete(in.Kinds, m)
			}
		}
	}
	if pt.Kinds != nil {
		in.Kinds = *pt.Kinds
	}
	if pt.Responses != nil {
		in.Responses = *pt.Responses
	}
	if len(in.Name) > 80 {
		return Provider{}, errors.New("name too long")
	}
	if err := in.normalize(); err != nil {
		return Provider{}, err
	}
	if len(in.Kinds) == 0 {
		in.Kinds = nil
	}
	p := cur
	p.Name, p.Icon, p.BaseURL, p.Models, p.Kinds, p.Responses = in.Name, in.Icon, in.BaseURL, in.Models, in.Kinds, in.Responses
	if pt.APIKey != "" || strings.TrimSpace(pt.KeyRef) != "" {
		bound, err := s.bindKey(p.ID, pt.APIKey, pt.KeyRef)
		if err != nil {
			return Provider{}, err
		}
		p.KeyRef = bound
	}
	s.mu.Lock()
	s.items[p.ID] = p
	s.mu.Unlock()
	if err := s.save(); err != nil {
		return p, err
	}
	if err := s.mount(p); err != nil {
		return p, err
	}
	s.learnWindows(p.ID)
	return p, nil
}

var errNotFound = errors.New("provider not found")

// Remove unregisters a provider and deletes its stored key.
func (s *Service) Remove(id string) error {
	p, ok := s.Get(id)
	if !ok {
		return fmt.Errorf("provider %s not found", id)
	}
	s.unmount(id)
	s.mu.Lock()
	delete(s.items, id)
	delete(s.errs, id)
	s.mu.Unlock()
	if cs, err := s.creds(); err == nil && (p.KeyRef == keyRef(id) || p.KeyRef == "keychain:crewbase/provider-"+id) {
		_ = cs.Delete(p.KeyRef)
	}
	return s.save()
}

// Get returns a user-added provider.
func (s *Service) Get(id string) (Provider, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	p, ok := s.items[id]
	return p, ok
}

// View is a provider as the UI sees it (no secrets).
type View struct {
	Provider
	Masked string `json:"masked,omitempty"`
	Active bool   `json:"active"`
	Error  string `json:"error,omitempty"`
}

// List returns user-added providers.
func (s *Service) List() []View {
	cs, _ := s.creds()
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []View{}
	for _, p := range s.items {
		v := View{Provider: p, Active: s.live[p.ID] != nil, Error: s.errs[p.ID]}
		if cs != nil && p.KeyRef != "" {
			v.Masked = cs.Describe(p.KeyRef).Masked
		}
		out = append(out, v)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Created.Before(out[j].Created) })
	return out
}

func specsAnthropic(ids []string) []anthropic.ModelSpec {
	var out []anthropic.ModelSpec
	for _, m := range ids {
		out = append(out, anthropic.ModelSpec{ID: m})
	}
	return out
}

func specsGemini(ids []string, kinds map[string]string) []gemini.ModelSpec {
	var out []gemini.ModelSpec
	for _, m := range ids {
		out = append(out, gemini.ModelSpec{ID: m, Kind: kinds[m]})
	}
	return out
}

// Config of the plugin.
type Config struct {
	Dir string `json:"dir"`
}

// Plugin manages user-added providers.
var Plugin = kernel.Register(kernel.Spec{
	Name:        "@crewbase/providers",
	Inject:      []string{llm.ServiceKey},
	Optional:    []string{credentials.ServiceKey},
	Description: "Model providers added from the UI, applied without a restart.",
	Apply: func(c *kernel.Context) error {
		cfg, err := kernel.Decode[Config](c)
		if err != nil {
			return err
		}
		s := &Service{c: c, llms: kernel.Use[*llm.Registry](c, llm.ServiceKey), items: map[string]Provider{}, live: map[string]*kernel.Context{}, errs: map[string]string{}}
		if cfg.Dir != "" {
			if err := os.MkdirAll(cfg.Dir, 0o700); err != nil {
				return err
			}
			s.path = filepath.Join(cfg.Dir, "providers.json")
			if b, err := os.ReadFile(s.path); err == nil {
				var list []Provider
				if err := json.Unmarshal(b, &list); err != nil {
					return fmt.Errorf("providers.json: %w", err)
				}
				for _, p := range list {
					s.items[p.ID] = p
				}
			}
		}
		swPath := ""
		if cfg.Dir != "" {
			swPath = filepath.Join(cfg.Dir, switchesFile)
		}
		if s.switches, err = loadSwitches(swPath); err != nil {
			c.Log().Warn("model switches not read; all models are on", "err", err)
			s.switches = &switchStore{path: swPath, off: map[string][]string{}}
		}
		for _, p := range s.List() {
			if err := s.mount(p.Provider); err != nil {
				c.Log().Warn("provider not mounted", "provider", p.ID, "err", err)
			}
		}
		s.llms.SetSwitches(c, s)
		return c.Provide(ServiceKey, s)
	},
})

// APIPlugin exposes the service on the gateway (a separate plugin so it
// waits for the gateway, which loads after the base bundle).
var APIPlugin = kernel.Register(kernel.Spec{
	Name:        "@crewbase/providers-api",
	Inject:      []string{gateway.ServiceKey, ServiceKey},
	Description: "Remote methods for user-added model providers.",
	Apply: func(c *kernel.Context) error {
		registerAPI(c, kernel.Use[*gateway.Gateway](c, gateway.ServiceKey), kernel.Use[*Service](c, ServiceKey))
		return nil
	},
})

func registerAPI(c *kernel.Context, g *gateway.Gateway, s *Service) {
	g.Handle(c, gateway.Route{Method: "GET", Path: "/api/providers",
		Handle: func(context.Context, *gateway.Request) (any, error) {
			return map[string]any{"providers": s.List(), "presets": Presets}, nil
		}})
	g.Handle(c, gateway.Route{Method: "POST", Path: "/api/providers/test",
		Handle: func(ctx context.Context, r *gateway.Request) (any, error) {
			var in Input
			if err := r.Decode(&in); err != nil {
				return nil, err
			}
			return s.Test(ctx, in), nil
		}})
	g.Handle(c, gateway.Route{Method: "POST", Path: "/api/providers/{id}/check",
		Handle: func(ctx context.Context, r *gateway.Request) (any, error) {
			var in CheckInput
			if len(r.Body) > 0 {
				if err := r.Decode(&in); err != nil {
					return nil, err
				}
			}
			res, err := s.Check(ctx, r.Params["id"], in)
			if errors.Is(err, errNotFound) {
				return nil, gateway.NotFound()
			}
			if err != nil {
				return nil, err
			}
			return res, nil
		}})
	g.Handle(c, gateway.Route{Method: "POST", Path: "/api/providers",
		Handle: func(_ context.Context, r *gateway.Request) (any, error) {
			var in Input
			if err := r.Decode(&in); err != nil {
				return nil, err
			}
			p, err := s.Add(in)
			if err != nil {
				return nil, gateway.BadRequest("%s", scrub(err.Error(), in.APIKey))
			}
			for _, v := range s.List() {
				if v.ID == p.ID {
					return v, nil
				}
			}
			return p, nil
		}})
	g.Handle(c, gateway.Route{Method: "PATCH", Path: "/api/providers/{id}",
		Handle: func(_ context.Context, r *gateway.Request) (any, error) {
			var pt Patch
			if err := r.Decode(&pt); err != nil {
				return nil, err
			}
			p, err := s.Update(r.Params["id"], pt)
			if errors.Is(err, errNotFound) {
				return nil, gateway.NotFound()
			}
			if err != nil {
				return nil, gateway.BadRequest("%s", scrub(err.Error(), pt.APIKey))
			}
			for _, v := range s.List() {
				if v.ID == p.ID {
					return v, nil
				}
			}
			return p, nil
		}})
	// magpie (auto-detected): every model it lists, and which are enabled.
	magpieD := func() (*magpie.Discovery, error) {
		d, ok := kernel.Lookup[*magpie.Discovery](c, magpie.ServiceKey)
		if !ok {
			return nil, gateway.NotFound()
		}
		return d, nil
	}
	g.Handle(c, gateway.Route{Method: "GET", Path: "/api/providers/magpie/models",
		Handle: func(context.Context, *gateway.Request) (any, error) {
			d, err := magpieD()
			if err != nil {
				return nil, err
			}
			ch := d.Choice()
			ch.Models = s.llms.Enrich(magpie.ProviderID, ch.Models)
			return ch, nil
		}})
	g.Handle(c, gateway.Route{Method: "PUT", Path: "/api/providers/magpie/models",
		Handle: func(_ context.Context, r *gateway.Request) (any, error) {
			d, err := magpieD()
			if err != nil {
				return nil, err
			}
			var body struct {
				Enabled *[]string `json:"enabled"` // null = all
			}
			if err := r.Decode(&body); err != nil {
				return nil, err
			}
			var ids []string
			if body.Enabled != nil {
				ids = append([]string{}, (*body.Enabled)...)
				if len(ids) > 2000 {
					return nil, gateway.BadRequest("too many models")
				}
			}
			if err := d.SetEnabled(ids); err != nil {
				return nil, err
			}
			ch := d.Choice()
			ch.Models = s.llms.Enrich(magpie.ProviderID, ch.Models)
			return ch, nil
		}})
	// per-model switches of any provider (see switches.go)
	switches := func(ctx context.Context, provider string) (any, error) {
		ms, err := s.ModelSwitches(ctx, provider)
		if errors.Is(err, errNotFound) {
			return nil, gateway.NotFound()
		}
		if err != nil {
			return nil, err
		}
		if ms == nil {
			ms = []llm.ModelInfo{}
		}
		return map[string]any{"provider": provider, "models": ms}, nil
	}
	g.Handle(c, gateway.Route{Method: "GET", Path: "/api/models/{provider}/switches",
		Handle: func(ctx context.Context, r *gateway.Request) (any, error) {
			return switches(ctx, r.Params["provider"])
		}})
	g.Handle(c, gateway.Route{Method: "PUT", Path: "/api/models/{provider}/switches",
		Handle: func(ctx context.Context, r *gateway.Request) (any, error) {
			var body struct {
				Model   string `json:"model"`
				Enabled bool   `json:"enabled"`
			}
			if err := r.Decode(&body); err != nil {
				return nil, err
			}
			err := s.SetModelEnabled(ctx, r.Params["provider"], body.Model, body.Enabled)
			switch {
			case errors.Is(err, errNotFound):
				return nil, gateway.NotFound()
			case errors.Is(err, errLastModel):
				return nil, gateway.BadRequest("%s", err.Error())
			case err != nil:
				return nil, err
			}
			return switches(ctx, r.Params["provider"])
		}})
	g.Handle(c, gateway.Route{Method: "DELETE", Path: "/api/providers/{id}",
		Handle: func(_ context.Context, r *gateway.Request) (any, error) {
			if err := s.Remove(r.Params["id"]); err != nil {
				return nil, gateway.NotFound()
			}
			return nil, nil
		}})
}

// KeyRefFor returns the key reference of the first provider made from
// preset (e.g. "deepseek", or a custom provider on host) that has a key,
// for features that call the vendor's other APIs with the same key.
func (s *Service) KeyRefFor(preset, host string) (string, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var best *Provider
	for _, p := range s.items {
		match := p.Preset == preset || (host != "" && strings.Contains(strings.ToLower(p.BaseURL), "://"+host))
		if match && p.KeyRef != "" && (best == nil || p.Created.Before(best.Created)) {
			p := p
			best = &p
		}
	}
	if best == nil {
		return "", false
	}
	return best.KeyRef, true
}

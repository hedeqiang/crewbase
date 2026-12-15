package brief

import (
	"context"
	"errors"
	"strings"

	"github.com/hedeqiang/crewbase/core/llm"
)

// Suggest lets the local model prioritize one investigation. Only a known
// option may reach the draft. The model cannot rewrite counts or invent a cause.
func Suggest(ctx context.Context, adapter llm.Adapter, model string, facts string) (string, error) {
	return choose(ctx, adapter, model, facts, false)
}

func SuggestMetric(ctx context.Context, adapter llm.Adapter, model, facts string) (string, error) {
	return choose(ctx, adapter, model, facts, true)
}

func choose(ctx context.Context, adapter llm.Adapter, model, facts string, metric bool) (string, error) {
	if adapter.Kind() != "local" {
		return "", errors.New("brief requires a local model")
	}
	prompt := "/no_think 你是运营分析师。根据以下日报选择最值得优先核查的一项。只回复一个大写英文字母。\nA 对比失败原因分布\nB 核对流量和样本量变化\nC 检查各渠道占比变化\n" + facts
	if metric {
		prompt = "/no_think 根据指标日报选择一个后续核查步骤。只回复一个大写英文字母。\nA 复核变动最大的分组\nB 检查数据是否按时到齐\nC 检查各分组的样本结构变化\n" + facts
	}
	return recommend(ctx, adapter, model, prompt, metric, 128)
}

// SuggestChecklist is a separate path for opted-in Magpie gateways. It has
// no facts parameter: only a constant checklist can leave the machine.
func SuggestChecklist(ctx context.Context, adapter llm.Adapter, model string, metric bool) (string, error) {
	if adapter.ID() != "magpie" || adapter.Kind() != "gateway" {
		return "", errors.New("checklist requires Magpie")
	}
	prompt := "为日常成功率报告选一项通用的首要核查步骤。只回复一个大写字母。A 对比失败原因分布 B 核对流量和样本量变化 C 检查渠道占比变化"
	if metric {
		prompt = "为分组指标日报选择一个通用核查步骤。只回复一个大写字母。A 复核变动最大的分组 B 检查数据是否按时到齐 C 检查样本结构变化"
	}
	// Reasoning models count hidden reasoning against the output budget.
	return recommend(ctx, adapter, model, prompt, metric, 2048)
}

func recommend(ctx context.Context, adapter llm.Adapter, model, prompt string, metric bool, limit int) (string, error) {
	resp, err := adapter.Stream(ctx, llm.Request{Model: model, Messages: []llm.Message{llm.TextMessage(llm.RoleUser, prompt)}, MaxTokens: limit}, func(llm.Chunk) error { return nil })
	if err != nil {
		return "", err
	}
	action := map[string]string{
		"A": "按失败原因分组，对比两天各类失败的数量和占比。",
		"B": "按小时对比两天的样本量，检查是否缺少时段。",
		"C": "按渠道拆分样本，比较各渠道占比和成功率。",
	}[strings.TrimSpace(resp.Message.Text())]
	if metric {
		action = map[string]string{"A": "复核贡献最大的分组，区分组内变化和样本结构变化。", "B": "核对两天的分时数据是否到齐，排查延迟和漏报。", "C": "核对各分组的样本结构是否发生变化。"}[strings.TrimSpace(resp.Message.Text())]
	}
	if action == "" || resp.StopReason == "max_tokens" || len(resp.Message.ToolCalls()) > 0 {
		return "", errors.New("unrecognized recommendation")
	}
	return action, nil
}

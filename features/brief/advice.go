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
	if adapter.Kind() != "local" {
		return "", errors.New("brief requires a local model")
	}
	prompt := "/no_think 你是运营分析师。根据以下日报选择最值得优先核查的一项。只回复一个大写英文字母。\nA 对比失败原因分布\nB 核对流量和样本量变化\nC 检查各渠道占比变化\n" + facts
	resp, err := adapter.Stream(ctx, llm.Request{Model: model, Messages: []llm.Message{llm.TextMessage(llm.RoleUser, prompt)}, MaxTokens: 128}, func(llm.Chunk) error { return nil })
	if err != nil {
		return "", err
	}
	action := map[string]string{
		"A": "按失败原因分组，对比两天各类失败的数量和占比。",
		"B": "按小时对比两天的样本量，检查是否缺少时段。",
		"C": "按渠道拆分样本，比较各渠道占比和成功率。",
	}[strings.TrimSpace(resp.Message.Text())]
	if action == "" || resp.StopReason == "max_tokens" || len(resp.Message.ToolCalls()) > 0 {
		return "", errors.New("unrecognized recommendation")
	}
	return action, nil
}

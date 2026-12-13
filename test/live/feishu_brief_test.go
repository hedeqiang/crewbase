//go:build live

package live

import (
	"context"
	"testing"
	"time"

	"github.com/hedeqiang/crewbase/features/brief"
)

func TestLocalFeishuAdvice(t *testing.T) {
	_, a, obs := localAgent(t)
	facts, err := brief.Facts("支付成功率", []brief.Day{{Date: "2026-12-11", Success: 180, Total: 200}, {Date: "2026-12-12", Success: 170, Total: 200}}, time.Date(2026, 12, 13, 0, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	advice, err := brief.Suggest(ctx, obs, a.Spec().Models[0].Model, facts)
	if err != nil || advice == "" {
		t.Fatal(err)
	}
	t.Log(advice)
}

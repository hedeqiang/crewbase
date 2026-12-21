package router

import (
	"github.com/hedeqiang/crewbase/core/llm"
	"testing"
)

func TestPriceSignalRequiresVerifiedQuality(t *testing.T) {
	cheap, expensive := &llm.Pricing{Input: .1, Output: .2}, &llm.Pricing{Input: 10, Output: 30}
	if qualityAdjustment(quality{3, 1}, cheap) != 0 || qualityAdjustment(quality{4, 1}, nil) != 0 {
		t.Fatal("rewarded unproven savings")
	}
	if qualityAdjustment(quality{4, .75}, cheap) >= 0 {
		t.Fatal("low price masked failed validation")
	}
	if qualityAdjustment(quality{4, 1}, cheap) <= qualityAdjustment(quality{4, 1}, expensive) {
		t.Fatal("price did not break a tie")
	}
}

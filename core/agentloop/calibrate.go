package agentloop

import (
	"github.com/hedeqiang/crewbase/core/llm"
	"github.com/hedeqiang/crewbase/core/session"
)

// CompactRatio uses the last measured request to correct underestimation.
// Never expand the configured limit or carry calibration across compaction.
func CompactRatio(events []session.Event, id string, ref llm.ModelRef, base float64) float64 {
	actual := 0
	for i := len(events) - 1; i >= 0; i-- {
		e := events[i]
		if e.Type == session.TypeCompaction && (e.Agent == id || e.Agent == "") {
			break
		}
		if e.Agent != id {
			continue
		}
		switch e.Type {
		case session.TypeAssistantMessage:
			var m struct {
				Model llm.ModelRef
				Usage llm.Usage
			}
			if actual != 0 || e.Decode(&m) != nil || m.Model != ref || m.Usage.Estimated || m.Usage.InputTokens <= 0 {
				return base
			}
			actual = m.Usage.InputTokens
		case session.TypeStepStart:
			var st StepStart
			if actual == 0 || e.Decode(&st) != nil || st.Model != ref || st.ContextTokens < 1024 || st.ContextTokens >= actual {
				return base
			}
			return base * max(.75, float64(st.ContextTokens)/float64(actual))
		}
	}
	return base
}

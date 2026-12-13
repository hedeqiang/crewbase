package workitems

import (
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/hedeqiang/crewbase/core/agent"
)

// Attention selects actionable changes without a model call. Do not put
// message bodies, approval arguments or tool output into notifications.
func (s *Service) Attention(a *agent.Agent, now time.Time) (signals []string, summary string, err error) {
	items, err := s.List(a)
	if err != nil {
		return nil, "", err
	}
	counts := map[string]int{}
	for _, i := range items {
		group := ""
		switch i.Status {
		case "blocked", "failed", "returned", "attention":
			group = "异常或受阻"
		case "review", "reported":
			group = "待验收"
		case "approval", "authorize":
			group = "待确认"
		case "scheduled", "quiet":
			if !i.Due.IsZero() && !i.Due.Before(now) && i.Due.Before(now.Add(24*time.Hour)) {
				group = "24 小时内到期"
			}
		case "running", "doing", "active", "todo", "queued":
			if !i.Updated.IsZero() && now.Sub(i.Updated) >= 4*time.Hour {
				group = "超过 4 小时未更新"
			}
		}
		if group == "" {
			continue
		}
		counts[group]++
		signals = append(signals, fmt.Sprintf("%s/%s/%s/%d", i.Session, i.ID, i.Status, i.Updated.UnixNano()))
	}
	sort.Strings(signals)
	var lines []string
	for _, k := range []string{"待确认", "异常或受阻", "待验收", "24 小时内到期", "超过 4 小时未更新"} {
		if counts[k] > 0 {
			lines = append(lines, fmt.Sprintf("%s %d 项", k, counts[k]))
		}
	}
	return signals, strings.Join(lines, " · "), nil
}

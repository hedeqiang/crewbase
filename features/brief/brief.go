// Package brief defines the contract for a reviewed, two-day rate report.
package brief

import (
	"context"
	"errors"
	"fmt"
	"math/big"
	"regexp"
	"time"
)

type Target struct {
	Metric  string `json:"metric"`
	Gateway string `json:"gateway"`
	Chat    string `json:"chat"`
}

var metricName = regexp.MustCompile(`^[\p{L}\p{N}_-]{1,40}$`)

func (b Target) Valid() bool {
	return metricName.MatchString(b.Metric) && b.Gateway != "" && len(b.Chat) > 3 && b.Chat[:3] == "oc_"
}

type Scope struct {
	Window int `json:"window,omitempty"`
	Target
	Agent   string
	Version string
	Day     string `json:"day,omitempty"` // scheduled reporting date, empty for inbound requests
}

type Draft struct {
	Governed bool
	Scope
	Facts    string
	Evidence string
}

type QuestionResolver interface {
	ResolveQuestion(Scope, string) (Scope, error)
}

type Source interface {
	ReadBrief(ctx context.Context, scope Scope, session string, now time.Time) (Draft, error)
	BriefAllowed(scope Scope) bool
}

var (
	ErrQuiet = errors.New("未触发预警")
	ErrScope = errors.New("本群没有可用的同名简报，请核对指标名称和授权。")
	ErrData  = errors.New("数据不足或口径不符，请检查前天和昨天的数据是否完整、分母是否大于零。")
	ErrQuery = errors.New("只读查询未完成，请在桌面检查数据源和已验证的查询。")
)

type Day struct {
	Date           string
	Success, Total int64
}

// Facts uses exact fractions, including for the percentage-point change.
// Dates are calendar days in China, independent of the server's local zone.
func Facts(metric string, days []Day, now time.Time) (string, error) {
	if len(days) != 2 || !metricName.MatchString(metric) {
		return "", ErrData
	}
	a, b := days[0], days[1]
	if a.Date > b.Date {
		a, b = b, a
	}
	today := now.In(beijing)
	if a.Date != today.AddDate(0, 0, -2).Format(time.DateOnly) || b.Date != today.AddDate(0, 0, -1).Format(time.DateOnly) {
		return "", ErrData
	}
	for _, d := range days {
		if d.Total <= 0 || d.Success < 0 || d.Success > d.Total {
			return "", ErrData
		}
	}
	rate := func(d Day) *big.Rat { return new(big.Rat).Mul(big.NewRat(d.Success, d.Total), big.NewRat(100, 1)) }
	before, after := rate(a), rate(b)
	delta := new(big.Rat).Sub(after, before)
	direction := "持平"
	if delta.Sign() != 0 {
		direction = "上升"
		if delta.Sign() < 0 {
			direction = "下降"
		}
		change := delta.Abs(delta).FloatString(2)
		if change == "0.00" {
			change = "不足 0.01"
		}
		direction += " " + change + " 个百分点"
	}
	return fmt.Sprintf("**%s · 日报**\n%s（北京时间）较前一日%s\n昨日 %s%%（%d/%d）\n%s 为 %s%%（%d/%d）", metric, b.Date, direction, after.FloatString(2), b.Success, b.Total, a.Date, before.FloatString(2), a.Success, a.Total), nil
}

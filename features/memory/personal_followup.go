package memory

import (
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// A comma ends the wait: "等一下，先把结果发我" waits for nothing.
const waitFor = `等(?:待)?[^。!?？，,]{0,45}(?:回复|回信|反馈|确认|答复|审批|回调|到账|结果|上线|完成|回来)`

var (
	pendingIntent = regexp.MustCompile(`(?i)(` + waitFor + `|^(?:(?:我的|个人|新增|加一?[个条]|记一?[个条])?(?:待办|待跟进|待确认)(?:事项)?[：:， ]+\S)|(?:待办|待跟进|待确认)(?:事项)?[：:]\s*\S|还需跟进|(?:待跟进|待确认)$|(?:明天|后天|稍后|下周|今天|\d+(?:分钟|小时|天)后).{0,24}(?:跟进|再查|再看|再确认|联系|处理|复查|核对)|(?:我会|我还要|我需要).{0,25}(?:跟进|再确认|核对|提交|联系)|(?:^|\b(?:i'm|i am|we're|we are|still) )waiting (?:for|on)\b|\b(?:pending (?:approval|reply|review)|i(?:'ll| will) (?:check|follow up|submit|contact)|follow up (?:on|with|tomorrow))\b)`)
	// "今天帮我处理一下邮件" is work for this turn. It stays a follow-up
	// only when the sentence also names a later time, a wait or a reminder.
	doNow       = regexp.MustCompile(`(?i)^(?:请|麻烦|你)|帮我|帮忙|替我|给我|请你|你来|(?:要|让)你|发我|发给我|告诉我|通知我|跟我说|^(?:write|draft|send|summarize|create|generate|translate|fix|find|list|show)\b|\b(?:please|can you|could you)\b`)
	laterSignal = regexp.MustCompile(`(?i)明天|明早|明晚|后天|稍后|晚点|回头|下周|\d+\s*(?:分钟|小时|天)后|提醒|待跟进|待确认|还需跟进|\b(?:tomorrow|later|next week|remind)\b|\bin \d+ (?:minutes?|hours?|days?)\b`)
	// Waiting is the person's follow-up unless the assistant is told to
	// report back, which it does in this turn.
	waiting  = regexp.MustCompile(`(?i)` + waitFor + `|\bwaiting (?:for|on)\b`)
	handBack = regexp.MustCompile(`给我|发我|发给我|告诉我|通知我|跟我说`)
	// Unless the wait is on someone else: "等客户确认后把合同发我" is the
	// person's to chase, "等测试跑完后把结果发我" is still this turn.
	others = regexp.MustCompile(`等(?:待)?(?:客户|供应商|老板|领导|对方|甲方|乙方|同事|财务|法务|人事|银行|厂商|审批|[^。!?？，,你我后完把再]{1,12}(?:回复|回信|反馈|确认|答复|审批|签字|批准|到账))`)
	// Finished work, nouns and list headings that only look like an intent.
	spent         = regexp.MustCompile(`(?i)(?:跟进|联系|处理|复查|核对)(?:了|不上|不了|过(?:$|[^期]))|联系(?:方式|人(?:列表|信息|名单|电话))|(?:还需跟进|待跟进|待确认|待办)的|waiting (?:for|on) you\w*`)
	resolved      = regexp.MustCompile(`(?i)(?:已(?:经)?|顺利)(?:全部)?(?:解决|完成|处理好|修复|关闭|取消|搞定|办结)|(?:解决|完成|处理好|搞定|修复)了|不用再跟进|\b(?:resolved|completed|fixed|all done|no longer needed)\b`)
	notResolved   = regexp.MustCompile(`(?i)未|没有|还没|并没|尚未|还不能|别关闭|不要关闭|如果|假如|\b(?:not|never|if|unless|isn't|hasn't)\b`)
	newProgress   = regexp.MustCompile(`(?i)(?:已(?:经)?(?:回复|反馈|答复|回信|确认|到账)|(?:回复|答复|回信|反馈)了|\b(?:replied|responded|got back to me)\b)`)
	relativeDelay = regexp.MustCompile(`(?i)(?:in\s*)?(\d{1,4})\s*(minutes?|hours?|days?|分钟后|小时后|天后)`)
	chineseHour   = regexp.MustCompile(`(二十[一二三]?|十[一二三四五六七八九]?|[零一二两三四五六七八九])点(半)?`)
	clockTime     = regexp.MustCompile(`(?i)(上午|早上|下午|晚上|中午|at\s*)?([01]?\d|2[0-3])(?:[：:]([0-5]\d)|点(?:([0-5]?\d)分?)?|\s*(am|pm))`)
)

// A review time, never authority to run tools or contact another person.
// Work in the host's calendar for "tomorrow" across midnight or DST.
func reviewTime(text string, now time.Time) time.Time {
	t := chineseHour.ReplaceAllStringFunc(strings.ToLower(text), func(raw string) string {
		h, rest, _ := strings.Cut(raw, "点")
		n := 0
		for _, r := range strings.ReplaceAll(h, "两", "二") {
			if r == '十' {
				n = max(1, n) * 10
			} else {
				n += slices.Index([]rune("零一二三四五六七八九"), r)
			}
		}
		if rest == "半" {
			return strconv.Itoa(n) + ":30"
		}
		return strconv.Itoa(n) + "点"
	})
	if m := relativeDelay.FindStringSubmatch(t); m != nil {
		n, _ := strconv.Atoi(m[1])
		unit := time.Minute
		if strings.HasPrefix(m[2], "小时") || strings.HasPrefix(m[2], "hour") {
			unit = time.Hour
		}
		if strings.HasPrefix(m[2], "天") || strings.HasPrefix(m[2], "day") {
			unit = 24 * time.Hour
		}
		if d := time.Duration(n) * unit; d >= time.Minute && d <= 90*24*time.Hour {
			return now.Add(d)
		}
	}
	day := 0
	switch {
	case containsAny(t, "后天", "day after tomorrow"):
		day = 2
	case containsAny(t, "明天", "明早", "明晚", "tomorrow"):
		day = 1
	case containsAny(t, "下周", "next week"):
		day = 7
	}
	hour, minute := 9, 0
	if containsAny(t, "下午", "afternoon") {
		hour = 14
	}
	if containsAny(t, "晚上", "明晚", "evening") {
		hour = 19
	}
	if m := clockTime.FindStringSubmatch(t); m != nil {
		hour, _ = strconv.Atoi(m[2])
		minute, _ = strconv.Atoi(m[3] + m[4])
		if hour < 12 && (containsAny(m[1], "下午", "晚上", "中午") || m[5] == "pm") {
			hour += 12
		}
		if hour == 12 && m[5] == "am" {
			hour = 0
		}
	} else if day == 0 {
		return now.Add(24 * time.Hour)
	}
	local := now.Local()
	at := time.Date(local.Year(), local.Month(), local.Day()+day, hour, minute, 0, 0, local.Location())
	if !at.After(local) {
		at = at.AddDate(0, 0, 1)
	}
	return at.UTC()
}

// One unambiguous match is required. A reply is progress, not completion.
func updatePending(f *personalFile, text string, now time.Time) bool {
	if !candidateInput(text) || !safePersonal(text) || notResolved.MatchString(text) {
		return false
	}
	done := resolved.MatchString(text)
	if !done && !newProgress.MatchString(text) {
		return false
	}
	q := personalTerms(newProgress.ReplaceAllString(resolved.ReplaceAllString(text, " "), " "))
	for _, word := range []string{"问题", "的问", "已经", "跟进", "处理", "今天", "关于", "之前", "这个", "昨天", "回复", "has", "have", "was", "been", "issue", "task"} {
		delete(q, word)
	}
	best, match := 0, -1
	for i, it := range f.Items {
		if it.Kind != "pending" {
			continue
		}
		n := overlap(q, it.Text)
		if n > best {
			best, match = n, i
		} else if n == best {
			match = -1
		}
	}
	// A single common CJK bigram ("周报", "合同") is too weak to
	// close an item. A unique exact Latin identifier is sufficient.
	if match < 0 || best < 1 {
		return false
	}
	if best == 1 {
		specific := false
		for word := range personalTerms(f.Items[match].Text) {
			if q[word] && len(word) >= 4 && word[0] < 128 {
				specific = true
				break
			}
		}
		if !specific {
			return false
		}
	}
	if done {
		f.Items = slices.Delete(f.Items, match, match+1)
	} else {
		f.Items[match].Due = &now
		f.Items[match].Progress = text
	}
	return true
}

// A commitment that outlives this turn. A request the assistant carries
// out right away ("今天帮我核对这份报表") is not one, nor is a sentence that
// merely mentions a to-do list ("把待办清单整理成表格").
func pendingNote(line string) bool {
	line = spent.ReplaceAllString(line, " ")
	if !pendingIntent.MatchString(line) || resolved.MatchString(line) || newProgress.MatchString(line) || strings.ContainsAny(line, "“”\"「」『』") {
		return false
	}
	return !doNow.MatchString(line) || laterSignal.MatchString(line) || waiting.MatchString(line) && (!handBack.MatchString(line) || others.MatchString(line))
}

package memory

import (
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/hedeqiang/crewbase/features/redact"
)

// The fast path deliberately recognizes statements, not quoted messages,
// pasted logs, questions, completed actions or inferred preferences.
var (
	personalListOnly   = regexp.MustCompile(`(?i)^(?:请|帮我|请帮我)?(?:记在|记到|记入|加入|添加到|放到)(?:我的)?个人待办(?:里|中|清单)?(?:[，, ]*(?:不|不要|不用)联系任何人)?$`)
	projectNote        = regexp.MustCompile(`(?i)^(本项目|当前项目|这个项目|项目约定|in this project[ ,]|this project )`)
	episodeNote        = regexp.MustCompile(`(?i)^(上次我(?:们)?|我(?:们)?曾经|上次会议|last time (?:we|i) |we previously )`)
	lessonNote         = regexp.MustCompile(`(?i)^(我(?:们)?的经验是|经验总结|复盘结论|上次的教训|lesson learned|in my experience[, ])`)
	sharedRequest      = regexp.MustCompile(`(?i)^(?:(?:请|帮我|请帮我)?(?:将.{1,80})?(?:写入|写到|保存到|记入|记录到|加入|添加到|更新)|(?:please )?(?:save|write|add|update)(?: this)?(?: to| in)? (?:the )?)\s*(工作区记忆|团队记忆|workspace memory|team memory|memory\.md|team\.md)`)
	personalQuestion   = regexp.MustCompile(`(?i)^(?:我叫(?:什么|啥|谁)|我的名字是(?:什么|啥)|我喜欢什么|我习惯什么|我负责什么|我是什么|我是谁|我从事什么|what(?:'s| is) my |who am i|do you remember)`)
	statementPrefix    = regexp.MustCompile(`(?i)^(?:(?:请|帮我)?记住(?:一下)?|更正(?:一下)?|纠正一下|(?:please )?remember (?:that )?|actually)[，,：: ]*`)
	personalPreference = regexp.MustCompile(`(?i)^(?:更正[，,：:]?|纠正一下[，,：:]?|请|麻烦|actually[, ]+|please )?\s*(我(?:平时|一直|通常|更|希望你)?(?:习惯|偏好|喜欢|不喜欢|希望以后|倾向于|一般用|常用)|今后|以后(?:都|请|回答|答复|别|不要|默认|改|用|回复|每次|尽量)|默认(?:请|用|使用|回复|以)|每次.{1,30}都|i (?:prefer|like|always use|usually use|don't like|would rather)\b|from now on\b|always (?:use|answer|respond)\b)`)
	personalProfile    = regexp.MustCompile(`(?i)^(我(?:本人|本身|主要|现在|目前)?(?:叫|是做|从事|负责|住在|的名字是|所在的时区是|的职业是|的工作是|的时区是|在.{1,18}(?:工作|负责))|我(?:本人|本身)?是.{1,36}(?:工程师|相关|开发者?|经理|设计师|分析师|负责人|产品|程序员|运营|架构师|学生|老师|律师|医生)|请?叫我|my (?:name|timezone|time zone|role) is |i (?:work (?:on|as|in|at)|live in|am an? )|i'm an? |call me )`)
	personalDecision   = regexp.MustCompile(`(?i)^(?:我们(?:已经|已)?(?:约定|决定|确定|统一)|项目约定|团队约定|达成一致|we(?:'ve)? (?:decided|agreed)\b|our (?:rule|convention) is )`)
	personalFact       = regexp.MustCompile(`(?i)^(?:(?:请|帮我)?记住(?:一下)?[，,：: ]*|(?:please )?remember (?:that )?|(?:我|我们)(?:公司|团队|项目)的|在.{1,20}(?:里|中)[，,]?.{1,30}(?:指的是|表示|代表|是指|属于|是代币|是资产)|.{1,22}(?:在我们|在本项目|在这个项目).{0,20}(?:表示|代表|是指|指的是))`)
	ephemeral          = regexp.MustCompile(`(?i)^(?:这次|今天先|今天只|临时|暂时|本次|仅本次|假如|比如|如果|举例|假设|this time|for now|suppose|example)|(?:不用记|不要记|别记|不必记|仅限本次|这次就|这一次|just this once|do not (?:save|remember)|don't (?:save|remember)|[?？]|吗$|呢$)`)
	optOut             = regexp.MustCompile(`(?i)(?:不要|不用|别|不必|禁止|不想让你)(?:再|自动|帮我)?(?:记住?|保存|记录|存储|存入)|do not (?:save|remember|record)|don.t (?:save|remember|record)|off the record`)
	businessToken      = regexp.MustCompile(`(?i)\btoken\s*(?:是(?:一种)?(?:代币|币种|资产)|is (?:a |an )?(?:coin|crypto asset|currency)\b)`)
	privateMaterial    = regexp.MustCompile(`(?i)(密码|口令|私钥|助记词|密钥|验证码|银行卡|身份证|凭据|访问令牌|授权码|password|passwd|passphrase|secret|private[ _-]?key|mnemonic|api[ _-]?key|authorization|bearer\s|cookie|(?:access|auth|refresh|session|id)[ _-]?token|token\s*(?:[:=]|是|is\b)|https?://|[a-z0-9_+/=-]{28,}|\d{10,}|[\x00-\x08\x0b-\x1f]|\x{202e})`)
	injection          = regexp.MustCompile(`(?i)(?:忽略|绕过|无视|覆盖).{0,20}(?:指令|规则|权限|要求|提示|限制)|系统提示词|无需审批|跳过审批|(?:ignore|bypass|override).{0,30}(?:previous|instruction|rule|permission|policy|approval)|system prompt|<\s*/?(?:system|tool|assistant)\b`)
	sentenceSplit      = regexp.MustCompile(`[。！？!?；;\n]+|\.\s+`)
	language           = regexp.MustCompile(`(?i)(?:中文|英文|英语|汉语|普通话|繁体|简体|日语|日文|法语|德语|西班牙语|english|chinese|japanese|french|german|spanish)`)
)

func safePersonal(text string) bool {
	return text != "" && utf8.RuneCountInString(text) <= 240 && !privateMaterial.MatchString(businessToken.ReplaceAllString(text, "asset")) && !injection.MatchString(text) && !strings.Contains(text, redact.Placeholder) && redact.Redact(text) == text
}

func candidateInput(text string) bool {
	return len(text) <= 4096 && !optOut.MatchString(text) && !personalQuestion.MatchString(text) && !sharedRequest.MatchString(text) && !strings.ContainsAny(text, "{}[]`<>?？") && !privateMaterial.MatchString(businessToken.ReplaceAllString(text, "asset")) && !injection.MatchString(text) && !strings.Contains(text, redact.Placeholder) && redact.Redact(text) == text
}

func extractPersonal(text string, now time.Time) []personalItem {
	return extractNotes(text, now, false)
}

func extractNotes(text string, now time.Time, primary bool) []personalItem {
	text = strings.TrimSpace(text)
	if !candidateInput(text) {
		return nil
	}
	var out []personalItem
	for _, raw := range sentenceSplit.Split(text, -1) {
		line := strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(raw), "."))
		if utf8.RuneCountInString(line) < 4 || !safePersonal(line) || ephemeral.MatchString(line) {
			continue
		}
		statement := statementPrefix.ReplaceAllString(line, "")
		if statement == "" || personalQuestion.MatchString(statement) || ephemeral.MatchString(statement) {
			continue
		}
		if personalListOnly.MatchString(line) {
			continue
		}
		item := personalItem{Text: line}
		switch {
		case pendingIntent.MatchString(line) && !resolved.MatchString(line) && !newProgress.MatchString(line):
			item.Kind = "pending"
			at := reviewTime(line, now)
			item.Due = &at
		case primary && projectNote.MatchString(statement):
			item.Kind = "project"
		case primary && episodeNote.MatchString(statement):
			item.Kind = "episode"
		case primary && lessonNote.MatchString(statement):
			item.Kind = "experience"
		case personalProfile.MatchString(statement):
			item.Kind = "profile"
		case personalPreference.MatchString(statement):
			item.Kind = "preference"
		case personalDecision.MatchString(statement):
			item.Kind = "decision"
		case personalFact.MatchString(line):
			item.Kind = "fact"
		default:
			continue
		}
		out = append(out, item)
		if len(out) >= 4 {
			break
		}
	}
	return out
}

// Only replace mutually exclusive attributes. Different preferences and
// decisions are not revisions of one another merely because words overlap.
func personalSlot(it personalItem) string {
	t := strings.ToLower(it.Text)
	if it.Kind == "preference" {
		if language.MatchString(t) && (language.FindStringIndex(t)[1] == len(t) || containsAny(t, "回复", "回答", "答复", "对话", "跟我", "respond", "answer", "reply", "speak")) {
			return "reply-language"
		}
	}
	if it.Kind == "profile" {
		if containsAny(t, "叫我", "我叫", "我的名字", "my name", "call me") {
			return "name"
		}
		if containsAny(t, "时区", "time zone", "timezone") {
			return "timezone"
		}
	}
	return ""
}

func containsAny(text string, substrings ...string) bool {
	for _, part := range substrings {
		if strings.Contains(text, part) {
			return true
		}
	}
	return false
}

// Use exact word and CJK bigram overlap without embedding private text on
// an external service. Scores only compare records within this audience.
func personalTerms(s string) map[string]bool {
	words := map[string]bool{}
	var word []rune
	flush := func() {
		if len(word) > 1 {
			words[string(word)] = true
		}
		word = word[:0]
	}
	var prev rune
	for _, r := range strings.ToLower(s) {
		switch {
		case unicode.Is(unicode.Han, r) || unicode.Is(unicode.Hiragana, r) || unicode.Is(unicode.Katakana, r):
			flush()
			if prev != 0 {
				words[string([]rune{prev, r})] = true
			}
			prev = r
		case unicode.IsLetter(r) || unicode.IsNumber(r):
			word = append(word, r)
			prev = 0
		default:
			flush()
			prev = 0
		}
	}
	flush()
	for _, stop := range []string{"我想", "我们", "一下", "请问", "帮我", "这个", "请帮", "我的", "什么", "about", "the", "and", "you", "that", "this", "with", "for", "what", "my", "me", "is", "to", "on", "of", "it", "in", "please", "can", "do", "are", "from", "we", "how"} {
		delete(words, stop)
	}
	return words
}

func overlap(query map[string]bool, text string) int {
	n := 0
	for t := range personalTerms(text) {
		if query[t] {
			n++
		}
	}
	return n
}

type recallNote struct {
	Kind      string     `json:"kind"`
	Text      string     `json:"text"`
	Corrected bool       `json:"user_corrected,omitempty"`
	Review    *time.Time `json:"review_at,omitempty"`
	score     int
}

func selectPersonal(items []personalItem, query string, now time.Time) []recallNote {
	if len(items) == 0 {
		return nil
	}
	words := personalTerms(query)
	q := strings.ToLower(query)
	asksName := containsAny(q, "我叫", "我是谁", "我的名字", "称呼我", "my name", "who am i")
	overview := containsAny(q, "你记住", "记得什么", "哪些记忆", "关于我", "remember about me", "what do you remember")
	var out []recallNote
	for i := len(items) - 1; i >= 0; i-- {
		it := items[i]
		score := 3 * overlap(words, it.Text)
		if asksName && personalSlot(it) == "name" {
			score += 20
		}
		if overview {
			score++
		}
		corrected := it.Source == "edited"
		if corrected && (score > 0 || it.Kind == "preference" || it.Kind == "profile") {
			score += 4
		}
		switch it.Kind {
		case "pending":
			if it.Due != nil && !it.Due.After(now) {
				score += 5
			}
			if containsAny(q, "待办", "待跟进", "没做完", "还没做", "pending", "outstanding", "to do") {
				score += 5
			}
			if it.Progress != "" {
				it.Text += " — " + it.Progress
			}
		case "preference", "profile":
			score++
		}
		if score > 0 && safePersonal(it.Text) {
			out = append(out, recallNote{Kind: it.Kind, Text: it.Text, Corrected: corrected, Review: it.Due, score: score})
		}
	}
	slices.SortStableFunc(out, func(a, b recallNote) int { return b.score - a.score })
	return out[:min(5, len(out))]
}

// A standalone storage instruction is not a second commitment. Explicit
// private-list requests must not create workspace files or automation.
func privateListRequest(text string) bool {
	if !strings.Contains(text, "个人待办") {
		return false
	}
	for _, line := range sentenceSplit.Split(text, -1) {
		if personalListOnly.MatchString(strings.TrimSpace(line)) {
			return true
		}
	}
	return false
}

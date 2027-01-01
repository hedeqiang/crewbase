package semantic

import (
	"regexp"
	"slices"
	"strings"

	"github.com/hedeqiang/crewbase/internal/vecindex"
)

// A local concept index complements the hash embedder on short bilingual
// prompts. It intentionally has no resolver: personal notes and specialist
// profiles never have to leave the machine to compute relevance.
var topics = []struct {
	name    string
	pattern *regexp.Regexp
}{
	{"reconcile", regexp.MustCompile(`(?i)对账|核账|财务|核算|应收|实收|净额|退款|少收|多收|漏收|款项|差额|收支|账单|回款|\b(accountant|accounting|finance|financial|receivables?|reconcil\w*|refunds?|underpaid|shortfall|billing|invoices?)\b`)},
	{"release", regexp.MustCompile(`(?i)发布|上线|发版|部署|投产|灰度|\b(releases?|launch\w*|rollout|deploy\w*|ship\w*)\b`)},
	{"codename", regexp.MustCompile(`(?i)代号|暗号|内部名|内部叫|内部称|\b(code[ -]?name|internal name|nickname|moniker)\b`)},
	{"schedule", regexp.MustCompile(`(?i)日程|日历|会议|开会|邀约|空档|档期|\b(schedule|calendar|meetings?|availability|appointments?)\b`)},
	{"deadline", regexp.MustCompile(`(?i)截止|最晚|到期|交付日期|哪天交|什么时候交|\b(deadline|due date|due by)\b`)},
	{"code", regexp.MustCompile(`(?i)\b(code|coding|debug(ging)?|go|golang|tests?|testing|software|engineer(ing)?|developer|bug|refactor\w*)\b|修复|代码|编程|测试|开发|编译|报错|重构|单测|回归|故障|异常排查`)},
	{"research", regexp.MustCompile(`(?i)\b(research(er)?|search|analyst|investigate|sources?)\b|调研|研究|搜索|检索|查证|竞品|资料来源`)},
	{"writing", regexp.MustCompile(`(?i)\b(write|writer|copy(writer|writing)?|edit(or|ing)?|writing|proofread\w*)\b|文案|写作|编辑|撰写|润色|稿件|推文`)},
	{"data", regexp.MustCompile(`(?i)\b(data|statistics|metrics?|spreadsheet|csv|excel|analytics)\b|数据|指标|统计|汇总|报表|表格|合计|趋势`)},
	{"design", regexp.MustCompile(`(?i)\b(design(er)?|logo|typography|layout|mockup)\b|设计|界面|排版|配色|视觉|图标`)},
	{"review", regexp.MustCompile(`(?i)\b(review(er)?|audit(or)?)\b|审查|复核|审计|评审`)},
	{"translation", regexp.MustCompile(`(?i)翻译|译成|译为|译者|本地化|\b(translat\w*|locali[sz]ation)\b`)},
	{"operations", regexp.MustCompile(`(?i)运维|告警|宕机|巡检|停机|\b(devops|sre|outage|incident|on-call|alerts?)\b`)},
	{"support", regexp.MustCompile(`(?i)售后|客服|客诉|工单|\b(customer (care|service|support)|tickets?|helpdesk)\b`)},
	{"storage", regexp.MustCompile(`(?i)数据库|慢查询|索引优化|\b(databases?|postgres\w*|sql|mysql|sqlite)\b`)},
}

type Profile struct {
	Topics []string
	vector []float32
}

func Describe(text string) Profile {
	var p Profile
	for _, c := range topics {
		if c.pattern.MatchString(text) {
			p.Topics = append(p.Topics, c.name)
		}
	}
	p.vector = vecindex.NewLocalEmbedder().EmbedOne(text + " " + strings.Join(p.Topics, " "))
	return p
}

func (p Profile) Shared(q Profile) int {
	count := 0
	for _, t := range p.Topics {
		if slices.Contains(q.Topics, t) {
			count++
		}
	}
	return count
}

// Similarity only breaks ties within an established match. Hash collisions
// alone cannot surface a private note or assign a task to someone.
func (p Profile) Similarity(q Profile) float32 { return max(0, vecindex.Dot(p.vector, q.vector)) }

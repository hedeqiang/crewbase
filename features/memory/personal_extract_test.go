package memory

import (
	"testing"
	"time"
)

func TestPersonalListRequestIsOnePrivateCommitment(t *testing.T) {
	text := "明天上午十点跟进彩虹合同，等待客户确认。请记在个人待办里，不联系任何人。"
	notes := extractNotes(text, time.Now(), true)
	if !privateListRequest(text) || len(notes) != 1 || notes[0].Kind != "pending" || notes[0].Due == nil {
		t.Fatalf("notes %+v", notes)
	}
	if privateListRequest("请把个人待办清单整理成表格。") {
		t.Fatal("ordinary request filtered")
	}
}

func TestPendingNeedsACommitmentNotAMention(t *testing.T) {
	now := time.Now()
	for _, text := range []string{
		"你好，用一句话介绍一下你能帮我做什么，然后在工作区新建 notes.md，写入三条今天的待办示例。",
		"请把个人待办清单整理成表格。",
		"把这周的待办导出成 Markdown",
		"今天帮我处理一下收件箱里的邮件",
		"请今天核对这份报表",
		"Please check the report today and contact the vendor",
	} {
		for _, n := range extractNotes(text, now, true) {
			if n.Kind == "pending" {
				t.Errorf("%q became a follow-up: %+v", text, n)
			}
		}
	}
	for _, text := range []string{
		"待办：周五前提交报销单",
		"新增待办，周五前提交报销单",
		"彩虹合同待确认",
		"彩虹合同还需跟进",
		"今天下午三点联系张三",
		"今天帮我处理一下邮件，明天再确认结果",
		"请提醒我今天下午核对报表",
		"等待客户确认合同条款",
		"我会跟进报销进度",
		"I'll follow up with the vendor tomorrow",
	} {
		notes := extractNotes(text, now, true)
		if len(notes) == 0 || notes[0].Kind != "pending" || notes[0].Due == nil {
			t.Errorf("%q is not a follow-up: %+v", text, notes)
		}
	}
}

func TestOnlyLastingStatementsAreSaved(t *testing.T) {
	now := time.Now()
	for _, text := range []string{
		// Work for this turn that opens like a preference.
		"默认用 UTC 时间生成这份报表",
		"默认使用深色主题有什么好处",
		"每次构建都失败",
		"每次部署都要手动改配置，帮我写个脚本",
		"今后三个月的排期帮我列一下",
		"以后改成每周发一次的方案帮我评估一下",
		"我常用的那个脚本帮我找出来",
		// A verdict on the draft in front of us.
		"我喜欢这个方案",
		"我喜欢第二个标题，用它",
		"我不喜欢这个配色，换一个",
		"我更喜欢第一版",
		"I like this one, go with it",
		"I prefer the first draft",
		"I don't like this title",
		"I would rather not send it today",
		"Always use the staging database for this migration",
		// "我是" and "我叫" that describe no one.
		"我是想问下这个接口和支付相关",
		"我是觉得这个产品定位不对",
		"我是不是应该找产品经理确认",
		"我是昨天才跟产品对的需求",
		"我是让你改开发环境的配置",
		"我是按老师的要求写的",
		"我在公司工作群里看到一个通知",
		"我在这个文件里负责的部分帮我标出来",
		"我负责的模块有哪些文件",
		"我负责把这份文档翻译成英文，帮我起个头",
		"我现在负责的三个项目帮我排个优先级",
		"我叫你改的地方改了没",
		"我叫他明天过来",
		"请叫我起床",
		"I am a bit confused about this error",
		"I'm a little worried about the deadline",
		"I work on this file every day and it keeps breaking",
		"Call me when the build is done",
		"My name is spelled wrong in this doc, fix it",
		// Undecided, or a request about a convention.
		"我们决定不了，帮我列一下利弊",
		"我们确定一下时间",
		"我们统一一下格式",
		"我们约定个时间开会",
		"达成一致之前先别改",
		"项目约定文件在哪",
		"团队约定的文档帮我找一下",
		"we've decided nothing yet",
		// Requests that name our company or ask to hold the work at hand.
		"我们公司的季度报表帮我整理一下",
		"我们团队的周报帮我写一下",
		"我公司的 logo 换一下",
		"我们项目的 README 更新一下",
		"我团队的人都有谁",
		"帮我记住这个会议纪要的要点并整理成文档",
		"记住一下这份文件的内容，等会儿我要问你",
		"在文档里，把所有的TODO标记表示出来",
		"在这个表里把属于华东区的行标出来",
		"Remember to send the report",
		"Please remember to cc Alice on this email",
		"remember the file I sent yesterday",
		// Waiting the assistant does, finished work, nouns and questions.
		"等测试完成后把结果发我",
		"等一下，先把结果发我看看",
		"等等，这个结果不对",
		"这个接口的回调等待时间太长，结果超时了",
		"我需要你帮我提交这个表单",
		"我需要提交一份报销单，帮我填一下",
		"我需要联系谁才能开通权限",
		"我需要核对一下这两列数据，你来做",
		"我还要你再确认一下第三行",
		"今天谁联系过客户",
		"今天的处理结果怎么样",
		"今天联系不上客户",
		"今天处理了三个工单",
		"今天已经联系过张三",
		"今天联系人列表有更新",
		"明天之前把联系人列表整理好",
		"还需跟进的客户列一下",
		"把标题改成“等待审批结果”",
		"Waiting for your reply",
		"The job is stuck waiting for a lock",
		"Write a follow up on the incident",
		"draft an email to follow up with the vendor",
		"Please follow up on the open tickets",
		// "Remember" with an object, a to-do or a use later in this talk.
		"记住这个客户的名字",
		"记住，这份文件的内容等会儿我要问你",
		"remember that file I sent yesterday",
		"Remember that one for later",
		"remember the report format",
		"Remember, the file I sent yesterday",
		"记住，这个客户的电话是多少",
		"记住，这个客户很重要，但不要记录下来",
		// Lasting openers that only this conversation can read.
		"以后用这个模板",
		"以后都这样回复",
		"以后这种情况都先问我",
		"以后三个月都要加班",
		"以后这个文件都别动",
		"from now on use this template",
		"I prefer the new layout",
		"I like the other one better",
		"I usually use this one",
		"I would rather skip it today",
		// Waiting on the assistant's own work, then handing it back.
		"等你看完后把结果发我",
		"等构建完成后把结果发我",
		"等测试跑完后把确认结果发我",
		"等你确认后把合同发我",
		"等我确认后再发给我",
		"等确认结果出来后发我",
		// Someone else's words.
		"老板说以后都用英文回复",
		"张三说他喜欢表格",
		"把“我是产品经理”翻译成英文",
		"翻译：我叫李雷",
		"Translate: I work at Acme",
		"如果我是产品经理会怎么做",
		// Requests that open like a project note or an episode.
		"这个项目的入口文件在哪",
		"本项目的测试怎么跑",
		"上次我们讨论的方案帮我找出来",
		"经验总结帮我写一份",
	} {
		if notes := extractNotes(text, now, true); len(notes) != 0 {
			t.Errorf("%q saved: %+v", text, notes)
		}
	}
	for _, c := range []struct{ text, kind, saved string }{
		{"以后都用表格展示", "preference", ""},
		{"今后回答请简短", "preference", ""},
		{"以后回复前先让我确认一下", "preference", ""},
		{"以后每次发版前跑一遍测试", "preference", ""},
		{"默认用中文回复", "preference", ""},
		{"每次回复都先说结论", "preference", ""},
		{"我习惯用表格看数据", "preference", ""},
		{"我喜欢喝咖啡，帮我订一杯", "preference", "我喜欢喝咖啡"},
		{"I prefer concise answers", "preference", ""},
		{"From now on reply in English", "preference", ""},
		{"我是后端工程师", "profile", ""},
		{"我是后端工程师，帮我看下这段代码", "profile", "我是后端工程师"},
		{"我是这个项目的负责人", "profile", ""},
		{"我是做区块链相关的", "profile", ""},
		{"我在上海工作", "profile", ""},
		{"我在腾讯负责支付", "profile", ""},
		{"我负责支付模块", "profile", ""},
		{"请帮我记住，我叫简宁", "profile", ""},
		{"叫我老王就行", "profile", ""},
		{"I'm a backend developer", "profile", ""},
		{"I work at Acme", "profile", ""},
		{"Call me Sam", "profile", ""},
		{"My timezone is UTC+8", "profile", ""},
		{"我们决定用 Postgres", "decision", ""},
		{"我们约定周五发版", "decision", ""},
		{"We decided to use Postgres", "decision", ""},
		{"帮我记住，周会是周三下午", "fact", "周会是周三下午"},
		{"记住，提现订单查 ledger.order_withdraw", "fact", "提现订单查 ledger.order_withdraw"},
		{"我们公司的财年从四月开始", "fact", ""},
		{"我们项目的主分支是 main", "fact", ""},
		{"在表格中，红色代表逾期", "fact", ""},
		{"Remember that the meeting is on Wednesday", "fact", "the meeting is on Wednesday"},
		{"记住，这个客户很重要", "fact", "这个客户很重要"},
		{"请记住：周五是发版日", "fact", "周五是发版日"},
		{"帮我记住我们公司的财年从四月开始", "fact", "我们公司的财年从四月开始"},
		{"麻烦帮我记住，那个供应商只收电汇", "fact", "那个供应商只收电汇"},
		{"Remember that our fiscal year starts in April", "fact", "our fiscal year starts in April"},
		{"Remember that this customer is important", "fact", "this customer is important"},
		{"Remember: the release day is Friday", "fact", "the release day is Friday"},
		{"Remember we ship on Fridays", "fact", "we ship on Fridays"},
		{"please remember I'm allergic to peanuts", "fact", "I'm allergic to peanuts"},
		{"记住，我是后端工程师", "profile", ""},
		{"以后这个项目都用 pnpm", "preference", ""},
		{"以后回复都用中文", "preference", ""},
		{"以后周报都用英文写", "preference", ""},
		{"from now on use British spelling", "preference", ""},
		{"From now on, this project uses pnpm", "preference", ""},
		{"I prefer short answers", "preference", ""},
		{"I like to get a summary first", "preference", ""},
		{"I usually use the other keyboard layout, Dvorak", "preference", ""},
		{"I always use the old Vim keybindings", "preference", ""},
		{"I like to see today's tasks first", "preference", ""},
		{"请等客户确认后把合同发我", "pending", ""},
		{"等张三回复后告诉我", "pending", ""},
		{"等审批通过后通知我", "pending", ""},
		{"等老板回来后把报价发给我", "pending", ""},
		{"等测试完成后再合并", "pending", ""},
		{"请等客户确认后再发合同", "pending", ""},
		{"等供应商回复后提醒我", "pending", ""},
		{"我需要提交报销单", "pending", ""},
		{"明天联系张三", "pending", ""},
		{"明天联系人事部确认入职时间", "pending", ""},
		{"明天处理过期订单", "pending", ""},
		{"这几个客户还需跟进", "pending", ""},
		{"I'm waiting on legal to approve the contract", "pending", ""},
		{"I will submit the form tomorrow", "pending", ""},
		{"这个项目用 pnpm", "project", ""},
		{"上次我们定了周五发版", "episode", ""},
		{"我的经验是先看日志", "experience", ""},
	} {
		if c.saved == "" {
			c.saved = c.text
		}
		notes := extractNotes(c.text, now, true)
		if len(notes) != 1 || notes[0].Kind != c.kind || notes[0].Text != c.saved {
			t.Errorf("%q want %s %q, got %+v", c.text, c.kind, c.saved, notes)
		}
	}
	if notes := extractNotes("记住，这个项目用 pnpm", now, false); len(notes) != 1 || notes[0].Kind != "fact" {
		t.Errorf("project fact for an ordinary assistant: %+v", notes)
	}
}

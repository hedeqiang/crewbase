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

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

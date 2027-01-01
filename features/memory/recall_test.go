package memory

import (
	"testing"
	"time"
)

func TestParaphrasedProjectRecall(t *testing.T) {
	now := time.Now()
	items := extractNotes("本项目的发布代号是木星。", now, true)
	if len(items) != 1 {
		t.Fatalf("could not store example: %v", items)
	}
	for _, q := range []string{"发布代号是什么？", "这次上线用哪个暗号？", "这版上线时用的内部名称叫什么？", "What is the release codename?"} {
		got := selectPersonal(items, q, now)
		if len(got) != 1 || got[0].Text != items[0].Text {
			t.Errorf("%q recalled %+v", q, got)
		}
	}
}

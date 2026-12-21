package tools

import (
	"github.com/hedeqiang/crewbase/core/llm"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestBilingualSearch(t *testing.T) {
	ix := NewIndex(fixtureTools(t))
	for query, want := range map[string]string{
		"在 Notion 新建页面":    "notion__API_post_page",
		"列出 GitHub 拉取请求":   "github__list_pull_requests",
		"创建合并请求":           "github__create_pull_request",
		"合并 PR":            "github__merge_pull_request",
		"搜索 Notion":        "notion__API_post_search",
		"向 Notion 页面追加内容块": "notion__API_patch_block_children",
		"创建 GitHub 问题":     "github__create_issue",
		"在问题下发表评论":         "github__add_issue_comment",
		"查询 Notion 数据库记录":  "notion__API_query_data_source",
		"读取仓库文件内容":         "github__get_file_contents",
		"查看工作流运行日志":        "github__get_job_logs",
		"更新页面属性":           "notion__API_patch_page",
		"帮我取消工作流运行":        "github__cancel_workflow_run",
		"项目仓库有哪些提交":        "github__list_commits",
		"看看 issue 的评论":     "github__get_issue_comments",
		"搜一下代码":            "github__search_code",
	} {
		hits := ix.Search(query, 3)
		found := false
		for _, h := range hits {
			if h.Tool.Name == want {
				found = true
			}
		}
		if !found {
			t.Errorf("%s: missing %s", query, want)
		}
	}
	for q, want := range map[string]string{
		"创建合并请求":   "github__create_pull_request",
		"合并PR":     "github__merge_pull_request",
		"删除仓库里的文件": "github__delete_file",
		"读取仓库文件内容": "github__get_file_contents",
	} {
		got := ix.Search(q, 1)
		if len(got) != 1 || got[0].Tool.Name != want {
			t.Errorf("%s: want top action %s, got %v", q, want, got)
		}
	}
}

func TestSearchIndexFollowsVisibilityAndReplacement(t *testing.T) {
	var r Registry
	old := &Tool{Name: "a__reports", Description: "weekly report"}
	visible := []*Tool{old}
	if got := r.Search(visible, "weekly", 1); len(got) != 1 || got[0].Tool != old {
		t.Fatal(got)
	}
	before := r.index.Load()
	r.Search(visible, "weekly", 1)
	if before != r.index.Load() {
		t.Fatal("same offer reindexed")
	}
	visible[0] = &Tool{Name: old.Name, Description: "最新周刊导出"}
	if got := r.Search(visible, "weekly", 1); len(got) > 0 {
		t.Fatal("reused old definition")
	}
	if got := r.Search(visible, "帮忙导出周刊", 1); len(got) != 1 || got[0].Tool != visible[0] {
		t.Fatal("unrecognized Chinese metadata")
	}
	if got := r.Search(nil, "导出", 1); len(got) > 0 {
		t.Fatal("invisible tool discovered")
	}
}

func TestTextPageRoundTrip(t *testing.T) {
	raw := strings.Repeat("测试👋xé words\n", 200)
	var rebuilt strings.Builder
	for page := 1; ; page++ {
		s, more, err := TextPage(raw, page, 33)
		if err != nil || !utf8.ValidString(s) || llm.EstimateTokens(s) > 33 {
			t.Fatalf("page=%d %v", page, err)
		}
		rebuilt.WriteString(s)
		if !more {
			break
		}
	}
	if rebuilt.String() != raw {
		t.Fatal("missing or duplicated text")
	}
	if _, _, err := TextPage("x", 2, 1); err == nil {
		t.Fatal("off-end page accepted")
	}
}

func TestAbsoluteLoadBudget(t *testing.T) {
	ts := fixtureTools(t)[:30]
	if !(DeferConfig{}).ShouldDefer(ts, 1000000) {
		t.Fatal("large schemas escaped count and context thresholds")
	}
	if (DeferConfig{MaxTokens: 10000}).ShouldDefer(ts, 1000000) {
		t.Fatal("configured threshold ignored")
	}
}

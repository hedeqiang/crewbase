package tools

import (
	"strings"
	"unicode"
)

// Keep Chinese phrases in the index, including for local tools and skills.
// Adjacent pairs work without a dictionary on names not seen before. Only
// queries are expanded, so an English query keeps the original term weights.
func terms(text string, expand bool) []string {
	if strings.IndexFunc(text, isHan) < 0 {
		return Tokenize(text)
	}
	var out []string
	for len(text) > 0 {
		pos := strings.IndexFunc(text, isHan)
		if pos < 0 {
			out = append(out, Tokenize(text)...)
			break
		}
		out = append(out, Tokenize(text[:pos])...)
		text = text[pos:]
		n := strings.IndexFunc(text, func(c rune) bool { return !isHan(c) })
		if n < 0 {
			n = len(text)
		}
		han := []rune(text[:n])
		text = text[n:]
		if len(han) == 1 {
			out = append(out, string(han))
		}
		for i := 1; i < len(han); i++ {
			out = append(out, string(han[i-1:i+1]))
		}
		if expand {
			for len(han) > 0 {
				step := 1
				for k := min(len(han), 4); k >= 2; k-- {
					if en, ok := hanTerms[string(han[:k])]; ok {
						out = append(out, Tokenize(en)...)
						step = k
						break
					}
				}
				han = han[step:]
			}
		}
	}
	return out
}

func isHan(r rune) bool { return unicode.Is(unicode.Han, r) }

// Longest phrases win. In particular 合并请求 is an object, not permission
// to merge anything. These terms affect ranking only, never execution.
var hanTerms = map[string]string{
	"用户": "users", "新页面": "create page", "查看": "get", "看看": "get", "获取": "get", "读取": "read", "打开": "get", "下载": "download",
	"列出": "list", "列举": "list", "列表": "list", "有哪些": "list", "所有": "list",
	"搜索": "search", "搜一下": "search", "检索": "search", "查找": "find", "查一下": "find", "查询": "query",
	"新建": "create", "创建": "create", "新增": "create", "建立": "create", "生成": "generate",
	"修改": "edit", "更新": "update", "更改": "update", "编辑": "edit", "重命名": "rename",
	"添加": "add", "发表": "add", "追加": "append", "删除": "delete", "移除": "remove", "归档": "archive",
	"合并": "merge", "关闭": "close", "取消": "cancel", "发送": "send", "回复": "reply", "保存": "save",
	"拉取请求": "pull request", "合并请求": "pull request", "代码库": "repository", "仓库": "repository",
	"代码": "code", "文件": "file", "目录": "directory", "内容": "contents", "分支": "branch", "提交": "commit",
	"问题": "issue", "工单": "issue", "议题": "issue", "评论": "comment", "工作流": "workflow", "运行": "run",
	"日志": "logs", "页面": "page", "网页": "web page", "标题": "title", "属性": "properties",
	"内容块": "block", "区块": "block", "数据库": "database", "记录": "rows", "表格": "spreadsheet",
	"日历": "calendar", "日程": "event", "会议": "meeting", "邮件": "email", "邮箱": "mail",
	"消息": "message", "联系人": "contacts", "文档": "document", "笔记": "note", "任务": "task", "计划": "plan",
	"浏览器": "browser", "截图": "screenshot", "图片": "image", "视频": "video", "音频": "audio", "提醒": "reminder",
	"简报": "brief", "审查": "review", "评审": "review", "发布": "release", "测试": "test", "报告": "report", "翻译": "translate",
}

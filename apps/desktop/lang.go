package main

import (
	"strings"
	"sync/atomic"

	"github.com/egoist/mygo"
)

// The desktop shell's own words (menu bar, tray, dialogs) in the UI's
// language: the page tells the shell (Desktop.SetLanguage) when it starts
// and whenever the person changes it; before that the system's language
// decides.

var uiLang atomic.Value // "zh" | "en"

func lang() string {
	if v, ok := uiLang.Load().(string); ok {
		return v
	}
	return systemLang()
}

// systemLang reads the OS preferred languages via MyGo (safe before Run in
// mygo >= v1.0.0-beta.7, covering macOS System Settings / Windows display
// languages even when launched from Finder/Dock with empty LANG), falling
// back to POSIX locale env vars.
func systemLang() string {
	if picked := pickSystemLang(mygo.App.PreferredLanguages()); picked != "" {
		return picked
	}
	for _, k := range []string{"LC_ALL", "LC_MESSAGES", "LANG"} {
		if picked := pickSystemLang([]string{getenv(k)}); picked != "" {
			return picked
		}
	}
	return "zh"
}

func pickSystemLang(tags []string) string {
	for _, raw := range tags {
		v := strings.ToLower(strings.TrimSpace(raw))
		if v == "" || v == "c" || v == "posix" || strings.HasPrefix(v, "c.") {
			continue
		}
		if strings.HasPrefix(v, "zh") {
			return "zh"
		}
		return "en"
	}
	return ""
}

var words = map[string][2]string{ // key → {zh, en}
	"studioTitle":    {"Agent 工作室", "Agent Studio"},
	"replyReader":    {"阅读回复", "Read reply"},
	"doc.save":       {"保存", "Save"},
	"doc.draft":      {"应用到草稿", "Apply to draft"},
	"doc.compare":    {"更新草稿并完成对比", "Update draft and finish review"},
	"compareSides":   {"左侧为远程文件，右侧为草稿", "Remote file on left, draft on right"},
	"cancelEdit":     {"取消", "Cancel"},
	"showPreview":    {"显示预览", "Show preview"},
	"hidePreview":    {"收起预览", "Hide preview"},
	"discardEdit":    {"放弃本次编辑？", "Discard these edits?"},
	"keepEdit":       {"继续编辑", "Keep editing"},
	"discard":        {"放弃", "Discard"},
	"nativeTerminal": {"终端", "Terminal"},
	"about":          {"关于 %s", "About %s"},
	"settings":       {"设置…", "Settings…"},
	"hide":           {"隐藏 %s", "Hide %s"},
	"quit":           {"退出 %s", "Quit %s"},
	"view":           {"显示", "View"},
	"window":         {"窗口", "Window"},
	"open":           {"打开 %s", "Open %s"},
	"needs":          {"需要你 (%d)", "Needs you (%d)"},
	"needsNone":      {"没有等你处理的事", "Nothing needs you"},
	"needsTip":       {"%s · %d 项需要你", "%s · %d need you"},
	"needsMore":      {"还有 %d 项…", "%d more…"},
	"atLogin":        {"开机时启动", "Open at login"},
	"keepRunning":    {"关闭窗口后继续运行", "Keep running when the window is closed"},
	"cuLive":         {"%s 正在操作 %s", "%s is operating %s"},
	"cuPaused":       {"%s 等你停下再操作 %s", "%s waits for you to stop before operating %s"},
	"cuStop":         {"停止电脑操作", "Stop computer use"},
	"notifyTest":     {"通知已开启：Agent 等你批准或完成任务时会在这里提醒你。", "Notifications are on: Crewbase tells you here when an agent needs you or finishes."},
	"updCheck":       {"检查更新…", "Check for Updates…"},
	"updRestart":     {"重启以完成更新", "Restart to Update"},
	"updRollback":    {"已恢复到之前的版本", "Previous version restored"},
	"updRestoreMsg":  {"版本 %s 更新后未能完成首次启动。Crewbase 已自动恢复到 %s。", "Version %s did not finish starting after the update. Crewbase has automatically restored version %s."},
	"pickFolder":     {"选择项目文件夹", "Choose a project folder"},
	"pick":           {"选择", "Choose"},
	"pickFolderMsg":  {"Agent 会在这个文件夹里读写文件、运行命令（按它的运行权限）。", "The agent reads, writes and runs commands in this folder, within its run mode."},
}

// tr returns the word for key in the UI's language.
func tr(key string) string {
	w, ok := words[key]
	if !ok {
		return key
	}
	if lang() == "en" {
		return w[1]
	}
	return w[0]
}

// mygoLang is the language tag of MyGo's own menus and dialogs.
func mygoLang() string {
	if lang() == "en" {
		return "en"
	}
	return "zh-Hans"
}

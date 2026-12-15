package memory

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/hedeqiang/crewbase/core/agent"
)

// DirectCommand is available after the transport has authenticated a
// one-to-one sender. No transcript, LLM call or shared agent tool is needed.
func (s *personalService) DirectCommand(a *agent.Agent, key, text string) string {
	const help = "/memory 查看 · pause 暂停 · resume 恢复 · edit ID 新内容 · forget ID 遗忘 · done ID 完成 · snooze ID 延后一天 · clear 清空"
	const failure = "个人记忆暂时不可用，请稍后重试。"
	s.mu.Lock()
	defer s.mu.Unlock()
	if !a.OwnsAudience(key, "dm") && !(a.Spec().Primary && key == a.PersonalAudience("desktop", "owner")) {
		return failure
	}
	f, err := s.read(a.ID(), key)
	if err != nil {
		return failure
	}
	args := strings.Fields(text)
	if len(args) == 0 || args[0] != "/memory" {
		return help
	}
	if len(args) == 1 || args[1] == "list" {
		page := 1
		if len(args) > 2 {
			page, _ = strconv.Atoi(args[2])
		}
		const perPage = 5
		pages := max(1, (len(f.Items)+perPage-1)/perPage)
		if page < 1 || page > pages {
			return help
		}
		state := "已开启"
		if f.Paused {
			state = "已暂停"
		}
		var b strings.Builder
		scope := "仅此助理与当前私聊"
		if a.Spec().Primary {
			scope = "主助理与已配对的私人设备共享"
		}
		fmt.Fprintf(&b, "个人记忆 · %s · %s（%d/%d）", state, scope, page, pages)
		end := len(f.Items) - (page-1)*perPage
		for i := end - 1; i >= max(0, end-perPage); i-- {
			it := f.Items[i]
			fmt.Fprintf(&b, "\n%s · %s", it.ID, it.Text)
			if it.Due != nil {
				fmt.Fprintf(&b, "（跟进 %s）", it.Due.Local().Format("01-02 15:04"))
			}
		}
		if page < pages {
			fmt.Fprintf(&b, "\n下一页 /memory list %d", page+1)
		}
		return b.String() + "\n" + help
	}
	change := personalChange{Action: args[1]}
	switch change.Action {
	case "edit":
		if len(args) < 4 {
			return help
		}
		change.ID = args[2]
		change.Text = strings.Join(args[3:], " ")
		if !safePersonal(change.Text) {
			return "内容过长或包含敏感信息，未保存。"
		}
	case "forget", "done", "snooze":
		if len(args) != 3 {
			return help
		}
		change.ID = args[2]
	case "clear":
		if len(args) != 3 || args[2] != strconv.FormatUint(f.Revision, 10) {
			if a.Spec().Primary {
				return fmt.Sprintf("将清空主助理在桌面和所有已配对私聊共享的 %d 条个人记忆，聊天记录保留。确认请发送 /memory clear %d", len(f.Items), f.Revision)
			}
			return fmt.Sprintf("将清空当前助理在本私聊的 %d 条个人记忆，聊天记录保留。确认请发送 /memory clear %d", len(f.Items), f.Revision)
		}
	case "pause", "resume":
		if len(args) != 2 {
			return help
		}
	default:
		return help
	}
	if err := applyPersonalChange(&f, change, time.Now().UTC()); err != nil {
		return "找不到对应的记录，请用 /memory 查看。"
	}
	if err := s.write(a.ID(), key, f); err != nil {
		return failure
	}
	if a.Spec().Primary {
		personalChanged.Emit(s.c, struct{}{})
		if change.Action == "clear" {
			return "已清空主助理的共享个人记忆，原聊天记录仍保留。"
		}
	}
	return map[string]string{"edit": "已纠正此条个人记忆。", "pause": "已暂停学习、召回和跟进。", "resume": "已恢复个人记忆。", "clear": "已清空此私聊的个人记忆，原聊天记录仍保留。", "forget": "此条已遗忘，原聊天记录仍保留。", "done": "已完成，停止跟进。", "snooze": "已延后一天。"}[change.Action]
}

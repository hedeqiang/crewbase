package im

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/hedeqiang/crewbase/capabilities/approval"
	"github.com/hedeqiang/crewbase/core/agent"
	"github.com/hedeqiang/crewbase/core/llm"
	"github.com/hedeqiang/crewbase/core/session"
	"github.com/hedeqiang/crewbase/features/brief"
	"github.com/hedeqiang/crewbase/kernel"
)

const briefTool = "feishu_brief"

func briefCommand(text string) (string, string, bool) {
	fields := strings.Fields(text)
	if len(fields) > 0 && (fields[0] == "问数" || fields[0] == "/ask") {
		return "", strings.Join(fields[1:], " "), true
	}
	if len(fields) == 0 || (fields[0] != "简报" && fields[0] != "/brief") {
		return "", "", false
	}
	if len(fields) != 2 {
		return "", "", true
	}
	return fields[1], "", true
}

// A brief does not enqueue a general agent turn. Persist its platform ID
// before reading data or opening an approval. A redelivery must never start
// a second approval, including after a gateway restart.
func (g *Gateway) reserveBrief(b *binding, id string) error {
	g.mu.Lock()
	if g.byID[b.id] != b || id == "" {
		g.mu.Unlock()
		return errors.New("missing brief message binding")
	}
	b.receipts = append(b.receipts, receipt{Message: id})
	g.received[bkey(b.chat, id)] = b
	g.trimReceipts(b)
	g.mu.Unlock()
	return g.saveBindings()
}

func (g *Gateway) startBrief(in Inbound, a *agent.Agent, b *binding, scope brief.Scope, question string) {
	// The publishing agent owns this grant. Group users and primary never
	// convey their own mode to another agent. Upgrades do not apply retroactively.
	initialMode := a.Mode()
	g.c.Go(func(ctx context.Context) {
		scheduled := scope.Day != ""
		timeout := 10 * time.Minute
		if scheduled {
			now := g.now()
			midnight, _ := time.Parse(time.RFC3339, scope.Day+"T00:00:00+08:00")
			timeout = midnight.Add(24 * time.Hour).Sub(now)
		}
		ctx, cancel := context.WithTimeout(ctx, timeout)
		defer cancel()
		reply := func(text string) {
			if scheduled {
				g.recordRun(scope, "failed")
				g.log.Warn("scheduled brief stopped", "reason", text)
				return
			}
			g.postLog(ctx, Message{Chat: b.chat, Thread: b.threadFor(in.MessageID), ReplyTo: in.MessageID, Private: in.Private, Body: text})
		}
		if question != "" && !in.Private && len(in.Attachments) == 0 && g.cfg.RelayReplies {
			resolver, ok := kernel.Lookup[brief.QuestionResolver](g.c, "datasources")
			if !ok {
				reply(brief.ErrScope.Error())
				return
			}
			resolved, err := resolver.ResolveQuestion(scope, question)
			if err != nil {
				reply(brief.ErrScope.Error())
				return
			}
			scope = resolved
		}
		metric := scope.Metric
		if !g.cfg.RelayReplies || in.Private || len(in.Attachments) > 0 || !scope.Valid() {
			reply("请在已开启回复的飞书群发送「简报 指标名」，例如「简报 支付成功率」。")
			return
		}
		ds, ok := kernel.Lookup[brief.Source](g.c, "datasources")
		if !ok {
			reply(brief.ErrScope.Error())
			return
		}
		ss, err := kernel.Use[*session.Store](g.c, session.ServiceKey).Get(b.session)
		if err != nil {
			if scheduled {
				g.recordRun(scope, "failed")
			}
			return
		}
		if !scheduled {
			g.react(in.MessageID, ReactionWorking)
		}
		draft, err := ds.ReadBrief(ctx, scope, b.session, g.now())
		if err != nil {
			if scheduled && errors.Is(err, brief.ErrQuiet) {
				g.recordRun(scope, "quiet")
				return
			}
			switch err {
			case brief.ErrScope, brief.ErrData:
				reply(err.Error())
			default:
				reply(brief.ErrQuery.Error())
			}
			return
		}
		registry, ok := kernel.Lookup[*llm.Registry](g.c, llm.ServiceKey)
		var advice string
		if ok {
			for _, ref := range a.Spec().Models {
				adapter, ok := registry.Get(ref.Provider)
				if !ok || registry.ModelOff(ref) {
					continue
				}
				checklist := ref.Provider == "magpie" && g.primaryChat(b.chat)
				if !checklist && adapter.Kind() != "local" {
					continue
				}
				mctx, stop := context.WithTimeout(ctx, 90*time.Second)
				adapter = llm.Auxiliary(g.c, adapter, "im-brief", a.ID(), "")
				switch {
				case checklist:
					advice, err = brief.SuggestChecklist(mctx, adapter, ref.Model, draft.Governed)
				case draft.Governed:
					advice, err = brief.SuggestMetric(mctx, adapter, ref.Model, draft.Facts)
				default:
					advice, err = brief.Suggest(mctx, adapter, ref.Model, draft.Facts)
				}
				stop()
				if err == nil {
					break
				}
				g.log.Warn("brief recommendation failed", "provider", ref.Provider, "model", ref.Model)
			}
		}
		if advice == "" {
			if g.primaryChat(b.chat) {
				reply("未能生成核查建议，请检查简报智能体的模型后重试。")
			} else {
				reply("本机模型未能生成核查建议，请检查智能体的本地模型后重试。")
			}
			return
		}
		if !ds.BriefAllowed(draft.Scope) {
			reply(brief.ErrScope.Error())
			return
		}
		svc, ok := kernel.Lookup[*approval.Service](g.c, approval.ServiceKey)
		if !ok {
			reply("审批服务不可用，简报未发送。")
			return
		}
		body := draft.Facts + "\n\n建议核查：" + advice
		call := session.NewID("brief")
		summary := fmt.Sprintf("将「%s」简报发回飞书群 %s", metric, b.chat)
		mode := agent.Stricter(initialMode, a.Mode())
		// Merely mentioning another full-access agent must not authorize publishing.
		if mode == agent.ModeHost && g.cfg.DefaultAgent != a.ID() {
			mode = agent.ModeSandbox
		}
		if scheduled {
			if ctx.Err() != nil || !g.recordRun(scope, "pending") {
				return
			}
			summary = fmt.Sprintf("定时简报 · %s · 将「%s」发到飞书群 %s", scope.Day, metric, b.chat)
		} else if mode != agent.ModeHost {
			reply("已生成简报草稿，请在 Crewbase 桌面端核对并批准后发送。")
		}
		decision := svc.Authorize(ctx, ss, approval.Request{DesktopOnly: true, CallID: call, Session: b.session, Agent: a.ID(), Tool: briefTool, Category: "publish",
			Summary: summary, Reason: "仅本次发送 · 查询结果 " + draft.Evidence, Preview: body}, mode)
		if decision.Outcome != approval.OutcomeAllowedOnce || ctx.Err() != nil {
			if scheduled {
				g.recordRun(scope, "withheld")
			} else {
				reply("简报未获批准，未发送数据。")
			}
			return
		}
		if !ds.BriefAllowed(draft.Scope) {
			reply("数据源或授权已变更，简报未发送。")
			return
		}
		if scheduled && !g.recordRun(scope, "approved") {
			return
		}
		body = g.scrubOutboundKnown(body)
		job := g.newDelivery(b, in.MessageID, []string{body})
		job.MarkDone = !scheduled
		job.Brief = &draft.Scope
		job.AutoBrief = decision.By == approval.ByFullAccess
		job.ID = call
		g.queueDelivery(job, b, nil)
	})
}

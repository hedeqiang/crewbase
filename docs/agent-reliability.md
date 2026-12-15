# Agent 执行与验收

## 怎样判断一次任务是否完成

会话日志里的 `turn/end` 用 `data.input` 关联原始请求。只有 `data.status = completed` 表示本轮成功。工作流还要求本步有可交付的正文。工具交接等主动结束本轮的操作会记录 `stopReason = stop_turn`。

| 状态 | 含义 |
|---|---|
| `incomplete` | 正文为空，或模型因输出上限停止。保留已返回的片段 |
| `refused` | 模型返回了明确的拒答标志 |
| `blocked` | 验收证据不足，或无法确认操作是否已经生效 |
| `waiting_approval` | 审批暂挂，等待后续决定 |
| `failed` / `rejected` | 执行错误、步数耗尽或输入未获准执行 |
| `cancelled` / `interrupted` | 用户停止或宿主关闭 |

队列、回合、工具和审批事件在同一条记录上保存 `phase`。可观察到 `queued`、`claimed`、`running`、`tool_pending`、`tool_completed`、`waiting_user`、`waiting_approval`、`responding` 和终态。正在等待用户回答的回合仍然开放。旧日志可以通过 `Event.TaskPhase()` 读取阶段。

普通对话恢复时保留原会话和执行约束，并重新检查权限。相同工具名与规范化 JSON 参数能复用本轮已记录的成功结果。日志中只有调用、没有结果且无法确认是只读操作时，检查实际效果后再发起新请求。远程系统可能已完成操作，无法保证外部操作恰好执行一次。工作流、例行任务和目标仍使用各自的中断与授权机制。

## 添加验收条件

发送消息和工作流的 agent 步骤支持可选字段 `acceptanceCriteria` 与 `deliverables`。两个列表都必须全部满足，每组最多 16 项。给模型的任务描述应独立说明需要做什么。

```json
{
  "text": "用 write_file 生成 report.md，运行 go test ./...，最后用 JSON 返回含 total 字段的结果。",
  "acceptanceCriteria": ["test:go test ./...", "json:total"],
  "deliverables": ["file:report.md"]
}
```

| 条件 | 可验证的事实 |
|---|---|
| `tool:read_file` | 本轮指定工具有成功调用和结果记录 |
| `test:go test ./...` | 前台 bash 调用的命令与条件完全匹配且成功 |
| `file:report.md` | 本轮 write_file 或 edit_file 成功，且该工作区相对路径仍为普通文件 |
| `answer:文字` | 最终回答包含指定文本 |
| `json:total` | 回答是包含该顶层字段的 JSON 对象 |

工具成功只说明工具报告成功。消息送达、文档内容正确性等业务条件可通过 `agentloop.VerifierKey` 注册额外的 `agentloop.Verifier` 检查。验收器本身不会执行条件中的命令。请勿在条件里填写凭证或隐私信息，条件会进入会话记录。

复杂列表和显式条件会生成本轮计划，记录到 `turn/start` 的 `plan` 中。工作台中已有的计划审批保持生效。缺证据时，在本轮剩余步数内最多补做两次。工具被拒后不会因缺少证据而自动重试。最终的 `verification` 包含结果、证据引用与缺项。使用 `delegate` 时传 `acceptance_criteria` 和 `deliverables`，父 Agent 可从返回值与回执的 `handoff` 读取结果。

## 路由和上下文

自动评分默认关闭。可在现有配置补丁中启用。

```yaml
- id: router
  config:
    adaptive: true
```

仅对已配置且可用的候选模型评分，沿用手选模型、显式任务路由、本地限制和故障切换规则。评分参考任务类型、目录中的能力和价格、上下文窗口、首段输出耗时、总延迟，以及近期模型与工具成功率。统计仅留在进程内。单轮最多累计 6 次重试或切换，等待上限 10 秒。超过 5 秒的显式 Retry-After 会跳过本次等待并保留冷却时间。

上下文统计和执行循环使用相同的校准比例。如果本地低估了最近一次同模型请求的输入用量，触发压缩的阈值最多相对下调 25%。压缩后重新开始校准。旧工具输出保留摘要、关键测试结果和历史定位信息，原始记录仍可回查。

## 使用 Magpie 验收

启动本机 Magpie，并确认 `auto/claude-haiku-5-5` 可用。以下测试使用临时工作区，会消耗模型额度。

```sh
go test -tags live -count=1 -timeout=12m -v ./test/live -run '^TestLive|^Test(ToolUseInSandbox|DelegateToSubagent|FailoverToNextModel|ChannelHandoverWithRealModels)$'
```

测试用真实模型生成回答和工具调用。在指定边界注入限流、异常停止原因、重复调用或日志写入失败，并用真实调用日志截取不同阶段来复现重启。IM 使用内存传输，不会把测试消息发到外部群组。网关不可用时测试会跳过，核验时请检查输出中没有 `SKIP`。

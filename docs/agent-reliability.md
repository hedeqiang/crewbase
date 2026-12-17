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
| `test:go test ./...` | 最近一次命令完全匹配的前台 bash 执行成功。交互终端快照和后台启动不计入。检测到 SSH 主机重启后须有新的测试结果 |
| `file:report.md` | 本轮 write_file 或 edit_file 成功，且该工作区相对路径仍为普通文件。SSH 任务通过原绑定的 SFTP 检查文件元数据，断连时本机同名文件不能作为证据 |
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

## 质量评测

配置回环地址 `CREWBASE_LOCAL_URL`（包含 `/v1`）和 `CREWBASE_LOCAL_MODEL` 后，在仓库根目录执行 `make measure-assistant`。命令会调用指定的真实模型。单人和委派对照测试会读取仓库中的 Go 函数片段，另外 48 个场景使用合成对话、文档和看板数据。每组 12 项，覆盖单人、委派、操作判断、多轮纠错、证据判断、工具选择及最终答复。

每次运行默认在 `bin/quality/` 新建独立目录，保存 `TestLocalPaired.json` 和 `TestLocalScenarios.json`。可用 `CREWBASE_QUALITY_DIR` 指定目录，重复使用同一路径会替换同名报告。报告包含模型、完成时间和每组的正确数、总数、错误用例 ID、耗时、Token、估算费用和未定价次数。报告不写入提示词或回答原文。模型费用为估算值，未定价的请求不能当作免费请求。

默认只记录成绩。设置 `CREWBASE_QUALITY_MIN_PERCENT=90` 后，每组正确率都须达到 90%，即每组至少答对 11 项。成绩过低仍会保存该套报告并返回失败。连接或执行失败导致测试中断时，该套评测没有完整成绩。对比前应核对模型、用例版本和报告时间，避免把上次结果当作本次结果。

## 使用 Magpie 验收

在仓库根目录运行 `make test-magpie`。本机 Magpie 需要启用对话和向量模型，Web 依赖需已安装。测试使用临时目录，消耗真实模型额度。测试范围见 [Makefile](../Makefile)，不向真实群组发送消息。

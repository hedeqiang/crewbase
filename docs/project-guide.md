# Crewbase 项目地图与验收

Crewbase 在本地或自托管服务器上运行。用户从桌面、Web、CLI 或 IM 交给助理一项工作，系统负责选人、执行、请求审批、保留证据和跟进。排查问题先找原始输入，按会话事件追到执行结果。涉及交付时，还要核对实际文件或接收端回执。

## 从哪里进入代码

| 想弄清的问题 | 阅读顺序 | 要核对的结果 |
|---|---|---|
| 这个版本加载了哪些插件？ | [入口](../apps/crewd/main.go) → [配置解析](../apps/launch/launch.go) → [内置组合](../bundles/bundles.go) → [插件宿主](../kernel/kernel.go) | 生效的 Profile、补丁和服务注册 |
| 为什么消息已发出却没完成？ | [消息 API](../features/api/api_messages.go) → [输入队列](../core/agent/queue.go) → [执行循环](../core/agentloop/loop.go)（分阶段：`turn_prepare.go` / `turn_step.go` / `turn_tools.go` / `turn_finish.go`） → [验收](../core/agentloop/verification.go) | 输入 ID、终态、缺失证据和失败原因 |
| 主助理为什么选了这个成员？ | [成员授权](../features/primary/primary.go) → [任务分配与复核](../features/primary/dispatch.go) → [子任务](../features/subagent/subagent.go) | 授权、依赖、读写模式、预算、复核和返工次数 |
| 搭档如何直接管理 Crewbase 配置与恢复快照？ | [主助理权限](../features/primary/primary.go) → [控制面工具](../features/control/control.go) → [网关内调](../features/gateway/invoke.go) → [删除快照](../features/control/snapshots.go) | 本轮有效模式、机主会话校验、对象变更与快照编号 |
| 为什么有审批卡或普通提醒？ | [工具执行](../core/tools/tools.go) → [审批](../capabilities/approval/) → [提醒](../features/alerts/alerts.go) → [IM 网关](../features/im/im.go)（[路由](../features/im/routing.go) / [审批](../features/im/approval.go) / [投递](../features/im/delivery.go)） | 原会话、接收团队、发送时权限和最终决定 |
| 定时工作为什么没按时到达？ | [计算触发时间](../features/schedule/cron.go) → [处理错过的触发](../features/schedule/missed.go) → [记录投递](../features/schedule/delivery.go) → [跟进](../features/followups/followups.go) | 计划时刻、补跑策略、投递键、失败记录和原会话 |
| SSH 断线后还剩什么？ | [编辑器](../apps/web/src/components/RemoteWorkspace.tsx) → [草稿](../features/sshwork/drafts.go) → [恢复原绑定](../features/sshwork/resume.go) → [重启识别](../core/agentloop/ssh_reboot.go) | 草稿版本、原连接、主机启动标记和实际产物 |

默认的 `desktop` 与 `server` 都加载主助理，`sdk` 默认只加载 `base`。可用临时目录查看默认配置，命令打印配置后退出。查看已有安装时，配置可能包含私密信息，分享前请脱敏。

```sh
root=$(mktemp -d)
CREWBASE_PATCH='' go run ./apps/crewd -root "$root" -profile desktop -dump-config
```

## 追踪一次委派

1. 在[会话日志](../core/session/session.go)找到 `input/queued` 和 `input/claimed`。沿同一输入 ID 查看 `turn/start` 和 `turn/end`。重启可能产生多次尝试。
2. 如果使用了 `coordinate`，从主助理工作概览定位步骤、依赖和子会话。每个计划最多 16 步。独立只读任务可以并行，写任务单独执行。验收条件格式有误时整份计划在派发前退出。
3. 在对应会话用调用 ID 配对 `tool/call` 和 `tool/result`。若只看见调用，先核对是否已经产生外部效果。检查 [恢复逻辑](../core/agentloop/recovery.go) 后再决定能否继续。
4. 核对 [验收条件](agent-reliability.md) 和 [独立复核](primary-assistant.md)。只有 `completed` 表示本轮成功。外发任务还要检查接收端是否真正收到、是否重复。SSH 任务要在原远端工作区核对，交互终端快照无法证明测试通过。

## 为单条巡检选择执行模型

在「设置 → 自动化 → 例行巡检」新建或编辑巡检，也可以在 Agent 右侧「定时」页点铅笔。选择「执行模型」后保存。支持推理强度的模型可以单独设置强度。对话转巡检时，这个选项只影响后续执行，不会改变生成草稿所用的模型。

指定模型后，定时触发、立即运行和 Webhook 触发都会优先使用它，模型调用失败时沿用现有故障切换规则。选回「自动」会恢复「设置 → 模型 → 路由与切换 → 按任务分流」的巡检规则和 Agent 自身的模型选择。已有巡检默认保持自动。仅使用本地模型的 Agent 只能选择本地模型。

API 和对话工具都接受 `model`，例如 `provider/model@high`。更新时省略该字段保留原值，传空字符串恢复自动。修改模型不会改变下次触发时间，旧配置下排队的巡检和等待确认的修改会失效。可用 [HTTP 回归测试](../features/teams/routine_model_test.go) 核对重启后的配置和实际模型请求。

## 核对巡检结果

任务可以要求每次都出报告，也可以只在异常时提醒。需要日报时，在任务里写明即使一切正常也要返回当天数据。定时巡检要安静收起（`quiet`），需要本轮有成功的工具观测，且模型回复 `NO_ISSUES`。查找工具、拟定计划和加载技能都不能单独证明检查成功。带有非空事件数据的 Webhook 可以只根据事件内容作判断。

- **检查不完整**（`incomplete`）表示工具被拒、执行出错、缺少结果，或没有返回结论。即使组合命令最后退出码为 0，检测到沙箱拒绝的步骤也会提示。该状态会通知用户并列入晨报的待关注项。
- **需要关注**（`attention`）表示本轮返回了具体报告，例如实测磁盘空间低于告警线。
- **执行失败**（`failed`）表示本轮没有正常完成，例如进程中断或任务定义已变更。

相同工具以相同参数再次成功执行，可消除本轮此前该调用的错误。改用其他命令时，系统无法自动证明两次检查等价，会保留未完成提示。下一轮单独判定。实现见[巡检证据检查](../features/routines/evidence.go)。

### 排查巡检报告缺失

1. 在「运行记录」展开报告，先看检查状态与覆盖范围。SLS 的项目切换受连接授权限制。不同项目各有连接时，使用有权访问这些连接的助手，按连接分别选择日志库。某一项未获授权时，仍可查看其余项目的结果。
2. 再看报告下方各网关确认的段数。群聊要求该助手在通知群的授权范围内，私聊要求原配对仍有效。每段发送前都要核对任务是否变更、数据源是否允许外发和通知设置。禁用或免打扰时会跳过推送。检查未正常完成时只发失败提醒。
3. IM 网关按平台分段发送全文，飞书和 Lark 使用原生消息。报告可以混排文字、列表和表格。每段单独计时，遇到限速时排队等待，整份报告没有固定发送时限。平台返回错误时，运行记录保留已确认的段数和可用的数字错误码。未确认的段落不会盲目重发。平台接收成功不代表群成员已阅读。

桌面通知使用简短预览，晨报和出站 Webhook 继续使用摘要。对旧版本截短的记录，只有同一轮最终答复与旧摘要完全匹配时才能恢复全文。恢复仅影响本机展示，不修改日志，也不触发补发。

## 区分定时触发、入队和送达

以纽约当地时间的 `daily 02:30` 为例。春季时钟从 01:59 跳到 03:00，当天的任务在 03:00 触发。秋季 01:30 出现两次时，`daily 01:30` 只取第一次，逐小时的 `30 * * * *` 则两次都触发。重启补最近一次时沿用同一规则。具体用例见[时区回归测试](../features/schedule/dst_test.go)。

排查漏发时，先对照 `NextFire`、`Miss` 和 `LastKey`，再看 `LastErr`。调度器在调用处理函数前就会保存投递键和尝试次数。如果记录为 `delivery interrupted before confirmation`，进程可能在调用前或收到确认前停止。此时应查原会话的入队记录和接收端回执，避免重复发送。

### 一次性跟进的中断恢复

服务启动时会在注册跟进处理器之前检查中断的单次跟进。原会话里已有同一跟进的有效入队记录时，清理调度端的中断提示。即使用户后来取消了输入，也不会重新投递。没有入队记录时，显示新的补跑或跳过选择，旧确认令牌失效。参与人已变更、日志无法读取或回执冲突时，保留失败状态。此处理只针对 `followup` 的单次询问策略，不自动重发外部消息。

## 本地回归

下列命令在仓库根目录执行，需已安装 [构建依赖](../CONTRIBUTING.md)。它们不启用真实模型或 IM 联调。

```sh
make check-all
(cd apps/web && pnpm build)
```

`make check-all` 等价于 `make check`（`gofmt` + `go vet` + `go test -race ./...`）加 `make check-web`（CSS token、i18n 与前端类型、lint、单元测试）。定位问题时可用较小范围，关闭测试缓存以重新执行。

```sh
go test -race -count=1 ./features/schedule ./features/followups ./features/routines
go test -race -count=1 ./capabilities/approval ./features/im
go test -race -count=1 ./features/primary ./features/subagent ./core/agentloop ./features/sshwork
```

以下用例可离线重放关键路径。涉及文件写入的用例在临时工作区运行。

| 场景 | 自动化用例 |
|---|---|
| 入队前后中断、取消、撤权、确认后再次中断 | [TestInterruptedFollowup](../features/followups/recovery_test.go) |
| 夏令时跳时、回拨、旧截止时间矫正 | [调度回归](../features/schedule/dst_test.go) |
| 飞书原生卡片回调、成员移除、团队变化、重复点击 | [飞书适配器回归](../providers/im/feishu/feishu_test.go) |
| 批量操作期间撤销辅助功能权限 | [TestAccessibilityRevokedBeforeWrite](../features/computertools/computertools_test.go) |
| 两位成员并行核对、一位返工、第三位汇总写文件并验收 | [TestPrimaryReviewedDelivery](../features/subagent/primary_test.go) |
| 写任务不自动返工、撤权和上游失败时阻断依赖 | [TestUnacceptedWorkNeverReachesDependentSteps](../features/primary/primary_test.go) |
| SSH 草稿、远端文件、重启后的测试证据 | [编辑器](../apps/web/scripts/sshDraft.test.ts) · [回环 SSH](../features/sshwork/auth_test.go) · [验收器](../core/agentloop/verification_test.go) |

真实模型的报告格式和阈值见[质量评测](agent-reliability.md#质量评测)。

## 下一轮验收

优先级沿用 [当前待办](../TODO.md)。保留脱敏后的时间、输入 ID、实际结果和未通过原因，按场景分别记录。模拟网关、虚拟时钟、回环 SSH 和真机结果分开统计。

| 优先级 | 场景 | 通过条件 |
|---|---|---|
| P0 | 休眠、断网或重启跨过截止时刻 | 分别验证跳过、补最近一次、询问三种策略。比对原定时刻、实际触发、原会话与接收端回执，失败能定位，已处理的触发不重复 |
| P0 | 飞书第二成员撤权、原生卡片点击、macOS 权限拒绝 | 撤权后旧卡片无法批准，审批内容不跨群，桌面仍能处理有效请求。拒绝系统权限后无写入且有失败记录 |
| P1 | 两位成员并行核对，第三位汇总并复核 | 保存采纳或返工理由、交付物与总耗时。上游受阻时下游不执行，写任务不自动返工 |
| P1 | SSH 断线、重连和远端重启 | 同标签页恢复最近同步的草稿，放弃后不再出现。重启后先核实已提交的工作，交付物和测试均有可核查的远端证据 |
| P2 | 证据不足、工具失败后纠错 | 缺证据时明确列出缺项，同一测试最近一次失败时不得沿用旧成功结果 |

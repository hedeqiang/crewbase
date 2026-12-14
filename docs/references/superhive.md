# SuperHive 协作机制与 Crewbase 的改进

2026-12-15 阅读 [SuperHive 的 09c3399 版本](https://github.com/wangrongding/SuperHive/blob/09c339983e731a98ed751292f379a04dc5969f6d/README.md#L29-L42)。下文对 SuperHive 的判断来自源码和文档。运行验收针对 Crewbase。

## 最值得借鉴的地方

SuperHive 把不同机器上的编码助理放进同一个房间，执行环境和文件留在各自的机器上。它把一句话、一次派发和一次执行分开记录。这样，即使同一条消息交给多人、一人把几条消息合在一轮处理，用户仍有机会知道谁收到了哪条指令。[房间与执行边界](https://github.com/wangrongding/SuperHive/blob/09c339983e731a98ed751292f379a04dc5969f6d/docs/usage.md#L245-L258)和[调用状态解释](https://github.com/wangrongding/SuperHive/blob/09c339983e731a98ed751292f379a04dc5969f6d/packages/protocol/src/invocation-state.ts#L46-L141)体现了这两点。

Crewbase 已有[频道与交接](../../features/channel/channel.go)、[共享任务板](../../features/taskboard/taskboard.go)、[子助理工作树和费用回执](../../features/subagent/subagent.go)以及[数据目录](../../features/datasources/catalog.go)。对经常排查订单的人，最直接的收益是能判断数据库和日志两路分别查到了哪一步，以及能否据此下结论。

例如用户在频道里写「@账务 检查提现状态，@日志 核对回调」，再粘贴一段含邮箱和 @ 名字的日志。账务助理完成一轮、日志助理还在排队时，只能证明前者结束了这一轮。要确认回调是否成功，还需要核对相同的订单、环境和时间范围。

## 已落地的改动

| 原来的问题 | 借鉴的机制 | Crewbase 的实现与边界 |
|---|---|---|
| 代码里的名字可能触发派发，前端只看首位成员 | [有效提及的识别](https://github.com/wangrongding/SuperHive/blob/09c339983e731a98ed751292f379a04dc5969f6d/packages/protocol/src/index.ts#L3532-L3556) | [输入框](../../apps/web/src/lib/channelRouting.ts)在本地预览。[服务端](../../features/channel/routing.go)独立解析，派发前核对收件人。二者共享[测试样例](../../features/channel/testdata/routing.json)。没有有效提及时仍交给负责人，未匹配的名字会提示。 |
| 同时派给多人，用户只能看到第一人的提示 | [按调用追踪进度](https://github.com/wangrongding/SuperHive/blob/09c339983e731a98ed751292f379a04dc5969f6d/docs/usage.md#L271-L282) | 同一条多人消息关联每个成员的队列 ID。[回执](../../apps/web/src/projection.ts)按实际事件更新，合并处理时跟随同一轮，单独被拒绝的输入保留拒绝状态。没有关联 ID 的旧消息不推测结果。 |
| 两个助理可以重复传递同一任务 | [区分重复唤醒和正常委派](https://github.com/wangrongding/SuperHive/blob/09c339983e731a98ed751292f379a04dc5969f6d/apps/server/src/app.ts#L3426-L3464) | [重复交接检查](../../features/channel/handover.go)只针对相同两人、各方向说明和文件引用都相同的连续往返。两次往返后的下一次交接需要确认。正常分工、改派和更新说明仍可继续。文件引用相同不代表文件内容相同，因此由人决定。 |

多人回执中的「本轮完成」只描述模型执行。它不代表查到了业务记录、变更已经验收或外部消息已送达。部分入队失败时，界面列出失败成员，避免整组重发。频道成员仍共享频道上下文，@ 决定由谁处理，不能用来隔离敏感内容。

## 后续优先级

| 顺序 | 使用场景与参考 | 可验收的下一步 |
|---|---|---|
| P1 | 两路结果各自完成，缺少复核结论。[任务会话隔离](https://github.com/wangrongding/SuperHive/blob/09c339983e731a98ed751292f379a04dc5969f6d/packages/superhive/src/bridge.ts#L1111-L1137)和[回执定位原结果](https://github.com/wangrongding/SuperHive/blob/09c339983e731a98ed751292f379a04dc5969f6d/packages/superhive/src/receipt-context.ts#L5-L39) | 在现有任务板上关联原请求、证据、复核人和修订版本。用同一频道的两笔订单交叉返工，验证结论能跳回正确会话，证据不齐时明确缺哪一路。记录总耗时、成本和返工次数，与单助理对照。 |
| P1 | 中断后用户不知道外部操作是否发生。[可恢复条件](https://github.com/wangrongding/SuperHive/blob/09c339983e731a98ed751292f379a04dc5969f6d/packages/protocol/src/invocation-decision.ts#L1-L30) | 复用[队列恢复](../../core/agent/registry.go)和[IM 投递记录](../../features/im/inbox.go)。分别注入未领取、执行中断和外部已接收但回执丢失三种故障。只重试已确认未执行的操作，未知结果先核对。 |
| P2 | 飞书里审批被后续消息淹没。[待处理项重新提示](https://github.com/wangrongding/SuperHive/blob/09c339983e731a98ed751292f379a04dc5969f6d/apps/server/src/im/im-resurface.ts#L117-L143) | 按原网关、会话、账号列出仍有效的审批。重复点击只处理一次，撤权、已决定和仅桌面可见的内容不得再次投递。 |
| 按需 | 多主机协作与更新期间任务接续。[远端加入记录](https://github.com/wangrongding/SuperHive/blob/09c339983e731a98ed751292f379a04dc5969f6d/packages/superhive/src/remote-joins.ts#L1-L13)和[进程接管](https://github.com/wangrongding/SuperHive/blob/09c339983e731a98ed751292f379a04dc5969f6d/packages/superhive/src/restart-handover.ts#L4-L18) | 先验证跨主机断线、撤权和重连时的任务归属。保留各主机的本地权限边界，避免扩大数据源凭据的可见范围。 |

[现有验收记录](../10-assistant-validation.md)中，12 道仓库题的单助理和委派各答对 2 道。该结果不能外推到订单排查，也不足以支持默认增加助理数量。应优先用真实业务任务验证复核能否提高正确率。

本次独立实现沿用 Crewbase 的 Go 会话日志、审批和 Web 投影，未引入 SuperHive 代码、运行时或资源。

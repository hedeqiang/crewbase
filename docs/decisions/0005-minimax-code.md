# ADR-0005 从 MiniMax Code 看 Crewbase 主助理与执行循环的演进

2026-12-25 核对源码。本文记录调研时的基线与取舍。后续已在当前工作区完成四项改造，配置、实测和回退方式见[落地与真机验收](../assistant-rollout.md)。

**建议继续用 Go 的 crewd，先改主助理看到的任务状态，再优化通用模型的上下文。** 适合局部重写的是从任务记录生成摘要的逻辑。保留会话日志、工具执行与审批、子任务、模型适配器、桌面端和移动端。暂缓引入第二个 Agent 运行时、全量 JavaScript 工具编排和数据库迁移。

原因很实际。用户把任务交给搭档以后，需要知道哪件事卡住、最新要求有没有生效、结果能否交付。Crewbase 已经有足够的记录回答这些问题。当前最容易丢失信息的地方是把记录压成给模型看的十行摘要。

## 取样与证据

- MiniMax Code 固定到 [83d6ef8][src]。读取 Git 树、最近 60 个提交及相关源码、测试、配置与说明，按 Git 对象校验了抽取的 62 个文件。根包和 [TUI 清单][pkg] 均为 0.8.5。[旧状态页][status] 还在写 0.7.2。[0.8.5 同步提交][sync] 比论文使用的版本更新，Bunny 在公开说明里仍标为预览。
- Crewbase 基线为当前检出的 `2c4496e5`（v0.9.71）。另对照了本机同一仓库的 `ddf1725f`，其中已有 [2.0 交互提案][v2]。两点之间 `core/` 没有差异，`features/primary` 仅初次见面流程和对应测试有变化。本次只修改当前检出。
- 跨产品的数字取自作者的[论文][paper]。本地实测包括 Crewbase 离线用例、目录规模实验、MiniMax 的两个独立 TypeScript 模块。没有用同一批真实用户任务跑两套完整产品，没有测真实模型账单、真人耗时或托管服务。

### 怎样理解「省 57%」

[论文 §6.5 表 15][bench] 用同一个 M4 检查点，在 230 道任务上按各执行框架默认配置各跑一遍。MiniMax Code 0.8.0 的分数为 57.59，Claude Code 为 58.18，Codex 为 56.90。MiniMax 在快照时还有一项进行中，得分按 229 项算，平均用量按 230 项算。与前两者的配对分差置信区间都跨过零。

| 作者报告的均值 | Claude Code | MiniMax Code | Codex |
|---|---:|---:|---:|
| 每任务原始 token，百万 | 48.23 | 20.68 | 21.31 |
| 每任务加权用量，百万 | 11.16 | 5.01 | 5.03 |

57.1% 是相对 Claude Code 的原始 token 降幅。与 Codex 相比，原始量相差 3.0%，按作者权重只差 0.4%。原始量含缓存读取，表中加权量对缓存读取乘 0.2、输出乘 4。Crewbase 没有参加这次比较。另一个容易误读的数是[注意力分钟数][attention]，作者按可见文本、模拟用户反馈和切换次数折算，不能当作真人计时。

**对 Crewbase 的含义**是每次改动同时看成功率、每个成功交付的总消耗、延迟和打扰次数。只跑模型适配器问答，量不到调度、工具、复核、回报的代价。

## 两条实际执行路径

| 环节 | MiniMax Code | Crewbase 的落点与选择 |
|---|---|---|
| 宿主 | TUI、exec、ACP 经 CliService 进入进程内运行时。开源边界不包含桌面 HTTP 入口。[架构说明][arch] | [插件宿主](../../kernel/) 与 [Gateway](../../features/gateway/) 已支持跨设备、团队和常驻服务。保留 crewd 作为唯一执行方 |
| 主助理 | [Bunny][bunny] 管主会话和任务模型，[工作线][workline] 关联会话与目标，调度和回报在独立的 assignment 服务 | 用现有 [事项合同](../../features/primary/contract.go) 表达原始输入、修订、限制和暂停发布。工作线将来可关联多个事项，不能直接等同团队、频道或文件夹 |
| 调度 | [子任务服务][assignment] 区分派发、重试与后续轮次。[轮次预算][rounds] 能看到脚本内部的依赖调用 | [dispatch.go](../../features/primary/dispatch.go) 已有最多六步的依赖计划、按批次调度和独占写入。[background.go](../../features/primary/background.go) 共享并发额度。保留后台临时只读限制 |
| 交付 | [复核门槛][gate] 开启且任务关联复核时，协调者须读取当前修订的复核结果才可收尾 | [reports.go](../../features/primary/reports.go) 已区分排队、执行、复核、回报和答复序号。保留真正的回合回执，避免把复核通过展示成已送达 |
| 上下文 | 工具和技能按压缩窗口稳定前缀，分段压缩支持后台生成、提交前重算 | [工具规划](../../core/agentloop/toolsearch.go)、[技能预算](../../features/skills/catalog.go)、[压缩](../../features/compaction/compaction.go) 均已存在。先定位哪类请求丢失前缀，再按适配器改 |
| 复用 | [脚本、Skills、插件与 SDK][readme] 复用工具及交互 | [proactive.go](../../features/primary/proactive.go) 已能识别重复的成功只读任务。优先追踪用户确认创建后是否再次成功使用，暂不自动安装或授予权限 |

### 已改造的场景

假设搭档昨天查完一份报告，但最终答复生成失败。今天又完成了十二个小步骤。此时询问「还有什么没交给我」，原来的 `digest()` 按记录新增顺序倒排后直接取十条，模型收到的全是已完成的小步骤。即使旧任务的 `Report` 从排队变成失败，原 `briefKey` 所看见的执行状态仍然是 `completed`。

MiniMax 的 [task-delta.ts][delta] 将变化按类别排序，只列十条，剩余按类别计数。被计数的任务仍可留待后续展示。[投递基线][baseline] 记录哪些状态已进入主会话，按会话持久化，并防止老快照覆盖更新。[snapshot.service.ts][snapshot] 区分首次全量和后续差量。这里的“进入主会话”和最终用户收到答复是两件事。

本次改在 [overview.go](../../features/primary/overview.go) 和 [proactive.go](../../features/primary/proactive.go)，沿用 [工作面板](../../apps/web/src/lib/matters.ts) 对当前版本和回执的判定。面板按事项归类，模型摘要仍以步骤为单位。

1. 按会话和事项取最高版本，保留这个版本的所有步骤。无事项编号的旧记录独立处理。新版本已取消时，旧失败不会复活。
2. 摘要先放受阻、失败、中断、回报失败，再放进行中、已完成、已取消。同类保留原来从新到旧的顺序。后台步骤要有送达状态和正数答复序号才归入已完成。
3. 仍只发十条明细。其余步骤通过 `omittedSteps` 按类别计数。仅用于私人 `primary_overview` 和简报。原始记录、面板、成员评分、群聊摘要、工具权限和消息发送路径不变。
4. 自动简报比较当前版本，单独识别回报失败。正常的等待转排队不会单独触发简报。仍须满足已启用、到时、空闲、有预算、非勿扰等条件，每天最多一次。

| 离线回归 | 原行为 | 改造后 |
|---|---|---|
| 4 个待跟进或进行中步骤后追加 12 个已完成步骤 | 前 10 条全部是已完成 | 前 4 条保留全部待跟进及进行中步骤，另 6 个已完成只计数 |
| 相同事项有旧版失败和新版完成，另一会话有同名事项 | 旧失败与新版一起出现 | 只展示各会话的当前版本，同版多步均保留 |
| 任务执行成功后发生回报失败 | 自动简报变化检测漏报 | 下一次符合条件的检查可识别失败 |
| 11 个失败步骤，另有复核中、未确认送达、已交付和取消 | 无溢出说明 | 展示 10 条失败，其余四类分别计数 |

前三项已按先失败再通过验证，第四项补测边界。测试覆盖的是进入模型的数据和简报排队，最终措辞仍由模型决定。[回归用例](../../features/primary/overview_test.go)

**首轮修正遗留的边界**。连续十个以上同级阻塞时，靠后的步骤只有数量，模型重复查询也可能看不到明细。当前简报键记录调度时的状态，尚未记录哪几条具体内容进入了成功答复。旧版键包含历史修订，升级后已启用简报的用户可能多遇到一次变化判断。

### 交付记录的设计依据

建议把“模型读过”“已生成用户答复”“外部渠道确认投递”分开记录，原始 `session.v1.jsonl` 继续作为回放依据。先限定在机主桌面主会话。

- 生成摘要时只选有权展示的记录。按会话、事项、版本、步骤、回报尝试号和状态生成可比较的标识。只计数的步骤不推进已展示位置。
- 用输入 ID 关联本次选中的标识，等非空答复与成功的 `turn/end` 都落盘后，才记录本次答复覆盖范围。不能凭入队、模型开始返回文字或工具执行成功推进。进入上下文并不能证明模型逐条提到了它，必要时由 UI 显示确定性的明细。
- 重启从日志重建。新版本、撤权、工作区切换、撤回和分支都重新核对。状态文件可加速查询，不覆盖日志。只有回报失败时允许重报已有证据，不能自动重做写入。
- 2.0 指挥台可复用该读模型显示「正在做、卡在哪里、交付了什么」。待决中心只放当前用户确实能处理的审批、提问和接管。执行失败可以进入跟进列表，无须生成一条新的审批。

## 上下文和工具的实测

### 先控制目录大小，再考虑冻结

MiniMax 的 [工具窗口][window] 将本轮可执行定义和模型已见的定义分开处理。新增、移除、参数变化等通过[更新提示][catalog]传达。默认目录预算为 2,000 个估算 token，保留分组标题，整组明细放不下就省略。该数值不能当作所有标题总和的硬上限。[非 PTC 默认预算][options] 为 27,500，还要看上下文比例与数量上限。[技能窗口][skills] 支持先记录如果冻结能避免哪些变化，预览请求不会提交状态。

Crewbase 的通用路径已有 BM25、[中文短语扩展](../../core/tools/query.go)、精确选择和冷启动提升。原生搜索有自己的路径。默认自动延迟阈值为 30 个工具、窗口的 10% 或约 2,560 token。[OpenAI 适配器](../../providers/llm/openai/prefix.go) 已对部分模型做前缀维护，包括追加工具和重建判断。通用路径的 `searchSection` 仍遍历所有组，技能目录冻结使用热度时也会重新读当前可见清单。

两项本机实验均未请求模型。

- **已有工具测试**。`TestSchemaSizeOf180Tools` 的实际断言为 29 个常驻加 150 个样例工具。全部直发时 179 个定义，序列化定义与系统文本合计 66,007 字节，请求估算 16,521 token。自动延迟后 31 个定义加目录，9,175 字节，请求估算 2,293 token。约减少 86.1% 是既有能力，未计后续搜索和调用往返。
- **固定工具数量，改变分组**。给 `searchSection` 传入 150 个延迟工具，第 i 个名字用 Go 的 `fmt.Sprintf("server_%03d__get_report_%03d", i%n, i)`，i 从 0 到 149，n 为组数。用 [llm.EstimateTokens](../../core/llm/llm.go) 只算目录。以下数字来自合成数据，不能推断用户安装分布或实际账单。

| 组数 | 1 | 10 | 30 | 50 | 75 | 150 |
|---|---:|---:|---:|---:|---:|---:|
| 目录估算 token | 134 | 420 | 1,002 | 1,202 | 1,452 | 2,202 |

优先给通用目录加独立预算，先保留内置组和完整的组名、数量，再分配示例。标题也超限时给出总量和分页入口，中文检索和精确选择仍查全量已授权工具。对相同请求回放安装、断开、改参数、撤权、压缩、切换模型六类变化。只记录前缀首次变化位置、类别和大小。撤权立即生效，有隐私范围变化就重建，不复用旧目录。确认实际缓存读取有收益后，再决定是否按会话冻结。

### 分段压缩

MiniMax 在启用分段策略时，[后台生成候选摘要][bg]，到[提交点][commit]再计入尾部、外部状态和下一次请求开销，按预算接受、推迟或放弃。Crewbase 目前在 [step](../../core/agentloop/loop.go) 内同步调用压缩，已有按会话互斥、收益判断、提取式降级、历史检索和[关键约束保留](../../features/compaction/continuity.go)。

先按模型量压缩前后的等待时间、实际回收量和重读率。若等待确实集中在长任务，后台只处理已结束的完整回合，绑定会话、Agent、压缩基点、截止序号和来源版本。新消息作为尾部保留，回退和来源变化使候选失效。提交前重新检查最新授权、预算和工具调用配对，窗口溢出仍走同步恢复。优先测「压缩期间用户撤销发布」和「跨模型切换后窗口缩小」。

## 程序化工具调用值不值得做

[论文 §3.3 表 4][ptcbench] 的编码组请求均值从 73.4 降至 52.8，原始用量下降 23%。GDPval 组用量下降 44%，均分从 81.9 降到 80.2，作者没有据此认定质量达标。Crewbase 面向通用助理，应单独评估检索、交付文档、代码修改三类任务。

源码中真正有迁移价值的是[子调用调度][scheduler]、[运行限制][quickjs]和[中断恢复][crash]。本机以 Bun 1.2.19 直接导入调度器，依次提交五个并行任务、一个独占任务、一个后来的并行任务，每个模拟等待 10 ms。峰值并行数为 4，前五个都结束后才启动独占任务，最后一个不会插队。另直接调用[复核分级][tier]，一份文件、两条主观标准在 1,500 和 1,501 字节时分别进入轻量和标准复核，100,000 字节分为 19 和 20 份时分别进入标准和重度复核，单份 200,000 字节进入重度复核。这些是源码分支实测，未验证所有产品入口是否启用。

Crewbase [已有最多八路的安全只读调用](../../core/agentloop/loop.go)，也已有[浏览器批处理](../../features/browsertools/tools2.go)。应先解决「一次查很多文件，模型只需要最后三条证据」的成本。优先试一个可关闭的只读批量查询，限定内置读取和搜索，支持结构化筛选、条数上限、引用回查。保留原始工具调用和结果的审计路径，单独控制返回模型的投影，防止外层摘要和内层全文重复进上下文。

每个子调用仍走 [Registry.Run](../../core/tools/tools.go)，重查当前权限、路径、取消和预算。失败只影响有关结果。发现权限变化则停止相关操作。重启后结果未知的动作不可自动重放。暂不开放任意 JS、写入、外发、跨成员调用或通用 MCP 批处理。若只读批处理没有降低每次有效交付的总消耗，停止扩展。

## 可独立验证的产品选项

**可选接入 mcode**。沿用 [ADR-0004](0004-local-agent-delegation.md) 的 [localagent](../../features/localagent/config.go) 驱动。已有 MiniMax 模型支持与使用本机编码 CLI 是两种能力。[官方 SDK][sdk] 也是每回合启动一次 `mcode exec --output-format stream-json --input - --input-format json`，后续用会话 ID 继续。可由 Go 直接读公开协议，按 item ID 合并事件，核对终态和退出码，缓存用量单列。headless 无交互审批，不能把 `smart/full/off` 直接映射为 Crewbase 的三档隔离。先验证宿主沙箱、受信任的程序路径、凭据隔离、取消、协议错误和文件证据。无法满足时不展示对应执行模式。本次未接入或启动 CLI。

## 推进顺序与验收

| 顺序 | 范围 | 合入前应看到的证据 |
|---|---|---|
| 1 | 本次摘要修正，下一步补差量与已展示记录 | 同一事项改口、取消、重启、回报失败、跨会话同名、超过十条时均无过期明细、漏计或重复执行 |
| 2 | 给通用目录设预算，测前缀变化 | 固定模型与任务，比较中英文检索命中、首个有效调用、总请求数、实际缓存读写、失败重试与总费用 |
| 3 | 在只读检索上试批处理 | 同一任务比较直调、现有并行、批处理。每条结论能定位原始证据，权限拒绝和取消能生效 |
| 4 | 分段压缩与可选 CLI 驱动 | 验证长任务等待和更正保留情况。CLI 必须通过隔离与中断恢复测试 |

建议共用六组固定任务，包括跨日回报、用户更正、十条以上并发事项、多 MCP 中文查询、大量文件提取、压缩后继续交付。固定模型版本、推理力度、工具集、起始仓库和判分器，先跑离线故障注入，再做成对实模评测。失败与超时计入分母，所有尝试的费用除以通过验收的交付数，零通过时单独标记。分别报告机器验收、用户采纳、返工、人工介入次数和端到端 P95。未知费用保留未知。预先约定可接受的质量差，样本不足时只报告观察结果。撤权后继续执行、重复外发、跨会话泄漏和旧版结果冒充交付任一出现即停用实验路径。

以下离线检查无需模型密钥。实模回归另用 `make test-assistant-rollout`，会产生模型用量。

```sh
GOWORK=off go test -count=1 -v ./features/primary -run '^Test(Digest|Brief|GroupChecks|Overview|Report|Correction|Coalesce|ResumeOnly)'
GOWORK=off go test -count=1 -v ./core/agentloop -run '^TestSchemaSizeOf180Tools$'
GOWORK=off go vet ./...
GOWORK=off go test -race -count=1 ./...
```

本轮简报新增了会话事件，批量读取为子调用增加可选的父调用编号。旧日志无需迁移。本文借鉴机制，未复制上游实现。若日后引入源码或分发组件，逐项核对[许可说明][license]。第一方默认 MIT，sandbox-runtime 及其他第三方文件有各自声明。

[paper]: https://arxiv.org/html/2612.13801v1
[bench]: https://arxiv.org/html/2612.13801v1#S6.SS5
[attention]: https://arxiv.org/html/2612.13801v1#S4.SS2
[ptcbench]: https://arxiv.org/html/2612.13801v1#S3.SS3
[v2]: https://github.com/hedeqiang/crewbase/blob/6e81199428f95c1255898ea054cbf0b3aa84b054/docs/03-ux-design-v2.md
[src]: https://github.com/MiniMax-AI/minimax-code/tree/83d6ef829e74471eef2ab0adfac9fad361c71967
[pkg]: https://github.com/MiniMax-AI/minimax-code/blob/83d6ef829e74471eef2ab0adfac9fad361c71967/packages/tui/package.json
[status]: https://github.com/MiniMax-AI/minimax-code/blob/83d6ef829e74471eef2ab0adfac9fad361c71967/docs/open-source-status.md
[sync]: https://github.com/MiniMax-AI/minimax-code/commit/bafeb38276f881d152fbb17848f81f3b063cdc9a
[arch]: https://github.com/MiniMax-AI/minimax-code/blob/83d6ef829e74471eef2ab0adfac9fad361c71967/docs/architecture.md
[readme]: https://github.com/MiniMax-AI/minimax-code/blob/83d6ef829e74471eef2ab0adfac9fad361c71967/README_ZH.md
[bunny]: https://github.com/MiniMax-AI/minimax-code/blob/83d6ef829e74471eef2ab0adfac9fad361c71967/packages/local-runtime-v2/src/service/bunny/orchestration/bunny.service.ts
[workline]: https://github.com/MiniMax-AI/minimax-code/blob/83d6ef829e74471eef2ab0adfac9fad361c71967/packages/local-runtime-v2/src/service/bunny/orchestration/workline.service.ts
[assignment]: https://github.com/MiniMax-AI/minimax-code/blob/83d6ef829e74471eef2ab0adfac9fad361c71967/packages/local-runtime-v2/src/service/assignment/orchestration/assignment.service.ts
[rounds]: https://github.com/MiniMax-AI/minimax-code/blob/83d6ef829e74471eef2ab0adfac9fad361c71967/packages/local-runtime-v2/src/service/bunny/round-budget.ts
[gate]: https://github.com/MiniMax-AI/minimax-code/blob/83d6ef829e74471eef2ab0adfac9fad361c71967/packages/local-runtime-v2/src/service/assignment/verdict/verdict-gate.ts
[delta]: https://github.com/MiniMax-AI/minimax-code/blob/83d6ef829e74471eef2ab0adfac9fad361c71967/packages/local-runtime-v2/src/service/assignment/state/task-delta.ts
[baseline]: https://github.com/MiniMax-AI/minimax-code/blob/83d6ef829e74471eef2ab0adfac9fad361c71967/packages/local-runtime-v2/src/service/assignment/state/delivery-baseline.repository.ts
[snapshot]: https://github.com/MiniMax-AI/minimax-code/blob/83d6ef829e74471eef2ab0adfac9fad361c71967/packages/local-runtime-v2/src/service/assignment/orchestration/snapshot.service.ts
[window]: https://github.com/MiniMax-AI/minimax-code/blob/83d6ef829e74471eef2ab0adfac9fad361c71967/packages/agent-tools/src/mcp-disclosure/window.ts
[catalog]: https://github.com/MiniMax-AI/minimax-code/blob/83d6ef829e74471eef2ab0adfac9fad361c71967/packages/agent-tools/src/mcp-disclosure/catalog.ts
[options]: https://github.com/MiniMax-AI/minimax-code/blob/83d6ef829e74471eef2ab0adfac9fad361c71967/packages/agent-tools/src/mcp-disclosure/options.ts
[skills]: https://github.com/MiniMax-AI/minimax-code/blob/83d6ef829e74471eef2ab0adfac9fad361c71967/packages/agent-tools/src/skill-catalog-window/plan.ts
[bg]: https://github.com/MiniMax-AI/minimax-code/blob/83d6ef829e74471eef2ab0adfac9fad361c71967/packages/local-runtime-v2/src/service/turn-system/compaction/segment/coordinator/background.ts
[commit]: https://github.com/MiniMax-AI/minimax-code/blob/83d6ef829e74471eef2ab0adfac9fad361c71967/packages/local-runtime-v2/src/service/turn-system/compaction/segment/coordinator/commit.ts
[scheduler]: https://github.com/MiniMax-AI/minimax-code/blob/83d6ef829e74471eef2ab0adfac9fad361c71967/packages/harness/src/agent-host/execution/ptc/child/subcall-scheduler.ts
[quickjs]: https://github.com/MiniMax-AI/minimax-code/blob/83d6ef829e74471eef2ab0adfac9fad361c71967/packages/harness/src/agent-host/runner/ptc/quickjs-runtime.ts
[crash]: https://github.com/MiniMax-AI/minimax-code/blob/83d6ef829e74471eef2ab0adfac9fad361c71967/packages/local-runtime-v2/src/service/session-system/messages/ptc/crash-recovery.ts
[tier]: https://github.com/MiniMax-AI/minimax-code/blob/83d6ef829e74471eef2ab0adfac9fad361c71967/packages/local-runtime-v2/src/service/assignment/review-checks/review-tier.ts
[sdk]: https://github.com/MiniMax-AI/minimax-code/blob/83d6ef829e74471eef2ab0adfac9fad361c71967/packages/code-sdk/README.md
[license]: https://github.com/MiniMax-AI/minimax-code/blob/83d6ef829e74471eef2ab0adfac9fad361c71967/LICENSE-STATUS.md

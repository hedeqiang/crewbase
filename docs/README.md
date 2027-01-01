# Crewbase 文档

Crewbase 是一个 Local-First、模型无关、插件优先的开源多 Agent 协作工作台：接上你已有的模型（API、magpie 网关）和本地算力，组建一支可审计、可自托管、可商用的 AI 团队。

## 文档目录

| 文档 | 内容 | 主要读者 |
|---|---|---|
| [项目地图与验收](project-guide.md) | 从用户任务追踪到代码、执行记录和验收场景 | 全员 |
| [01 产品需求](01-product-requirements.md) | 场景、定位、用户、功能需求（带优先级与编号）、非功能需求、指标、协议 | 全员 |
| [03 交互设计](03-ux-design.md) | 设计原则、视觉风格、窗口结构、核心流程、页面规格 | 设计、前端 |
| [04 技术架构](04-architecture.md) | 分层、进程模型、选型、目录、存储、关键流程、部署 | 工程 |
| [05 插件系统](05-plugin-system.md) | **核心**：插件、上下文、事件分发、副作用、作用域、能力、会话日志、工具流水线、Profile、运行形态、界面插槽 | 工程、插件开发者 |
| [06 安全模型](06-security-model.md) | 威胁模型、三档运行模式、规则引擎、审批、凭证、插件安全、远程 | 工程、安全 |
| [当前待办](../TODO.md) | 尚未完成的功能和验证工作 | 全员 |
| [术语表](glossary.md) | 统一用词 | 全员 |
| [品牌与图标](brand/README.md) | Lookout 产品标识、Agent 头像与厂商图标规范 | 设计、前端 |
| [主助理](primary-assistant.md) | 本机与系统管理、成员授权、委派复核、个人记忆与 IM 群聊/私聊 | 用户、工程 |
| [个人记忆](personal-memory.md) | 私聊作用域、自动学习与召回、待办复查、纠正与遗忘 | 用户、工程、测试 |
| [Agent 执行与验收](agent-reliability.md) | 任务恢复、验收条件、自动路由和 Magpie 回归测试 | 工程、测试 |
| [上下文与模型用量](harness-cost.md) | 工具与 Skill 预算、只读批量提取、MCP 休眠、后台压缩与用量明细 | 工程、测试 |
| [Git 协作与代码评审](git.md) | 共享工作区、工作树、冻结锁、分支评审、合入与 GitHub PR | 用户、工程 |
| [Webhook 进出](webhooks.md) | 入站验签与条件过滤、经中继接收、出站签名推送与重试 | 用户、工程 |
| [指标问数与主动预警](09-metric-analytics.md) | 数据源连接、指标口径、图表与主动预警配置 | 用户 |
| [预览与页面答复](previews.md) | 链接卡片、右侧预览面板与 `show_page` 检查展示 | 工程 |
| [在聊天里做视频](local-video.md) | 本机剪辑动画渲染与 ComfyUI 本地视频生成 | 用户、工程 |
| [电脑操作](computer-use.md) | macOS 上操作应用：权限、确认、动作 | 工程 |
| [Agent 工作室自主日常](office-daily-life.md) | 工作室午休、茶歇、轻互动与工作优先策略（参考：[工作室调研](agent-world-research.md)） | 产品、前端 |
| [Open Agent Artifacts](agentdocs.md) | 连接自托管团队作品与文档服务器：每个 Agent 独立身份，评论 @ 它自动领任务 | 用户、工程 |
| [Open Artifacts](open-artifact.md) | 可直接编辑与导出的工作区交互产物集成 | 用户、工程 |
| [Artideck](artideck.md) | Artideck 本地运行时与预览集成 | 用户、工程 |
| [桌面端](desktop.md) | Crewbase.app（MyGo）构建、内置浏览器、原生终端、自动更新与窗口行为 | 工程 |
| [iOS 客户端](ios.md) | 移动端伴侣架构、双通道接入与模拟器 / 真机构建 | 工程 |
| [部署指南](deploy.md) | Linux systemd、Docker Compose、阿里云、AWS、中继与远端文本节点 | 运维、工程 |
| [发版说明](release.md) | `v*` 标签流水线、通用包签名、更新密钥与增量更新 | 维护者 |
| [ADR-0001 插件优先的内核](decisions/0001-plugin-first-kernel.md) | 为什么采用插件内核、为什么用 Go 移植而不是 fork（已接受） | 工程 |
| [ADR-0002 插件分四档运行](decisions/0002-plugin-runtime-tiers.md) | 内置 / 进程外 / WASM / 内容型（已接受） | 工程 |
| [ADR-0003 团队](decisions/0003-teams.md) | 主机 → 团队 → 频道；团队是人 + Agent 的编组与共享资源边界（已实现） | 产品、工程 |
| [ADR-0004 本机 Agent 任务委派](decisions/0004-local-agent-delegation.md) | 本机 CLI（Codex / Antigravity / Claude Code）接入与账号隔离（已采纳） | 产品、工程 |
| [ADR-0005 MiniMax Code 调研](decisions/0005-minimax-code.md) | 主助理摘要、回报、工具预算与执行循环的改造取舍及离线实测（已采纳） | 产品、工程、测试 |

## 建议阅读顺序

- **第一次了解项目**：01 → 03 → [当前待办](../TODO.md)
- **准备写代码**：04 → 05 → 06 → 架构决策记录
- **准备写插件**：05（重点第 2、5、7、9、10 节）→ 06 第 7 节

## 文档约定

- 需求用编号引用（如 `M-4`、`S-3`），设计与代码评审中引用编号而不是复述。
- 重大技术决策写成 ADR，放在 `decisions/`，状态为「提议 → 接受 / 否决 / 被取代」。
- 引用外部产品的事实（价格、许可证、功能）需注明来源与核实日期；未核实的写明「待核实」。

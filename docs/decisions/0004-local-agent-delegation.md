# ADR-0004 本机 Agent 进程驱动与直选协同

已采纳 · 2026-12-17

## 背景

开发者本机通常已安装并登录了原厂编码 Agent CLI（**Codex**、**Antigravity**、**Claude Code**）。这些原厂工具拥有各自深度调优的提示词、代码检索、补丁引擎与上下文管理；用户希望像在 Orca 中一样，打开 Crewbase 就能直接选择本机 Agent 在隔离分支上干活，同时复用 Crewbase 的跨端审批卡、代码 Diff 评审、频道多角色交接与主助理协同。

在 `0.5.12`（提交 `42ec0b5`）之前，项目曾将外部 CLI 作为 `providers/llm/acp` 接入 **LLM 模型路由层（`llm.Registry`）**，并在启动时自动跑进程探测模型列表、默认直读 `~/.claude` 与 `~/.codex` 的本地会话文件、在限流时跨厂商自动切流。这种「把个人订阅 CLI 当作后台通用大模型推理网关」的分层既容易被后台压缩、自动标题、定时任务和多人 IM 误触发，也增加了误用个人订阅和读取私有会话的风险。

## 决策

1. **在 Agent 驱动层（而非 `llm.Registry`）接入本机 Agent**
   - `agent.Spec` 新增 `LocalAgent`（`codex` | `antigravity` | `claude-code`）及 Git 工作树隔离元数据（`ProjectRoot`、`WorktreeID`、`WorktreeMode`）。
   - 本机 Agent **绝不注册为 `llm.Adapter`**：路由自动切换、上下文自动压缩、标题生成、记忆提炼、模型目录探测均只针对 `llm.Registry`，永远不会后台隐式调用本机 CLI。
   - `@crewbase/agent-loop` 保持每个 Agent 单一队列消费协程；当回合目标为 `LocalAgent` 时，分派给 `@crewbase/local-agent` 驱动服务执行，并将输出投影为标准的 `session.v1.jsonl` 事件（`turn/start`、`agent/stream`、`tool/call`、`tool/result`、`approval/asked`、`approval/decided`、`message/assistant`、`turn/end`）。

2. **像 Orca 一样直接选择，默认独立 Git Worktree**
   - 用户可在**欢迎页、对话输入框选择器（`ModelPicker`）、新建/编辑常驻 Agent、共享频道**中直接选择已安装的本机 Agent，无需先配置 API Key。
   - 当为本机 Agent 选择 Git 仓库目录时，**默认自动在 `<root>/worktrees/<repo>/<id>` 创建独立 Git Worktree 与分支**（可在输入框目录菜单显式切换为「直接在原项目目录工作」），避免多个本机 Agent 并行修改同一工作树产生冲突，并与右侧「代码」「变更」「文件」「终端」面板无缝联动。
   - 创建 Git 工作树失败、已有工作树丢失或指向其他仓库时停止。普通非 Git 目录直接使用所选目录。独立 worktree 仍共享 Git 元数据，不能隔离读取、网络、凭据或系统权限。切换驱动前需要等当前任务结束。
   - 被动检查只证明程序存在。登录在系统终端完成。冷启动只从 Crewbase 恢复同一 Agent、同一 CLI 的有限历史，当前引用、附件、角色与技能仍可能发往厂商。

## 官方支持范围与实现核对

核实日期为 2026-12-17。以下范围适用于未修改的官方程序。自定义可执行文件与用户配置的插件、hooks、MCP 服务需由用户自行信任。Crewbase 无法验证这些程序是否保持原版。

| 程序 | 官方依据 | 本项目处理 |
|---|---|---|
| Codex | [OpenAI 编程接口说明](https://developers.openai.com/blog/codex-as-a-platform) 和 [app-server](https://developers.openai.com/codex/app-server) 支持本地进程、会话、事件和审批。[使用条款](https://openai.com/policies/terms-of-use/)限制账号共享。 | stdio 启动，临时线程，审批路由给 user。按[审批迁移说明](https://developers.openai.com/codex/agent-approvals-security)弃用 untrusted。询问模式使用 read-only 与 on-request。未能判断权限范围的额外授权返回空权限。未集成第三方 OAuth 或额度共享。 |
| Antigravity | [Google 正式条款](https://antigravity.google/terms/)明确允许原版运行时经 ACP 接入第三方界面或作为子 Agent，禁止原始推理代理、绕过运行时和多人共用个人权益。 | 通过 [agy acp](https://antigravity.google/docs/ide/extensions/acp/) 启动，非完全权限模式加 --sandbox，并显式选择 default 或 plan。缺少匹配的单次批准或拒绝选项时取消。plan 侧重规划，不能当作强制只读隔离。 |
| Claude Code | [公开 CLI 参考](https://code.claude.com/docs/en/cli-reference)包含流式 JSON，审批工具文档描述 MCP 工具。[官方 Python SDK 源码](https://github.com/anthropics/claude-agent-sdk-python/blob/main/src/claude_agent_sdk/_internal/query.py)包含 can_use_tool 控制流。未确认自建 stdio 控制通道属于稳定公开接口。[官方商业与认证条件](https://code.claude.com/docs/en/legal-and-compliance)要求核对商业条款、保持认证方式、由用户自行认证付费，禁止代用户路由个人订阅。 | 未配置时默认停用，设置页标明实验性。启用后仅允许本人直接单聊，不参与频道、自动委派或后台推理。只用模拟 CLI 回归。公开分发前仍需核对适用条款及真实版本行为。 |

## 必须保持的边界

- 启动器不主动查账号、读取认证文件和钥匙串、探测额度、复制会话库或注入厂商密钥。子进程仍然拥有自身正常认证能力。仅传递必要的环境变量，移除 SSH 代理套接字及 URL 中含认证信息的代理。CLI 输出和错误可能携带敏感信息，脱敏不能证明从未接收任何敏感字节。要求绝对隔离时不要使用同用户下的结构化进程驱动。
- 本机 Agent 的流式输出和最终回复沿用普通模型的 `llm/stream` 和 `agent/response` 处理流程。邮箱和普通链接按原文展示。外部工具参数、成功结果和审批预览直接写入会话，使用通用密钥规则。失败工具的诊断信息另行遮盖邮箱和登录链接，CLI 登录报错不展示原始错误内容。
- 直接调用需本人本地桌面或本人配对设备。主助理私聊通过配对和实时访问检查后才能委派。普通 IM、群聊、定时任务、Webhook 和未授权交接都不能直接启动 CLI。频道内 Agent 通过委派或 `handover` 工具发起的内部协作可以自动把工作传给 Codex 或 Antigravity，不重复要求人确认；Claude Code 仍只允许本人单独会话。消息正文、个人记忆标记和子任务标签不授予权限。其他成员不得借用主机的个人订阅。
- 宿主仅能审批官方 CLI 实际发来的请求。原生配置、预授权及 hooks 可能自行执行。撤销或降级权限时回收相关进程，取消或失败后不复用旧连接，中断的本机回合不自动重放。
- 外部工具事件带 `external` 标记，只用于展示。缺少完成回执的调用不能记成功。现有 `tool:`、`file:`、`test:` 验收不采信外部自报。宿主自动复跑外部任务的测试尚未实现，需要独立核对成果。
- Linux、Windows 和 macOS 的子进程、系统权限及沙箱行为需分别实测。本轮只在 macOS 做真机验证。

## 回归

```sh
go test -race ./...
CREWBASE_LIVE_LOCALAGENT=1 go test -race -count=1 -v ./features/localagent -run '^TestLiveAntigravityAndCodexE2E$'
```

第二条命令会消耗本机 Codex 和 Antigravity 使用量。在临时 Git 仓库分别验证问答、写入指定文件和原检出目录未出现该文件，拒绝额外审批。缺少程序或未登录时检查子测试是否跳过。真实 Claude Code 不在测试列表内。

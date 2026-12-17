# ADR-0004 本机 Agent 进程驱动与直选协同

已采纳 · 2026-12-17

## 背景

开发者本机通常已安装并登录了原厂编码 Agent CLI（**Codex**、**Antigravity**、**Claude Code**）。这些原厂工具拥有各自深度调优的提示词、代码检索、补丁引擎与上下文管理；用户希望像在 Orca 中一样，打开 Crewbase 就能直接选择本机 Agent 在隔离分支上干活，同时复用 Crewbase 的跨端审批卡、代码 Diff 评审、频道多角色交接与主助理协同。

在 `0.5.12`（提交 `42ec0b5`）之前，项目曾将外部 CLI 作为 `providers/llm/acp` 接入 **LLM 模型路由层（`llm.Registry`）**，并在启动时自动跑进程探测模型列表、默认直读 `~/.claude` 与 `~/.codex` 的本地会话文件、在限流时跨厂商自动切流。这种「把个人订阅 CLI 当作后台通用大模型推理网关」的分层既容易被后台压缩、自动标题、定时任务和多人 IM 误触发，也触碰了厂商禁止提取/代理订阅凭据与读取私有会话存储的合规边界。

## 决策

1. **在 Agent 驱动层（而非 `llm.Registry`）接入本机 Agent**
   - `agent.Spec` 新增 `LocalAgent`（`codex` | `antigravity` | `claude-code`）及 Git 工作树隔离元数据（`ProjectRoot`、`WorktreeID`、`WorktreeMode`）。
   - 本机 Agent **绝不注册为 `llm.Adapter`**：路由自动切换、上下文自动压缩、标题生成、记忆提炼、模型目录探测均只针对 `llm.Registry`，永远不会后台隐式调用本机 CLI。
   - `@crewbase/agent-loop` 保持每个 Agent 单一队列消费协程；当回合目标为 `LocalAgent` 时，无竞态分派给新增的 `@crewbase/localagent` 驱动服务执行，并将输出投影为标准的 `session.v1.jsonl` 事件（`turn/start`、`agent/stream`、`tool/call`、`tool/result`、`approval/asked`、`approval/decided`、`message/assistant`、`turn/end`）。

2. **像 Orca 一样直接选择，默认独立 Git Worktree**
   - 用户可在**欢迎页、对话输入框选择器（`ModelPicker`）、新建/编辑常驻 Agent、共享频道**中直接选择已安装的本机 Agent，无需先配置 API Key。
   - 当为本机 Agent 选择 Git 仓库目录时，**默认自动在 `<root>/worktrees/<repo>/<id>` 创建独立 Git Worktree 与分支**（可在输入框目录菜单显式切换为「直接在原项目目录工作」），避免多个本机 Agent 并行修改同一工作树产生冲突，并与右侧「代码」「变更」「文件」「终端」面板无缝联动。
   - 同时保留右侧「终端」面板一键打开原版 CLI 交互界面，供用户自行完成官方登录或手动执行终端指令。

3. **直接对接三家官方原生 `stdio` 协议（零 `npx` 第三方桥接包）**
   - **Antigravity (`agy`)**：调用官方内置 `agy acp`（`stdio` JSON-RPC 2.0，复用 `bridge/jsonrpc`），拦截 `session/request_permission` 与受限的 `fs/*` 请求。
   - **Codex (`codex`)**：调用官方内置 `codex app-server`（`stdio` JSON-RPC 2.0，复用 `bridge/jsonrpc`），按运行模式映射 `read-only` / `workspace-write` 与 `approvalPolicy`，拦截 `item/*/requestApproval`。
   - **Claude Code (`claude`)**：调用官方内置 `claude -p --input-format stream-json --output-format stream-json --verbose --permission-prompt-tool stdio`（双向 NDJSON 控制流），拦截 `control_request`（`can_use_tool`）并回写 `control_response`。

4. **严守「零碰账号信息」五条红线**
   - **零凭据与私有目录访问**：只通过 `PATH`（或用户在「设置 › 本机 Agent」填写的可执行文件路径）做被动文件存在性检测（`os.Stat` / `exec.LookPath`），启动与检测阶段**绝不自动执行 CLI 探测登录或模型**；严禁读取 macOS Keychain，严禁扫描或读取 `~/.claude`、`~/.codex`、`~/.gemini` 下的认证文件、配置或历史 Transcript。
   - **零账号管理与热切换**：不设账号表、不探邮箱/套餐/额度、不注入 `CLAUDE_CONFIG_DIR` / `CODEX_HOME` 等认证重定向变量、不内嵌任何厂商登录流程。未登录时直接提示用户打开系统终端执行官方登录。
   - **干净环境与进程组回收**：子进程仅继承必要的系统基础环境变量（`HOME`、`USER`、`LOGNAME`、`PATH`、`LANG`、`LC_*`、`TERM`、`TMPDIR`、`SSH_AUTH_SOCK` 及代理变量），剔除 `CREWBASE_*` 与宿主内部令牌；纳入独立进程组 / Windows Job Object，取消、空闲超时或宿主退出时完整清理整棵进程树。
   - **仅限宿主机本人交互使用**：严格校验请求归属，仅宿主机本人（桌面端、本人配对移动端、本人私聊）可驱动本机 Agent；其他团队成员、群聊、匿名 Webhook 与无人值守定时巡检一律拦截。
   - **审批收口与全链路脱敏**：所有外部 CLI 权限请求统一进入 `approval.Service.Ask()`（关闭式失败；只读模式下自动拒绝一切写入与非只读命令），所有流入会话日志与前端的输出先经 `@crewbase/redact` 脱敏；宿主基于真实工作区快照/Git Diff 与宿主自跑测试做独立验收，不轻信 CLI 口头输出。

## 验收与分阶段测试约束

- **模拟全覆盖测试**：为 `codex`、`agy`、`claude` 编写合成假 CLI 进程测试，覆盖流式思考/正文、工具步骤、审批允许/拒绝、中途取消杀进程组、未登录提示、合成密钥脱敏，以及验证宿主不访问任何用户凭据目录。
- **真机测试边界**：按开发机约束，真机联调阶段仅调用本机 `codex` 与 `agy` 验证端到端任务与独立 Worktree 变更，**暂不调用本机真实 `claude` 可执行文件**（`claude-code` 驱动仅通过隔离临时目录中的假进程完成全套协议与回归验证）。

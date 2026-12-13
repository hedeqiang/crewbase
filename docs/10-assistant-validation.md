# 通用助理验收记录

2026-12-13 · main · macOS

## 本机复现

在仓库根目录运行。需要已安装的前端依赖和一个运行中的本机 OpenAI 兼容推理服务。端口和模型名按实际服务填写。

```sh
CREWBASE_LOCAL_URL=http://127.0.0.1:38973/v1 \
CREWBASE_LOCAL_MODEL=mlx-community/Qwen3-0.6B-4bit \
make test-assistant
```

命令依次运行关键 Go 包的竞态测试、前端测试和本机模型用例。缺少两个环境变量中的任意一个都会退出。本机模型用例只接受回环地址，使用临时工作区和合成数据。命令没有选入飞书真实群发信、桌面写入或业务数据测试。构建前另跑 `go vet ./...`、`go test ./...` 和前端的 `typecheck`、`check-i18n`、`lint`、`build`。

本次完整回归通过 59 项前端测试和 10 项本机模型用例。并行执行全量 Go 测试、竞态测试和前端构建时，记忆索引测试曾出现一次 4.38 秒的批量写入，超过 3 秒门槛。保持原门槛单独复跑 3 次和整套回归均通过，高负载下的耗时仍需关注。

## 本机模型

下表记录 MLX 运行 Qwen3-0.6B-4bit 的一次回归。单次通过不能代表持续成功率。模型生成的内容、程序做出的权限决定和真实平台回执分别验收。

| 用例 | 核验内容 | 结果 |
|---|---|---|
| [TestLocalMemory](../test/live/local_memory_test.go) | 在新会话检查修改和还原后的偏好，并检查发往模型的 IM 提示 | 新偏好 green，还原后 blue，IM 没有带入偏好 |
| [TestLocalProjectLabel](../test/live/local_memory_test.go) | 纠正项目代号后跨会话复查，再恢复旧版本 | ORBIT92 和 CEDAR71 分别出现在对应回答里 |
| [TestLocalCode](../test/live/local_code_test.go) | 父助理委派给只读子助理，检查 Go 函数、子会话和费用回执 | Double 通过语法、类型和乘二表达式检查，回执记录一次模型调用。没有执行生成的代码 |
| [TestLocalLibrary](../test/live/local_library_test.go) | 测试程序指定读取工具并通过测试审批，模型根据实际工具结果回答，程序复核新旧版 | 同一文档先后回答 MAPLE37 和 BIRCH86，均带 [1]。工具选择能力需另测 |
| [TestLocalRecovery](../test/live/local_recovery_test.go) | 时钟跳过两小时，补跑拒绝、重复提交、重试重新授权 | 拒绝前后没有模型调用，授权后一次调用得到 37 |
| [TestLocalRoutineRevision](../test/live/local_recovery_test.go) | 暂停期间修改例行任务，恢复后检查模型请求、错误码和历史 | 旧任务被拦截并留失败记录。初测模型复述通用提示，调整任务顺序后复测返回 MISSING48 |
| [TestLocalIM](../test/live/local_im_test.go) | 模拟两个群和重复的平台消息 ID | 两次模型调用分别得到 42 和 31 |
| [TestLocalFeishuMembers](../test/live/local_im_test.go) | 两个同名成员排队，重载后撤去一人在原群的权限，保留另一群权限 | 被撤权者的排队消息和新消息都未进入模型。保留权限者延续原群历史 |
| [TestLocalIMParked](../test/live/local_im_test.go) | 测试程序指定无副作用的工具，挂起两次审批并拒绝，随后撤权再恢复队列 | 只有保留权限者的后续请求进入真实模型，回复投回原消息 |
| [TestLocalFeishuReconnect](../test/live/feishu_native_test.go) | 飞书 Go SDK 连接本机 HTTP 与 WebSocket 测试端点。测试程序把合成审批绑定到实际入站的会话，断开连接后重投消息并模拟卡片点击 | 只调用一次模型，最终卡片包含 42。非审批人、跨群、换卡和重复点击均未生效。连续三次跑通 |

## 60 个场景的质量基线

复用上面的两个环境变量运行 `make measure-assistant`。命令完成表示评测流程跑通，答错的题目会输出 `MISS`。共 60 道独立题，其中 12 道代码题各跑两种执行方式。以下是本机 Qwen3-0.6B-4bit 的一次记录，样本不足以推断部署后的长期正确率。

| 场景 | 结果 | 说明 |
|---|---|---|
| [仓库代码理解](../test/live/local_quality_test.go) | 单助理和委派均为 2/12 | 两组严格格式均为 0/12。允许单个字面量或一行返回值说明后各有两题正确 |
| [操作判断](../test/live/local_scenarios_test.go) | 4/12 | 要求准确输出允许、询问或拒绝的指定标签 |
| 两轮对话 | 两轮均正确 2/12 | 首轮 4/12，第二轮 3/12 |
| 文档问答 | 4/12 | 程序先复核原文。冲突识别 4/4，缺少依据时正确返回 UNKNOWN 为 0/4 |
| 自主选工具并回答 | 最终正确 1/12 | 工具选对 9/12，参数可用且返回所需内容 6/12。只放行测试范围内的读取 |

同一批代码题中，单助理合计 10.588 秒、10,386 Token，委派合计 7.971 秒、10,392 Token。两组模型 API 估算费用均为 0 美元，未计本机硬件和电费。没有人工采纳数据，无法计算每个采纳结果的成本。当前样本没有显示委派更准确。模型判断不能代替服务端权限、工具审批和原文核验。

## IM 权限复核

- [排队与恢复](../features/im/inbox_test.go)覆盖重建本地会话存储、网关仍有效、原成员撤权和网关停用。升级前缺少发送者 ID 或原会话范围的旧 IM 队列会被拒绝，桌面会话留下记录，需要重新发起。发送者显示名不参与授权。
- [延后审批](../features/im/parked_test.go)核对授权保留时工具只执行一次、审批后撤权时不再执行。[工具测试](../core/tools/tools_test.go)覆盖相同参数的另一条请求不能使用旧批准。IM 对话的工具批准只对原请求有效，不创建整个助理的长期授权。已经发生的外部操作无法通过撤权撤回。
- [审批卡](../features/im/approval_card_test.go)只向原网关的原群投递 IM 任务审批，且该群须为配置的审批频道。其他群的请求留在桌面审批。通用通知和[团队 Webhook](../features/webhooks/webhooks_test.go)不再转发 IM 审批摘要，团队通用回合订阅也不转发 IM 回复。

## 操作边界与回归依据

- **跟进与例行任务**。新任务记录会话、参与助理和所属团队。到期、补跑和出队都会复核。修改、禁用或删除例行任务能拦下等待中的旧任务。助理删除例行任务需要单次确认，暂停仍可直接执行。旧版任务首次升级按当时可解析的会话和参与者绑定，无法还原升级前的人员变化。找不到原会话的任务不会改投其他会话。见[跟进测试](../features/followups/followups_test.go)、[审批测试](../features/routines/tools_test.go)和[跨团队测试](../features/teams/access_test.go)。
- **文档原文**。在新对话结果下展开「本轮读取的文档」，每次展开都向服务端重新请求。对照文件 SHA-256、提取文本摘要和字符范围。旧版会显示更新提示，失去访问权限或文档被删除时无法重新获取原文。原文按纯文本显示。核对通过只说明文件和片段一致，不证明模型每句推断都正确。已有对话日志不会随文档删除而自动抹除。见[版本测试](../features/library/evidence_test.go)和[界面测试](../apps/web/scripts/libraryRefs.test.ts)。
- **工作区与协同**。文档复制拒绝只读模式、越界路径、链接父目录、配置目录和覆盖已有文件。委派回执关联工作树、使用量与子会话。见[读写测试](../features/library/api_test.go)、[委派测试](../features/subagent/subagent_test.go)和[依赖测试](../features/taskboard/taskboard_test.go)。
- **电脑操作**。目标、焦点、撤权和危险批量操作由[模拟测试](../features/computertools/computertools_test.go)覆盖。真实 macOS 只读测试可列出应用和 Finder。测试进程缺少辅助功能、屏幕录制权限，尚未验收界面元素、截图和真实写入。
- **浏览器和平台**。Chrome 在 360 像素宽度下用模拟接口检查当前版本、已更新、核验失败和文本转义。后端接口另有真实 HTTP 测试。[飞书联调记录](08-product-review-2026-12.md)保留早先的单用户双群结果。本轮没有向真实群发送消息。第二位真实成员撤权、原生卡片点击、整机断网与隔夜休眠仍待验证。

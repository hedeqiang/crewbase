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
| [TestLocalFeishuMembers](../test/live/local_im_test.go) | 模拟同名成员、未授权成员和重启，在真实模型请求中核对上下文 | 未授权请求未进入模型，同名成员隔离，原成员恢复历史 |

## 操作边界与回归依据

- **跟进与例行任务**。新任务记录会话、参与助理和所属团队。到期、补跑和出队都会复核。修改、禁用或删除例行任务能拦下等待中的旧任务。助理删除例行任务需要单次确认，暂停仍可直接执行。旧版任务首次升级按当时可解析的会话和参与者绑定，无法还原升级前的人员变化。找不到原会话的任务不会改投其他会话。见[跟进测试](../features/followups/followups_test.go)、[审批测试](../features/routines/tools_test.go)和[跨团队测试](../features/teams/access_test.go)。
- **文档原文**。在新对话结果下展开「本轮读取的文档」，每次展开都向服务端重新请求。对照文件 SHA-256、提取文本摘要和字符范围。旧版会显示更新提示，失去访问权限或文档被删除时无法重新获取原文。原文按纯文本显示。核对通过只说明文件和片段一致，不证明模型每句推断都正确。已有对话日志不会随文档删除而自动抹除。见[版本测试](../features/library/evidence_test.go)和[界面测试](../apps/web/scripts/libraryRefs.test.ts)。
- **工作区与协同**。文档复制拒绝只读模式、越界路径、链接父目录、配置目录和覆盖已有文件。委派回执关联工作树、使用量与子会话。见[读写测试](../features/library/api_test.go)、[委派测试](../features/subagent/subagent_test.go)和[依赖测试](../features/taskboard/taskboard_test.go)。
- **电脑操作**。目标、焦点、撤权和危险批量操作由[模拟测试](../features/computertools/computertools_test.go)覆盖。真实 macOS 只读测试可列出应用和 Finder。测试进程缺少辅助功能、屏幕录制权限，尚未验收界面元素、截图和真实写入。
- **浏览器和平台**。Chrome 在 360 像素宽度下用模拟接口检查当前版本、已更新、核验失败和文本转义。后端接口另有真实 HTTP 测试。[飞书联调记录](08-product-review-2026-12.md)保留早先的单用户双群结果。本轮没有向真实群发送消息。第二位真实成员撤权、原生卡片点击、整机断网与隔夜休眠仍待验证。

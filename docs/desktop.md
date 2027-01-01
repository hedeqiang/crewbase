# 桌面端（Crewbase.app）

`apps/desktop` 是 Crewbase 的桌面壳，用 [MyGo](https://github.com/egoist/mygo)（纯 Go、无 CGO、系统 WebView）构建。主窗口显示 `crewd` 网关提供的 Web UI，另有菜单栏图标、Dock 角标和原生通知。进程模型见 [技术架构 §2](04-architecture.md#2-进程模型)。

## 构建

```sh
make desktop                      # 先 make web，再 go tool mygo build apps/desktop
make desktop PLATFORM=darwin/universal,windows/amd64,linux/amd64   # 交叉构建
```

构建产物位于 `apps/desktop/build/<os>-<arch>/`。macOS 生成 `Crewbase.app` 和 `crewbase-<版本>-<架构>.dmg`，默认使用 ad hoc 签名。Windows 生成 exe 和 NSIS 安装包，Linux 生成可执行文件、tar.gz、安装脚本和发行版安装包。MyGo 框架和 CLI 共用 [go.mod](../go.mod) 指定的版本，运行 `go list -m github.com/egoist/mygo` 可以核对具体版本和提交。

- [apps/desktop/mygo.json](../apps/desktop/mygo.json) 定义应用名称、标识、版本和打包选项。
- 图标：`resources/icon.png`（1024×1024）与 `assets/tray.png`（32×32 模板图）以及网页的 `icon-{180,192,512}.png` 都由 `go generate ./apps/desktop` 从 [`docs/brand/crewbase-mark.svg`](brand/crewbase-mark.svg) 渲染，SVG 是唯一真源；改了标识后重新生成即可。
- Windows 和 Linux 均可关闭 CGO 编译，例如 `CGO_ENABLED=0 GOOS=windows go build ./apps/desktop`。Windows 需要 WebView2 Runtime。Linux 需要 GTK 4.6 或更高版本及 WebKitGTK 6.0。MyGo 通过 D-Bus StatusNotifierItem 实现系统托盘，无需安装 AppIndicator。

开发时可直接 `go run ./apps/desktop`（应用名、版本按开发版处理，带 DevTools）。

## 运行模式

启动顺序：

1. **单实例**：已在运行时，再次启动只会唤起原窗口后退出。
2. **附着（attach）**：若 `127.0.0.1:7788` 上的 `crewd` 用 `${CREWBASE_HOME:-~/.crewbase}/token` 能通过 `GET /api/health`，桌面壳直接使用它，不再启动第二个宿主。待处理数量与通知来自 SSE 流 `/api/events`（`approvals.changed`、`agent.status`、`notify`），断线自动重连。退出 Crewbase.app 不影响这个 `crewd`。
3. **进程内（in-process）**：否则在同一进程内启动宿主（等同 `crewd --profile desktop --addr 127.0.0.1:7788`，`gateway.Static = web.Dist`）。若 7788 被其他程序占用（token 不匹配），改用 `127.0.0.1:0`，实际地址取自 `gateway/listening` 事件。退出时先隐藏窗口，再 `Host.Close()`：插件逆序卸载，MCP 等子进程树被清理，会话落盘，然后进程退出（最多等 15 秒）。

窗口加载 `http://<addr>/?token=<token>`。该地址加入 MyGo 的 `PageOptions.TrustedOrigins`，主页面才能调用桌面接口。窗口隐藏时 SSE 保持连接。通过 `target=_blank`、`window.open` 或跨源跳转打开的 HTTP(S) 链接默认进入内置浏览器，也可以在设置中改用系统浏览器。内置浏览器的网页不具备主页面的桌面接口权限。

环境变量：`CREWBASE_HOME` 选择数据目录；`CREWBASE_ADDR` 覆盖默认地址 `127.0.0.1:7788`（开发、测试或多套环境并存时使用）。日志写到 `~/Library/Logs/Crewbase/desktop.log`（其他平台为用户数据目录下的 `logs/`）。

## 窗口

- 标题栏隐藏（`TitleBarHidden`），高度设为 44，与 Web UI 的拖拽区域一致。MyGo 自动居中 macOS 窗口按钮。主页面在 DOM 就绪和窗口按钮占用空间变化时接收 `crewbase:titlebar` 事件，通过 `--mygo-titlebar-*` CSS 变量避开系统按钮。展开内置浏览器后，右侧窗格负责为右上角按钮留出空间。
- 最小 820×560，位置与大小按 `StateKey "main"` 记忆；背景色 `light-dark(#F5F5F6, #1A1A1A)`，页面就绪后再显示，避免白屏闪烁。开机自启动时窗口保持隐藏。
- 关闭窗口（红灯、⌘W、「窗口 › 关闭窗口」）只隐藏；点 Dock 图标、菜单栏「打开 Crewbase」或再次启动应用即可恢复。真正退出只能通过「Crewbase › 退出 Crewbase」（⌘Q）或菜单栏「退出 Crewbase」。

在 Windows 上，如果 WebView2 的共享浏览器进程意外退出，工作台和 Agent 工作室会各自重新加载。每个窗口在 30 秒内最多自动恢复一次。内置浏览器和登录弹窗不会自动重放网页请求。

### Agent 工作室

点小黑球或在命令面板选择「Agent 工作室」，会打开或唤回同一个独立窗口。拖动顶部可移动窗口，图钉控制置顶。窗口会记住位置、大小和上次查看的区域。关闭工作室会释放场景，主窗口、会话和正在执行的任务不受影响。浏览器端保留原来的页内工作室。

左上角显示团队头像、成员人数和工位使用情况。点头像查看团队，点工作中或待处理人数查看对应成员。午餐期间可以跟随成员的活动。

主窗口按需同步当前团队的成员、活动状态和会话标识。工作室不另建事件流，不接收登录令牌、聊天正文和工具参数。派任务时由主窗口把草稿追加到对应会话，等待用户发送。

### 内置浏览器

实现拆分为状态与协调（`builtin_browser.go`）、视图布局（`builtin_browser_view.go`）、输入与导航（`builtin_browser_input.go`）及登录弹窗（`builtin_browser_popup.go`）。主页面与内置浏览器使用 MyGo 的 `ui.Split` 分栏。右侧控件在首次展开时创建，收起时由 `Collapsed` 隐藏右栏和分隔线。主页面恢复全宽，当前标签页和页面内输入仍保留。拖动分隔线可以调整宽度，双击恢复默认宽度 520。标签标题显示不全时，悬停可查看完整标题。

标签栏用 `ui.For` 按标签 ID 保留控件，标题和加载状态各自绑定信号。标签按可用宽度分配空间，网页改标题时其他标签的位置保持不变。回归测试覆盖焦点释放、窄窗口按钮边界、宽度恢复、标签提示、连续事件合并和页面重载。基准测试测量面板开合，以及 12 个标签页下的后台标题更新、用户标签和 Agent 标签切换，均不含网页加载与渲染。

```sh
go test ./apps/desktop -run '^Test(Browser|BuiltinBrowser|TitleBarInsets)'
go test ./apps/desktop -run '^$' -bench '^BenchmarkBrowser' -benchmem -count=5
```

### 工作区编辑器、终端和回复阅读窗口

- 桌面端在文件面板点编辑，使用 MyGo 原生代码编辑器。支持查找替换、语法高亮、彩色括号和作用域标题，较长的代码文件显示缩略图。Markdown 默认并排显示可收起的原生预览，图片只显示替代文字。保存通过原有工作区 API，失败时保留可重试的草稿。
- SSH 文件工具栏的「在原生编辑器中打开」将修改应用到草稿。对比时，左侧为远程版本，右侧为可编辑的草稿。完成对比后仍需点「保存」，服务端会检查远程文件的版本。
- 桌面端的本地和 SSH 交互终端直接在面板内使用 Ghostty。Go 连接原有网关，网页只同步面板位置、主题和工具栏操作。切换标签页或菜单、对话框遮住终端时，原生视图会让出输入区域。浏览器、Agent 只读终端和原生库加载失败时按需加载 xterm.js。
- 在本地终端工具栏或 SSH 终端的「更多」菜单中选择「在原生终端窗口中打开」。MyGo 的 Ghostty 终端接管现有 PTY，面板暂停渲染和输入。关闭窗口后面板重新连接，已退出的进程不会自动重启。Agent 的只读终端不能切换为交互终端。
- 在本地或 SSH 终端的「更多」菜单里点「在终端中查找」，可以搜索当前屏幕和滚动历史。原生面板和独立终端窗口都支持 macOS 的 `⌘F` 和 Windows、Linux 的 `Ctrl+Shift+F`。`Ctrl+F` 仍交给终端里的程序处理。查找词只留在本地原生窗口。
- 在回复操作栏点「在阅读窗口中打开」，可单独阅读原生 Markdown。生成期间可从消息标题旁打开，窗口随当前回复更新。离开会话后保留已收到的正文。图表、HTML 预览和引用等交互仍在聊天页使用。
- 在阅读窗口按 `⌘F`（Windows、Linux 用 `Ctrl+F`）查找已渲染的正文。生成中的回复也会更新匹配数。阅读窗口和原生终端都可以在查找框里用 `Enter` 和 `Shift+Enter` 跳到下一处和上一处，按 `Esc` 关闭查找。
- 正式包由 MyGo 下载、校验并内置各平台的 libghostty-vt。直接用 `go run` 开发时首次打开终端可能需要下载。运行以下测试会加载真实原生库，使用本地模拟网关验证历史回放与实时输入。

```sh
CREWBASE_TEST_GHOSTTY=1 go test -race ./apps/desktop -run '^Test(Workspace|TerminalStream|Ghostty|PanelTerminal|NativeTerminalFind|ReplyReader)'
```

## 菜单

- **应用菜单**：关于 Crewbase、设置…（⌘,）、服务、隐藏、退出。
- **编辑**：系统标准项（撤销、剪切、复制、粘贴…）。
- **显示**：重新载入、强制重新载入、缩放、全屏；开发版另有「切换开发者工具」。
- **窗口**：最小化、缩放、关闭窗口、前置全部窗口及窗口列表。
- MyGo 自带的菜单项与对话框文字使用简体中文（`App.SetLanguages("zh-Hans")`）。

## 菜单栏图标（托盘）

模板图标（16pt，黑色透明底，由 Lookout 标识的眼睛与底座从 `docs/brand/crewbase-mark.svg` 生成，macOS 自动适配深浅色菜单栏）。菜单：

- 打开 Crewbase
- 需要你 (N)：待批准的工具调用与等待接管的浏览器，例如「Kai 等你批准：git push…」「Mia 等你接管浏览器：登录 GitHub」；点击后显示窗口并跳到对应会话（见下方「路由与位置」）
- 开机时启动（`App.SetOpenAtLogin`；macOS 13+ 需要打包后的 .app）
- 关闭窗口后继续运行（默认开启，保存在用户数据目录的 `desktop.json`；关闭后，关闭窗口即退出应用）
- 退出 Crewbase

托盘菜单在启动时创建，之后每次打开时由 `Tray.OnMenuWillOpen` 读取最新的待办、电脑操作状态和偏好设置。Linux 通过稳定的菜单项 ID 原地更新列表。菜单关闭时，macOS 菜单栏的操作提示、待办数和 Dock 角标仍实时更新。

进程内模式监听 `approval/changed` 与 `agent/status`（状态为 waiting 且 detail 以 `takeover:` 开头即浏览器接管），附着模式读 SSE。两种模式都会每 30 秒兜底刷新一次。

## 通知

- 进程内模式在 notify 服务上注册名为 `desktop-native` 的通道（可在通知矩阵中按类型开关），附着模式订阅 SSE 的 `notify` 事件；两者都显示系统通知，点击后显示窗口并打开对应会话。
- 窗口在前台可见时不弹系统通知，由 Web UI 的页内提示负责，避免同一事件出现两次；窗口隐藏或应用在后台时才弹系统通知。macOS 首次通知会请求授权。

## 页面可用的桌面接口

预加载脚本只在顶层页面、且来源为 `crewd` 地址时注入（对象被冻结）：

```ts
window.crewbaseDesktop = {
  version: string,              // 应用版本，如 "0.1.0"
  platform: "darwin" | "windows" | "linux",
  quit(): void,                 // 等同菜单「退出」
  openExternal(url: string): void, // 仅 http / https / mailto，用系统默认程序打开
  editDocument(doc: {path: string, text: string, mode: "save" | "draft" | "compare", original?: string}): Promise<string | null>,
  openTerminal(target: {agent: string, remote?: string, session?: string, terminal?: string, path?: string}): Promise<void>,
  openInBuiltInBrowser(url: string): Promise<void>,
  toggleBuiltInBrowser(): Promise<boolean>,
  builtInBrowserOpen(): Promise<boolean>,
  setBadge(n: number): void,    // Dock 角标；实际显示 max(n, 壳自己统计的待处理数)
}
```

实现上是 MyGo 绑定的 Go 服务 `Desktop`（`window.mygo.call("Desktop.*")`），只有受信任的来源能调用。

## 自动更新

[桌面更新逻辑](../apps/desktop/updates.go) 用 `mygo.Updater.Enabled` 判断当前构建是否支持自更新。支持时，客户端通过 `mygo.Updater.Check` 查询新版本，由 `Update.Install` 校验并安装更新。重启只影响桌面壳与进程内宿主。附着模式下的外部 `crewd` 需要单独升级。

开启自动下载时，即使已有版本等待重启，客户端也会每天检查更新。也可以在「设置 › 关于」手动检查。只有更高的版本才会替换已就绪的版本。检查、下载或签名校验失败时，之前的版本仍然可以重启安装。关闭自动下载后，已就绪的版本会保留到重启。

支持自更新的构建在取得单实例锁后立即调用 `Updater.JudgeStart()`。更新后的首次启动由 MyGo 在首个窗口显示或正常退出时确认。登录后静默启动时，主工作台完成路由、加载 Agent 列表并连上事件流后也会主动确认。若确认前进程异常退出且上一版本已保留，MyGo 会在下次启动时恢复上一版本，跳过失败的版本。恢复后首次打开主窗口时会显示一次提示。

`apps/desktop/mygo.json` 已配置更新公钥和 GitHub 仓库。发布标签、签名和更新清单的生成流程见[发版说明](release.md)。

## 端到端检查

带 `-tags e2e` 构建时会链接 MyGo 自动化插件（`automation_e2e.go`，正式包不含），可以通过 socket 驱动应用：

```sh
GOFLAGS=-tags=e2e go tool mygo build -debug -skip-dmg -o /tmp/cbe2e apps/desktop
open --env CREWBASE_HOME=/tmp/cbdesk --env MYGO_AUTOMATION=/tmp/cbsock/app.sock /tmp/cbe2e/darwin-arm64/Crewbase.app
go run github.com/egoist/mygo/plugins/automation/cmd/mygo-automation open --socket /tmp/cbsock/app.sock
mygo-automation screenshot /tmp/desktop.png      # 页面截图（不需要屏幕录制权限）
mygo-automation menu 窗口 关闭窗口                # 关闭 → 隐藏
mygo-automation menu Crewbase "退出 Crewbase"
```

## 路由与位置（Web UI）

- **打开指定位置**：托盘「需要你」与通知点击时，壳会显示窗口并把页面 hash 设为 `#/session/<id>`，⌘, 设为 `#/settings`。Web UI 的路由（`apps/web/src/router.ts`）把它们当作一次跳转：打开那个会话或设置页，并记一条历史，返回能回到原来的位置。
- **地址就是位置**：每个位置都有地址——`#/c/<会话>`（右侧面板 `?panel=<标签>&file=<路径>&doc=<文档>&sub=<子任务>`）、`#/settings/<分区>`（文档库条目 `?item=<id>`）、`#/new-agent`。切换位置记一条历史，只开关右侧面板时只替换当前这条（手机宽度下面板是盖在上面的一层，打开记一条，返回即关闭）。桌面主窗口、内置浏览器和登录弹窗均关闭滑动翻页，触控板横向滚动到边界时仍留在当前页。可用返回和前进按钮、⌘[ 和 ⌘] 或鼠标侧键导航。手机端保留返回手势。刷新和重启按地址恢复位置。有对话框、⌘K 或侧边浮层开着时，返回先关掉它们。旧链接 `#/session/<id>`、`#/settings/<分区>/<标签>`、`#/library` 仍可用。

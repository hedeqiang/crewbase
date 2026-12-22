# Crewbase iOS 客户端（`apps/mobile`）

Crewbase iOS 客户端基于 [MyGo](https://github.com/egoist/mygo) 构建，以轻量原生 Swift/UIKit + Go 壳层承载完整 Crewbase Web 工作台，并补齐 iOS 生产级原生能力：

## 核心架构

- **内嵌本地 Go 代理（`127.0.0.1:<ephemeral>`）** 提供内置的 `apps/web/dist`，由 Go 代理向上游请求注入 Bearer Token，WebKit 存储中只保留占位符。新写入 iOS 钥匙串的令牌使用 `ThisDeviceOnly`，换机后需要重新配对。只有系统明确返回 `errors.ErrUnsupported` 时才使用沙盒内权限为 `0600` 的明文文件。取消授权、凭据失效或权限不足时不会读写该文件中的令牌来绕过钥匙串。
- **双通道无缝接入**：
  - **直连**支持局域网和 [Tailscale 私网](deploy.md#通过-tailscale-配对手机或另一台电脑)。使用 Tailscale 时，先让 iPhone 和电脑连接同一个私网，再扫码配对。客户端保留链接中的 HTTPS 地址和端口，通过 `httputil.ReverseProxy` 转发 SSE 流式对话与审批。
  - **端到端加密中继（E2E Relay）**：通过 `features/relay.Client.DoStream` 建立端到端加密 WebSocket 隧道，4G/5G 外网直接控制公司或家里的 Crewbase 主机。
- **原生 iOS 能力**：
  - 原生多主机管理与配对 Sheet（`UISheetPresentationController`）
  - 原生相机扫码（`AVCaptureSession`）直接识别桌面端「设置 › 主机与设备 › 配对手机」二维码
  - 自定义 URL Scheme：`crewbase://pair?url=...&code=...` 或 `crewbase://pair?relay=...&host=...&key=...&code=...`
  - Face ID / Touch ID 应用锁（后台切回自动校验）
  - 触觉反馈（Haptics）、系统分享表单（Share Sheet）、状态栏主题同步（Light/Dark/System）
  - 待审批轮询 + App 角标（Badge）+ 本地通知提醒

## 构建与运行

### 1. 在 iOS 模拟器运行（无需任何 Apple 开发者账号）

```bash
make ios-sim
# 或直接构建并启动模拟器：
make ios-dev
```

产物位于 `apps/mobile/build/ios-simulator/Crewbase.app`，可用 `xcrun simctl` 安装测试：

```bash
xcrun simctl boot "iPhone 18 Pro"
xcrun simctl install booted apps/mobile/build/ios-simulator/Crewbase.app
xcrun simctl launch booted app.crewbase.mobile
```

支持直接通过 Deep Link 触发一键配对：

```bash
xcrun simctl openurl booted "crewbase://pair?url=http%3A%2F%2F127.0.0.1%3A7788&code=YOURCODE"
```

### 2. 安装到实体 iPhone（无付费 Apple Developer 账号）

1. **免费 Apple ID + Xcode（推荐，0 元）**：用普通免费 Apple ID 登录 Xcode，在 `apps/mobile/mygo.json` 填入个人 `teamId` 后执行 `make ios-ipa`，连接数据线即可安装到自己的 iPhone（每 7 天免费重签一次）。
2. **SideStore / AltStore（免电脑自动续签）**：将构建出的 `.ipa` 导入 SideStore，可在 iPhone 本地通过 Wi-Fi 自动完成 7 天续签。
3. **无安装轻量方案（Safari PWA）**：iPhone Safari 直接打开桌面端配对链接并选择「添加到主屏幕」，无需任何签名。

# 部署指南（server Profile）

本文说明如何把 Crewbase 以无头服务器形态（`crewd --profile server`）部署到 Linux 主机、Docker、阿里云 ECS 和 AWS。对应设计见 [04-architecture.md §7](04-architecture.md)、[06-security-model.md §8–§10](06-security-model.md)。

## 0. 安全前提：零入站端口

- **不开放任何入站端口。** `crewd` 的 API 网关只监听 `127.0.0.1:7788`。所有部署文件都不映射端口、不修改防火墙、不要求安全组放行。
- **绝不把 7788 暴露到公网。** 令牌（`token` 文件）等同于桌面端的完全控制权：能改规则、装插件、以主机模式运行命令。
- 远程访问只走主动出站或私有通道：
  - **SSH 隧道**：`ssh -N -L 7788:127.0.0.1:7788 user@host`，然后打开 `http://127.0.0.1:7788`；
  - **Tailscale** 支持在「设置 → 主机与设备」开启私网访问，也可使用 Compose 的 `tailscale` sidecar。已有 WireGuard 的环境可沿用私有隧道。
  - **AWS SSM 端口转发**：不需要 SSH，也不需要入站规则；
  - **出站 WebSocket 中继**（推荐给手机和外出使用，见 §6）：crewd 主动连到中继，手机也连到中继，中继只转发端到端加密的数据。
- 安全组 / 防火墙建议：入站全部拒绝；确需 SSH 时只放行自己的 IP，优先用云厂商的会话管理（阿里云 Workbench、AWS SSM）。
- 部署后运行 `crew doctor`：网关地址不是回环地址时会给出警告。

### 通过 Tailscale 配对手机或另一台电脑

1. 在两台设备上安装 [Tailscale](https://tailscale.com/download)，登录并连接同一个 tailnet。确认访问规则允许目标设备访问这台主机。在管理后台的 [DNS 设置](https://login.tailscale.com/admin/dns) 中开启 MagicDNS 和 HTTPS 证书。
2. 在运行 Crewbase 的电脑上进入「设置 → 主机与设备 → 远程连接」，刷新 Tailscale 状态，点「开启私网访问」并核对地址。只有本机所有者能管理映射。Crewbase 使用系统的 `tailscale` 命令，不保存 Tailscale 凭据。
3. 选择「配对手机」或「配对电脑」。如果还配置了中继，先在配对方式中选择 Tailscale。另一台设备扫码或打开配对链接后确认。链接含一次性配对码，请勿转发。只复制私网地址不会携带配对码。
4. 「关闭访问」会移除此地址对应的 Serve 映射，保留配对记录。要撤销单台设备的访问权限，请在已配对设备列表里移除它。

[Tailscale Serve](https://tailscale.com/kb/1312/serve) 将私网 HTTPS 请求转发到 Crewbase 实际监听的 `127.0.0.1` 端口。后台映射在重启后仍然有效。Crewbase 优先复用指向本机网关的 HTTPS 根路径，新增时先检查 443，被占用时再检查 8443。共享路径的配置请自行在 Tailscale 中管理。Crewbase 不会打开 Funnel，也不会重置其他服务。

如果状态无法读取，请在主机上检查 `tailscale status` 和 `tailscale serve status`，确认当前用户有权管理 Serve。Docker 侧车使用独立的 Tailscale 客户端，按下文 Compose 步骤配置，再从它的 HTTPS 地址访问 Crewbase。

### 从聊天窗口连接另一台机器

在输入框旁点击 **本机** 打开「运行位置」。

- **添加 SSH 连接** 用当前助理操作服务器上的项目。在本机桌面端或本机浏览器的一对一助理会话里填写 `user@host` 或 SSH 配置别名，指定项目目录，如 `~/projects/api`。目录留空从远端主目录开始。你也可以浏览到子目录后点「设为工作目录」。
- **云端** 在独立窗口打开另一套 Crewbase，用它的令牌登录。填写私有网络上的 HTTPS 地址，或已经转发到本机的回环地址。地址里不要放登录令牌。
- **其他机器** 管理保存在当前设备的连接。切回「本机」可解除当前会话的 SSH 绑定。

添加连接时选择认证方式。

| 方式 | 登录信息 | 端口留空时 |
| --- | --- | --- |
| 本机 | 可填 SSH 配置别名，使用本机 OpenSSH 配置、默认密钥和 SSH Agent。请先在终端核对主机指纹并确认能免交互登录 | 沿用 OpenSSH 配置 |
| 密码 | 填写 `user@host` 和 SSH 账户密码 | 22 |
| 密钥 | 填写 `user@host`，选择或粘贴 OpenSSH 或 PEM 私钥。加密私钥需填写口令 | 22 |
| 证书 | 填写 `user@host`，提供私钥和匹配的 OpenSSH 用户证书（通常为 `*-cert.pub`），加密私钥需填写口令 | 22 |

后面三种方式直接连接目标主机。需要跳板机或配置别名时选择「本机」。直连时会核对本机 `known_hosts`。首次访问未知主机，请向管理员核对弹窗中的 SHA256 指纹，匹配后再点「信任并连接」。指纹不符会中止连接。

默认只登录本次。勾选记住密码或私钥和口令后，密码或私钥口令会保存到系统钥匙串。密钥和证书模式还会把私钥和用户证书用 AES-256-GCM 加密后存放在数据目录的 `ssh-identities` 下，独立加密密钥由系统钥匙串保管。浏览器只保存连接信息和引用。系统凭据库不可用时，可以取消勾选后登录。

- 已记住的 SSH 直连会在网络中断后自动重连，间隔从 1 秒逐步增加到 30 秒。主机指纹不匹配、凭据不可用、登录被拒绝时停止尝试。请在「其他机器」中检查连接并按需更换凭据。
- 自动重连会核对原主机和项目目录，不会重发之前的输入或命令。本机服务重启后，已开启终端保留的未完成任务可自动接回。空闲会话请在运行位置菜单中选「重新连接」。如果页面上还有草稿，请连接原主机和同一目录。
- 「其他机器」中编辑连接可忘记凭据。关联同一凭据的目录将一起停止自动重连。删除最后一个关联连接时会清除凭据。切回「本机」会停止当前连接及其重试，保留已保存的登录。

文件、命令与交互终端复用已认证的直连，刷新页面或切换项目子目录无需重新登录。服务器需要支持 SFTP 和 POSIX shell，无需安装 Crewbase 或配置模型。不会自动同步本地项目和上传的附件。

右侧面板支持浏览目录、新建和编辑 UTF-8 文本文件（上限 1 MiB）。文件工具限定在选定目录内，跳过符号链接，覆盖前检查文件版本，覆盖保存需要服务器支持 OpenSSH 的 POSIX rename 扩展。

编辑过程中，草稿保留在页面内存中，并暂存在本机服务内存中。SSH 连接失败时，只要本机服务仍可访问且绑定有效，编辑和放弃草稿仍会同步到本机服务。刷新同一个标签页时，若原连接记录仍在，可以恢复最近同步的草稿。每个连接最多暂存 8 个标签页的草稿。保存或放弃后会清除对应草稿。断开绑定、本机服务重启或关闭标签页可能导致草稿丢失。若显示「无法确认保存结果」，点 **核对** 查看远端内容，直接在草稿中合并修改。完成核对不会写入服务器。再次保存前仍会检查远端版本。

#### 交互终端

- 第一个终端从项目根目录打开。点终端栏的 **+** 在当前浏览的目录再开一个，最多同时开四个。每个终端保留自己的工作目录、环境变量和前台进程。拖动分隔线调整高度，双击复位。可以最大化、收起或切换终端。
- 收起面板、切换会话或刷新页面后，重新打开可接回原进程，回放最近 128 KiB 输出。浏览器连接短暂中断时会尝试重连。输入不会自动重发。默认情况下 SSH 传输中断会结束终端连接，恢复后将按原标签页的起始目录新开终端。
- 要让任务跨断线运行，使用密码、密钥或证书直连，勾选 **断线后保留终端**。服务器上需要能运行 `tmux`。同时勾选记住凭据即可在网络恢复后自动接回。只勾选保留终端时，需手动重新登录原会话、主机和目录。
- **应用重启后自动继续**。同时开启记住凭据和保留终端时，本机服务会在数据目录的 `ssh-identities` 中保存连接信息和钥匙串引用。应用重新启动后，Agent 处理未完成的会话任务时会检查原绑定、账号、主机指纹和项目目录，再接回原终端。网络离线时等待重连，可以随时停止。暂停或空闲的会话不会主动登录。主动断开、忘记凭据或更换绑定后，旧任务无法使用原绑定恢复。
- **恢复时的权限**。Agent 沿用当前权限模式。只读终端轮询可以继续，结果不明的写入或命令不会自动重发，必要时仍需人工核对。要全自动执行受信任的任务，可在专用账号和项目中选用完全访问模式。
- 保留模式下，切回本机、切换项目或退出客户端不会结束远端任务。离开前如需停止，请在对应终端点 **结束此终端**。tmux 只能保留仍在运行的终端。
- **远端重启后继续**。启用上述自动重连后，如果 Linux 主机提供可读的 `/proc/sys/kernel/random/boot_id`，Agent 会识别重启，拦下重启前排队的操作，并重新核对任务状态。已完成的任务只需验证，仍在运行的继续观察，有可靠进度记录或可验证产物的可以从未完成处继续。没有可靠记录的外部操作无法保证只执行一次，结果不明时应先停下核对。
- Agent 可以在独立的交互终端里启动长任务、等待提示、继续输入、读取输出和发送 Ctrl+C。点 **Agent** 标签只读查看。终端工具不会把你手动操作的终端回放或键盘输入交给 Agent。普通单次命令默认从项目根目录执行，最多 120 秒。交互终端不受该超时限制。

**远程命令使用 SSH 账号的权限，本地沙箱无法限制远端 shell**。建议使用专用开发账号。只读模式禁止助理修改文件或执行命令，普通模式下助理运行远程命令需确认，完全访问模式沿用已有权限规则。

## 1. 检查清单：`crew doctor`

```bash
crew doctor                      # 默认检查 server Profile
crew doctor --profile desktop
crew doctor --offline            # 不访问运行中的 crewd
crew doctor --health             # 只检查 /api/health（容器健康检查使用）
```

检查项：

| 项 | 说明 |
|---|---|
| config | Profile + 补丁能否解析 |
| data dir | 数据目录存在、可写、权限为 0700；`token` 必须是 0600 |
| sandbox | Docker 守护进程可达（Linux）/ sandbox-exec 可用（macOS）；`sandbox-none` 会提示命令无隔离 |
| browser | 找到 Chrome / Chromium 可执行文件，或配置了 attach |
| gateway | 监听地址是否只在回环地址上，非回环给出警告 |
| daemon / models | crewd 是否在运行；每个模型提供方是否可达、是否列出模型；没有任何可用模型时失败 |

有失败项时退出码非零，可用于 CI 或部署脚本。

## 2. Linux + systemd：`deploy/install-server.sh`

```bash
git clone https://github.com/hedeqiang/crewbase.git && cd crewbase
sudo ./deploy/install-server.sh                  # 用本机 Go 1.27 从源码构建
sudo ./deploy/install-server.sh --bin-dir ./bin  # 或使用预编译的 crewd / crew
sudo ./deploy/install-server.sh --with-docker    # 允许使用 Docker 沙箱
```

脚本是幂等的：重复执行会升级二进制、重写 unit，但保留数据、令牌、补丁和密钥文件。

| 位置 | 内容 |
|---|---|
| `/usr/local/bin/crewd`、`crew` | 守护进程与命令行 |
| `/var/lib/crewbase`（0700，属主 `crewbase`） | 数据目录：`token`、`sessions/`、`audit/`、`workspaces/` |
| `/etc/crewbase/crewbase.patch.yml`（root:crewbase 0640） | 本机补丁（按 id 合并到 server Profile） |
| `/etc/crewbase/env`（root:crewbase 0640） | 模型 API Key 等环境变量，补丁里用 `env:NAME` 引用 |
| `/etc/systemd/system/crewbase.service` | `crewd --profile server --addr 127.0.0.1:7788` |

systemd unit 的加固：专用无登录用户、`NoNewPrivileges`、`ProtectSystem=strict`（只有数据目录可写）、`ProtectHome`、`PrivateTmp`、`PrivateDevices`、清空能力集、`UMask=0077`。没有设置 `RestrictNamespaces`，因为 Chromium 自身的沙箱需要用户命名空间。

**Docker 沙箱**：Linux 上 server Profile 默认使用 `sandbox-docker`。`crewbase` 用户需要加入 `docker` 组才能启动沙箱容器（`--with-docker`）。注意：docker 组成员等同于主机 root，这是用沙箱隔离 Agent 命令的代价；不加入时，沙箱模式的命令会被拒绝（失败即关闭），不会无隔离运行。

**配对 / 获取令牌**：

```bash
sudo cat /var/lib/crewbase/token                     # 令牌，按密码对待
ssh -N -L 7788:127.0.0.1:7788 you@server             # 在你的电脑上
# 打开 http://127.0.0.1:7788，粘贴令牌
sudo -u crewbase CREWBASE_HOME=/var/lib/crewbase crew doctor
```

## 3. Docker Compose（加固版）：`deploy/docker-compose.yml`

```bash
cd deploy
cp .env.example .env && chmod 600 .env    # 填写模型 Key
docker compose up -d --build
docker compose exec crewbase crew doctor
docker compose exec crewbase cat /data/token
```

加固项（对应架构文档 §7）：

| 设置 | 作用 |
|---|---|
| `security_opt: no-new-privileges:true` | 禁止通过 setuid 等提权 |
| `security_opt: seccomp=./seccomp.json` | 系统调用白名单（见下） |
| `shm_size: 1g` | Chromium 需要足够的 `/dev/shm` |
| `read_only: true` + `tmpfs: /tmp` | 根文件系统只读，只有 `/data` 卷与 `/tmp` 可写 |
| `cap_drop: [ALL]`、`user: 65532` | 无任何 Linux capability，非 root 运行 |
| `pids_limit`、`mem_limit` | 防止进程 / 内存失控 |
| **没有 `ports:`** | 零入站；网关只在容器内的 127.0.0.1 上 |
| `healthcheck: crew doctor --health` | 用容器内的 `crew` CLI 检查 API |

`deploy/seccomp.json` 由 Docker 默认 profile（moby `profiles/seccomp/default.json`）裁剪而来：默认拒绝（EPERM）；保留普通进程、网络、文件与线程所需的系统调用；去掉所有需要 `CAP_SYS_ADMIN`、`CAP_SYS_PTRACE`、`CAP_SYS_MODULE`、`CAP_BPF` 等能力的调用（mount、ptrace、bpf、kexec、模块加载、`unshare`/`setns` 等）；`clone` 只允许不带 `CLONE_NEW*` 标志，`clone3` 返回 ENOSYS 让 libc 回退到可过滤的 `clone`；禁止 `AF_VSOCK` 套接字。

**容器内的沙箱与浏览器**：容器里没有 Docker socket（挂载它等于把主机 root 交给 Agent），因此 `deploy/crewbase.patch.yml` 把沙箱换成 `sandbox-none`，沙箱模式的命令会被拒绝而不是无隔离执行；需要隔离执行命令时请用 `install-server.sh` 直接部署在主机上。默认镜像（distroless）没有浏览器；需要浏览器时：

```bash
CREWBASE_RUNTIME=chromium docker compose up -d --build
```

并按 `crewbase.patch.yml` 中的注释启用 `browser`：seccomp 禁止新建命名空间，Chromium 自带的沙箱无法启动，需要 `--no-sandbox`，由容器本身（无能力、seccomp、只读根）作为隔离边界。

**访问方式**（任选其一）：

- `docker compose exec crewbase crew ...`：在主机上直接使用 CLI；
- Tailscale sidecar：在 `.env` 填 `TS_AUTHKEY`，`docker compose --profile tailscale up -d`；sidecar 共享 crewbase 的网络命名空间，通过 `tailscale-serve.json` 把 7788 只发布到你的 tailnet；
- 主机回环 + SSH / SSM：`docker compose -f docker-compose.yml -f docker-compose.loopback.yml up -d`，端口只发布在主机的 `127.0.0.1:7788`。这个覆盖文件里的 `127.0.0.1` 绝不能删除或改成 `0.0.0.0`。此时容器内网关监听 `0.0.0.0`（容器自身命名空间），`crew doctor` 会给出非回环警告，属预期。

## 4. 镜像：`Dockerfile`

多阶段构建：Node 阶段构建 `apps/web`（pnpm）→ Go 阶段把 UI 嵌入并静态编译 `crewd` 与 `crew`（`CGO_ENABLED=0`，SQLite 为纯 Go 实现）→ 运行时镜像。

| 构建参数 | 默认 | 说明 |
|---|---|---|
| `RUNTIME` | `distroless` | `distroless`（`gcr.io/distroless/static-debian12:nonroot`，无 shell 无浏览器）或 `chromium`（Alpine + Chromium + 中日韩字体） |
| `GOPROXY` | `https://proxy.golang.org,direct` | 国内可用 `https://goproxy.cn,direct` |
| `NPM_REGISTRY` | 空 | 国内可用 `https://registry.npmmirror.com` |
| `ALPINE_MIRROR` | 空 | 国内可用 `mirrors.aliyun.com`（仅 chromium 运行时） |

镜像以 uid 65532 运行，数据在 `/data`（`CREWBASE_HOME`），没有 `EXPOSE`。

## 5. 阿里云 ECS：`deploy/aliyun/`

适用：ECS（Ubuntu 24.04）或轻量应用服务器（Ubuntu 24.04 镜像）。

1. 创建实例时挂载一块 **ESSD 数据盘**；安全组**不放行任何入站**（需要 SSH 时只放行自己的 IP，或用 Workbench 远程连接）。
2. 在「实例自定义数据」中粘贴 `deploy/aliyun/user-data.sh`，或登录后 `sudo REGISTRY_MIRROR=https://<你的ID>.mirror.aliyuncs.com bash user-data.sh`。脚本会：
   - 自动识别空白数据盘，格式化为 ext4 并按 UUID 挂载到 `/data`（已有文件系统不会被格式化）；
   - 从 `mirrors.aliyun.com` 安装 Docker CE 与 Compose 插件；
   - 写入 `/etc/docker/daemon.json` 的 `registry-mirrors`（镜像加速地址在「容器镜像服务 ACR → 镜像工具 → 镜像加速器」获取）；
   - 构建时使用 `goproxy.cn`、`npmmirror` 与阿里云 Alpine 源；
   - 用 `deploy/aliyun/crewbase.patch.yml` 预置 **DeepSeek / 通义千问（DashScope）/ Kimi（Moonshot）** 三个 OpenAI 兼容提供方，Key 通过 `env:DEEPSEEK_API_KEY`、`env:DASHSCOPE_API_KEY`、`env:MOONSHOT_API_KEY` 引用；
   - 把数据卷绑定到 ESSD 上的 `/data/crewbase`，启动加固版 compose。
3. 在 `/opt/crewbase/deploy/.env` 填写 Key 后 `docker compose up -d`；`docker compose exec crewbase crew doctor` 确认模型可达。
4. 访问：设置 `TS_AUTHKEY` 使用 Tailscale，或 SSH 隧道 + loopback 覆盖文件。

## 6. AWS：`deploy/aws/`

### EC2（Docker Compose）

`deploy/aws/user-data.sh` 支持 Amazon Linux 2023 与 Ubuntu 24.04：挂载第二块 EBS（gp3）到 `/data`、安装 Docker 与 Compose、启动加固版 compose。安全组不设入站规则，用 **SSM Session Manager** 登录；配合 `docker-compose.loopback.yml` 可以用 `AWS-StartPortForwardingSession` 把 7788 转发到本机，全程无入站端口。

### ECS / Fargate + EFS

`deploy/aws/ecs-task-definition.json` 是任务定义模板，替换所有 `<...>` 占位符：

- 镜像推到 ECR（建议 `docker buildx build --platform linux/arm64`，模板使用 ARM64）；
- **EFS 访问点**：POSIX 用户 uid/gid `65532`，根目录创建权限 `0700`；启用传输加密与 IAM 授权，任务角色需要 `elasticfilesystem:ClientMount`、`ClientWrite`；
- 补丁文件放在 EFS 上的 `/data/crewbase.patch.yml`（内容参考 `deploy/crewbase.patch.yml`）；
- 模型 Key 放在 Secrets Manager，通过 `secrets` 注入为环境变量，补丁用 `env:NAME` 引用；
- 服务使用私有子网，安全组无入站规则；`portMappings` 为空，不挂负载均衡；
- 加固：`readonlyRootFilesystem`、`user 65532`、`capabilities.drop: ALL`、`initProcessEnabled`。Fargate 不支持自定义 seccomp profile 与 `shm_size`（使用平台默认 seccomp），也不支持 tmpfs，因此 `TMPDIR` 指向 EFS 上的 `/data/tmp`；需要浏览器或完整加固时请用 EC2 + Compose；
- 访问：在任务中加入 Tailscale sidecar（userspace 模式），或使用 ECS Exec（`aws ecs execute-command ... --command "crew agents"`）。

## 7. 可选插件

server 部署建议启用审计日志；以下插件尚未进入默认组合包时，用补丁启用：

```yaml
# 审计日志：只追加、哈希链，${dir}/audit/audit-YYYYMM.jsonl
- id: audit
  name: '@crewbase/audit'
  config: { dir: /var/lib/crewbase }
# 审计导出 API（仅桌面端设备）：GET /api/audit?from=&to=&type=&limit=，GET /api/audit/verify
- id: audit-api
  name: '@crewbase/audit-api'
# 持久目标（R-4）
- id: goals
  name: '@crewbase/goals'
- id: goals-api
  name: '@crewbase/goals-api'
# OpenTelemetry 导出（默认关闭；默认不导出消息内容与工具参数 / 结果）
- id: otel
  name: '@crewbase/otel'
  config:
    endpoint: http://127.0.0.1:4318
    headers: { Authorization: 'Bearer ${env:OTEL_TOKEN}' }
    includeContent: false
```

审计记录不写入会话日志，也不会进入模型上下文。校验哈希链：`GET /api/audit/verify`。

## 8. 升级与备份

- systemd：`git pull && sudo ./deploy/install-server.sh`；Compose：`git pull && docker compose up -d --build`。
- 备份数据目录即可（`/var/lib/crewbase` 或 compose 的数据卷 / ESSD / EFS）。会话日志与审计日志都是只追加的 JSONL，可以直接增量备份；恢复后用 `/api/audit/verify` 校验审计链。
- 重启或恢复后，持久目标的自动续跑默认关闭，需要人通过 `POST /api/sessions/{id}/goal/authorize` 重新授权（[06-security-model.md §9](06-security-model.md)）。


## 6. 中继：零入站端口的远程访问（`crew-relay`）

手机或其他电脑要在外面连到你的 Crewbase，而 Crewbase 所在的机器不开放任何入站端口：两边都**主动连出**到一台中继服务器。

```
手机浏览器 ──wss──▶ crew-relay ◀──wss── crewd（家里 / 云主机，只出站）
```

**安全性**
- 端到端加密：配对链接里带着这台 crewd 的公钥（放在 URL 的 `#` 之后，不会发给中继）。手机和 crewd 用 ECDH P-256 + HKDF-SHA256 协商出 AES-256-GCM 密钥，中继只看到密文，伪造或篡改的帧会被丢弃并断开。
- crewd 在中继上的身份由它的密钥派生（`relay-key.pem`，0600），中继用签名挑战校验，别人冒充不了你的主机。
- 设备令牌在加密通道里传，中继看不到；设备令牌只保存哈希（`devices.json`，0600），随时可在「设置 › 主机与设备」里移除，移除后立即断开。
- 手机默认是**手机权限**：查看、审批、发消息；不能改规则、装插件、开主机模式（服务端按路由强制）。配对为「电脑」的设备才有完全控制。
- 中继也会提供网页应用本身：请使用你信任的中继（最好自己部署），因为页面代码由它提供。

**部署中继**（任何有公网 HTTPS 的机器，例如一台小 VPS）：

```bash
go build -o crew-relay ./apps/relayd          # 先 make web 可内置网页应用
./crew-relay --addr :443 --tls-cert fullchain.pem --tls-key privkey.pem
# 或放在 Caddy / Nginx 后面：./crew-relay --addr 127.0.0.1:8080
```

**让 crewd 连上中继**（`~/.crewbase/crewbase.patch.yml` 或 `/etc/crewbase/crewbase.patch.yml`）：

```yaml
- id: relay
  config:
    url: https://relay.example.org
```

重启 crewd 后，「设置 › 主机与设备」会显示「已连接中继」。点「配对手机」，用手机扫二维码，输入配对码（5 分钟内有效，只能用一次）即可。手机上可以「添加到主屏幕」作为应用使用；在「设置 › 通用」里开启通知后，有审批等你时会提醒。

## 远端文本节点

适用于一台可信桌面与一台专用的常开主机。两端使用支持该功能的 Crewbase。节点使用自己的模型配置和用量额度。先确认服务端的 `crewd --profile server` 在 `127.0.0.1:7788` 监听，选用已接通的文本模型。保持两端系统时钟同步。

1. 运行 `openssl rand -hex 32` 生成一把独立密钥。通过安全通道交给两端，替换下方占位符。不要复用网关令牌，也不要把密钥放进聊天、仓库或 SSH 参数。
2. 文件放在各自实例的数据根目录，与 `primary-*.json` 同级，通常为 `~/.crewbase`。用对应服务账号创建文件，Unix 上先设置 `umask 077`，已有文件设为 `0600`，Windows 上限定为当前账号可读写。只使用普通文件。
3. 服务端创建 `primary-worker.json`，将 `provider/model` 换成服务端的真实模型引用。

```json
{"key":"替换为64位十六进制密钥","model":"provider/model","daily":10}
```

4. 桌面端创建 `primary-peer.json`。端口是桌面本机的 SSH 转发端口。

```json
{"key":"替换为相同的64位十六进制密钥","port":17788}
```

5. 重启两端。核实 SSH 主机指纹，确认本机端口可用并建立隧道。桌面仅请求本机回环地址。节点只接受携带专用密钥、无浏览器 Origin 的回环请求。不要公开该接口或通过公网反向代理转发。

```sh
ssh -NT -o ExitOnForwardFailure=yes -L 127.0.0.1:17788:127.0.0.1:7788 user@worker
```

6. 在[助理设置](primary-assistant.md#可选的远端文本任务)打开授权，用一条公开短文本测试。若没有开关，查看桌面启动日志并检查文件位置、权限和端口。若未接单，检查隧道、服务端日志、模型和密钥。无效的节点配置只禁用对应功能。

单个节点最多同时处理两步，每步限时 5 分钟，请求最多输出 3000 Token。每天默认接受 10 次新请求，`daily` 可设为 1 到 1000，重复提交同一任务沿用已有回执。回执含模型结果，保存在节点的 `primary-receipts.json`，到期即不可取，服务运行期间每 15 分钟清理。节点重启后未完成的推理标记为中断。轮换密钥会清空旧回执，轮换前先收取所需结果。停用时先关闭授权，再移除两端配置并重启。

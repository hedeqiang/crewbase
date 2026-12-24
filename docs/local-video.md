# 在聊天里做视频

例如，给助理一段已放入工作区的产品录屏，告诉它「把这段录屏剪成 20 秒的竖屏教程，标出点击的位置，保留工程」。制作完可以继续说「第二段换一句文案，导出横屏版」。

## 本机剪辑和动画

在运行 Crewbase 主机的电脑上安装 Chrome、Chromium 或 Edge，以及带 H.264 编码器的 FFmpeg。可以在「设置 › 插件与技能」安装内置的 video-studio 技能。即使没有配置视频模型，助理也能按需加载下面的工具。

1. 用 `video_studio` 检查环境并取得当前工程格式。它会试编码一帧，优先使用 Mac 的 VideoToolbox、其他平台的 NVENC 或 QSV，最后尝试 CPU 上的 libx264。浏览器可通过 CREWBASE_BROWSER 指定，FFmpeg 从 PATH 和 macOS 的 Homebrew 路径查找。
2. 用 `write_file` 在工作区写入 film.json。项目支持标题、正文、柱状图、图片、视频裁剪、点击标记和可动画的文字、矩形与椭圆图层。图层按数组顺序绘制。素材路径相对于工作区。
3. 调用 `video_render`，参数如 `{"project":"film.json","assets":["demo.mp4"]}`。只读取清单中列出的素材。渲染在主机本地进行，模型规划分镜仍使用当前助理的模型。工程不执行自定义脚本。视频为无声 H.264 MP4，当前不保留录屏音轨。
4. 聊天中显示进度和工程入口。也可用 `video_status` 查询。渲染完成后先逐帧解码检查，再保存到工作区 generated/，并通知文档库。改工程后再次渲染会保留旧成片。关闭主机将中止运行中的任务。

例子（demo.mp4 至少 4 秒）：

```json
{
  "title": "新功能演示",
  "aspect": "16:9",
  "resolution": "1080p",
  "scenes": [
    {"seconds": 2, "title": "添加群", "text": "从已有机器人开始。"},
    {"seconds": 4, "source": "demo.mp4", "title": "选择群聊", "markers": [{"at": 1.5, "x": 0.5, "y": 0.35}]}
  ]
}
```

默认 720p、25 帧每秒。可选 1080p、24 或 30 帧每秒，横屏 16:9、竖屏 9:16 或方形 1:1。每个工程最多 40 段、180 秒。支持 PNG、JPEG、WebP（单图上限 20 MiB）和 MP4、WebM（单个上限 512 MiB），总素材上限 1 GiB。单个助理同时最多执行两个视频任务。

在具备上述依赖的主机上，可运行 `GOWORK=off CREWBASE_TEST_RENDER=1 go test -count=1 ./features/media/...`，用真实浏览器和编码器验证图片成片及改为竖屏后二次导出。

## 本机 AI 生成镜头

在「设置 › 模型 › 提供方 › 本机模型 › ComfyUI」选择模型下载源并点击「下载并启动」。需要先安装 [uv](https://docs.astral.sh/uv/getting-started/installation/)。安装器准备独立的 Python 3.12 环境、[ComfyUI v0.50.0](https://github.com/Comfy-Org/ComfyUI/releases/tag/v0.50.0) 和下列两个权重。安装前请查阅模型许可。模型约 16.1 GB，安装时建议预留 30 GB 磁盘空间。显存或统一内存占用取决于分辨率、帧数和设备，建议先跑 360p 短镜头。

- [LTX-Video 2B Distilled](https://huggingface.co/Lightricks/LTX-Video) 放在 `models/checkpoints/ltxv-2b-0.9.8-distilled.safetensors`。
- [T5 XXL FP16](https://huggingface.co/comfyanonymous/flux_text_encoders) 放在 `models/text_encoders/t5xxl_fp16.safetensors`。

下载源切换只影响权重。引擎从 GitHub 获取，Python 依赖由 uv 安装。权重按分片续传，SHA-256 校验通过后才对引擎可见。文件保存在主机系统用户缓存下的 `Crewbase/LocalVideo`，macOS 上为 `~/Library/Caches/Crewbase/LocalVideo`。服务仅监听 127.0.0.1:8188，禁用自定义节点、合作方 API 和视频提示词元数据。启动后首次生成时加载模型。离开设置后会继续运行，停止服务或退出主机会中断任务并保留模型。启动失败可查看该目录的 engine.log。

已在本机运行 ComfyUI 的用户也能把上述权重放入对应目录，使用相同端口和内置节点即可自动发现。Crewbase 不会停止已有的服务。ComfyUI 会保留上传的首帧和生成结果，清理前请先在工作区确认成片已保存。

在聊天里说「在本机生成 3 秒的锦鲤游过池塘的视频」，或提供工作区图片作为首帧。助理使用 `video_local`，仅向本机提交固定的推理工作流，不会自动切换至云端视频服务。对话和分镜规划仍使用当前助理配置的模型。

- 输入为单个镜头的英文描述，可选工作区 PNG、JPEG 或 WebP 首帧。
- 输出为无声 MP4，24 帧每秒。可选 16:9 或 9:16，360p 支持 1 至 6 秒，720p 支持 1 至 4 秒。默认 360p 横屏 3 秒。
- 可用 `video_status` 查看任务。聊天中采样进度到 100% 后还需要解码和编码。将生成的文件路径填入上文工程的 source 和 assets 可以继续剪辑、加字幕和拼接。

已有本机服务时，运行 `GOWORK=off CREWBASE_TEST_LOCAL_VIDEO=1 go test -count=1 -timeout=10m ./features/media -run TestLocalVideoEndToEnd` 可在隔离工作区通过真实的助理工具调用生成一秒视频。

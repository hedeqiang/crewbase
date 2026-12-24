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

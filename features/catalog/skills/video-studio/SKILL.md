---
name: video-studio
description: Make and revise a local MP4 from workspace recordings, stills, animated graphics or data. 本机视频制作、产品演示、数据动画、剪辑和竖屏短片。
---
# Local video production

Use video_studio to check Chrome and FFmpeg on the connected host and get the
current project format. No video model is needed to render. If a dependency
is missing, explain which one. Never substitute a paid or remote service for
local work without permission.

1. Identify the viewer and the point they should take away. Make a short
   shot list from the supplied material. Keep original files intact. Use real
   screen recordings for software demos, with demo data or safe crops.
2. Write a named JSON file with write_file. Pick 16:9 for presentations,
   9:16 for phone videos. Use a clear visual hierarchy, short captions and
   one action per scene. Time markers to clicks in the cropped recording.
   Use bars for sourced, comparable nonnegative data. Use canvas layers for
   custom graphic motion. The renderer produces a silent MP4.
3. Call video_render with the project path and each referenced workspace
   asset path in assets. Tell the user the render is running. It returns
   to chat and the library automatically. Use video_status when asked.
4. Check representative frames with available media tools. For revisions,
   edit the existing project, preserve unchanged shots and render a new
   version. The user can open the project from the video in chat.

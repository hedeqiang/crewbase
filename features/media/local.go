package media

import (
	"context"
	"fmt"
	"math"

	"github.com/hedeqiang/crewbase/core/llm"
	"github.com/hedeqiang/crewbase/core/tools"
	"github.com/hedeqiang/crewbase/features/media/studio"
	"github.com/hedeqiang/crewbase/providers/llm/comfy"
)

func (s *Service) registerLocalTools() {
	for _, t := range []*tools.Tool{
		s.videoStatusTool(),
		{
			Name: "video_local", Category: tools.CategoryWrite, PathArgs: []string{"image"},
			Description: "Generate a new silent video from text or an optional first image with local LTX-Video on this machine via ComfyUI. 本机 AI 文生视频、图生视频，不调用云端。For editing existing footage or charts use video_render. Never substitute cloud video automatically.",
			Params: tools.Schema(map[string]any{
				"prompt":     tools.Prop("string", "Describe a single shot in English, including subject, visible action, lighting and camera motion."),
				"seconds":    tools.Prop("integer", "Default 3. Use 1-6 at 360p, 1-4 at 720p."),
				"aspect":     map[string]any{"type": "string", "enum": []string{"16:9", "9:16"}},
				"resolution": map[string]any{"type": "string", "enum": []string{"360p", "720p"}, "description": "360p default preview, 720p needs more memory."},
				"image":      tools.Prop("string", "Optional PNG, JPEG or WebP first frame in the workspace."),
			}, "prompt"),
			Classify: func(c tools.Call) (string, string) { return tools.CategoryWrite, "本机 AI · " + videoSummary(c) },
			Execute:  s.inferLocal,
		},
		{
			Name: "video_studio", Category: tools.CategoryRead,
			Description: "Check local video tools and get the editable JSON project format for video_render. 本机视频制作、剪辑、动画和数据图表。",
			Params:      tools.Schema(map[string]any{}),
			Execute: func(ctx context.Context, _ tools.Call) (tools.Result, error) {
				e, err := studio.Probe(ctx)
				if err != nil {
					return tools.Errorf("%v. Do not switch to cloud generation without consent.", err), nil
				}
				return tools.Text(fmt.Sprintf("Offline rendering ready: Chromium + FFmpeg (%s).\n%s", e.Encoder, studio.Guide)), nil
			},
		},
		{
			Name: "video_render", Category: tools.CategoryWrite, PathArgs: []string{"project", "assets"},
			Description: "Render an editable project into an MP4 locally. Product demos, clips, cuts, charts, captions, animation. 本机生成视频、剪辑、录屏演示、动态报告。Call video_studio for the project format first. Runs in background, saved to generated/ and displayed in chat. No video model required.",
			Params: tools.Schema(map[string]any{
				"project": tools.Prop("string", "Workspace-relative JSON project file created with write_file. Use video_studio for format."),
				"assets":  map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "Workspace-relative paths of all images and video clips in the project."},
			}, "project"),
			Classify: func(c tools.Call) (string, string) {
				return tools.CategoryWrite, "本机渲染视频 · " + short(c.String("project"), 80)
			},
			Execute: s.render,
		},
	} {
		t.Load, t.Group = tools.LoadDeferred, "media"
		s.reg.Register(s.c, t)
	}
}

func (s *Service) render(ctx context.Context, call tools.Call) (tools.Result, error) {
	var a struct {
		Project string   `json:"project"`
		Assets  []string `json:"assets"`
	}
	if err := call.Decode(&a); err != nil {
		return tools.Errorf("bad arguments: %v", err), nil
	}
	p, err := studio.Load(call.Workspace, a.Project, a.Assets)
	if err != nil {
		return tools.Errorf("%v. See video_studio for the project format.", err), nil
	}
	e, err := studio.Probe(ctx)
	if err != nil {
		return tools.Errorf("%v", err), nil
	}
	args := VideoArgs{Prompt: p.Title, Seconds: int(math.Round(float64(p.Frames()) / float64(p.FPS))), Aspect: p.Aspect, Resolution: p.Resolution}
	return s.jobs.launch(call, args, llm.ModelRef{Provider: "local", Model: "render"}, true, func(ctx context.Context, progress func(llm.VideoProgress)) (llm.Video, error) {
		out, err := e.Render(ctx, call.Workspace, p, func(n int) { progress(llm.VideoProgress{Status: "rendering", Percent: n}) })
		if err != nil {
			return llm.Video{}, err
		}
		return llm.Video{Mime: "video/mp4", Body: out, Size: -1}, nil
	})
}

// The local tool pins the adapter before loading the first frame, and
// jobs.start checks the actual selected adapter again before dispatch.
func (s *Service) inferLocal(ctx context.Context, call tools.Call) (tools.Result, error) {
	var a VideoArgs
	if err := call.Decode(&a); err != nil {
		return tools.Errorf("bad arguments: %v", err), nil
	}
	if a.Model != "" {
		return tools.Errorf("video_local chooses its own local model"), nil
	}
	a.localDefaults()
	if err := a.check(); err != nil {
		return tools.Errorf("%v", err), nil
	}
	if err := comfy.Validate(a.Seconds, a.Resolution); err != nil {
		return tools.Errorf("%v", err), nil
	}
	for _, ad := range s.llms.List() {
		if _, ok := ad.(*comfy.Adapter); ok {
			a.Model = llm.ModelRef{Provider: ad.ID(), Model: comfy.Model}.String()
			return s.jobs.start(ctx, call, a, true)
		}
	}
	return tools.Errorf("Local LTX-Video is unavailable. Enable it in Settings › Models › Providers › ComfyUI, or start loopback ComfyUI with both model files. No cloud request was made. Do not switch to the cloud without permission."), nil
}

func (a *VideoArgs) localDefaults() {
	if a.Seconds == 0 {
		a.Seconds = 3
	}
	if a.Resolution == "" {
		a.Resolution = "360p"
	}
	if a.Aspect == "" {
		a.Aspect = "16:9"
	}
}

// Package comfy runs a fixed LTX-Video graph on a loopback ComfyUI.
// Users and agents supply content, never node types or executable workflows.
package comfy

import (
	"errors"
	"fmt"

	"github.com/hedeqiang/crewbase/core/llm"
)

const (
	Model       = "ltxv-2b-0.9.8-distilled"
	ModelName   = "LTX-Video 2B Distilled"
	ModelBytes  = 6_340_744_492 + 9_787_841_024 // checkpoint and T5 encoder
	Checkpoint  = Model + ".safetensors"
	TextEncoder = "t5xxl_fp16.safetensors"
	saveNode    = "save"
)

type inputs map[string]any
type node struct {
	Type   string `json:"class_type"`
	Inputs inputs `json:"inputs"`
}

func link(id string, index int) []any { return []any{id, index} }

func Validate(seconds int, resolution string) error {
	if resolution != "" && resolution != "360p" && resolution != "720p" {
		return errors.New("local LTX supports 360p or 720p")
	}
	if seconds < 0 || seconds > 6 || (resolution == "720p" && seconds > 4) {
		return errors.New("local LTX supports 1–6 seconds at 360p or 1–4 seconds at 720p")
	}
	return nil
}

// Sample 8n+1 frames, then trim the extra frame. The latent spatial
// dimensions must be multiples of 32. Crop the padding after VAE decode.
func graph(req llm.VideoRequest, image string, seed uint32) (map[string]node, error) {
	if req.Model != Model {
		return nil, fmt.Errorf("unsupported local model %q", req.Model)
	}
	if req.Prompt == "" || len(req.Prompt) > 32000 {
		return nil, errors.New("provide a short shot description")
	}
	w, h := 640, 360
	if err := Validate(req.Seconds, req.Resolution); err != nil {
		return nil, err
	}
	if req.Resolution == "720p" {
		w, h = 1280, 720
	}
	switch req.Aspect {
	case "", "16:9":
	case "9:16":
		w, h = h, w
	default:
		return nil, errors.New("local LTX supports 16:9 or 9:16")
	}
	seconds := req.Seconds
	if seconds == 0 {
		seconds = 3
	}
	const fps = 24
	frames := seconds * fps
	latent := inputs{"width": (w + 31) / 32 * 32, "height": (h + 31) / 32 * 32, "length": frames + 1, "batch_size": 1}
	g := map[string]node{
		"model":     {"CheckpointLoaderSimple", inputs{"ckpt_name": Checkpoint}},
		"encoder":   {"CLIPLoader", inputs{"clip_name": TextEncoder, "type": "ltxv"}},
		"prompt":    {"CLIPTextEncode", inputs{"clip": link("encoder", 0), "text": req.Prompt}},
		"negative":  {"ConditioningZeroOut", inputs{"conditioning": link("prompt", 0)}},
		"condition": {"LTXVConditioning", inputs{"frame_rate": fps, "positive": link("prompt", 0), "negative": link("negative", 0)}},
		"latent":    {"EmptyLTXVLatentVideo", latent},
		"sampler":   {"KSamplerSelect", inputs{"sampler_name": "euler"}},
		// Single-resolution distilled schedule, no second upscaler checkpoint.
		"sigmas": {"ManualSigmas", inputs{"sigmas": "1, 0.99375, 0.9875, 0.98125, 0.975, 0.909375, 0.725, 0.421875, 0"}},
		"sample": {"SamplerCustom", inputs{"model": link("model", 0), "add_noise": true, "noise_seed": seed, "cfg": 1.0,
			"positive": link("condition", 0), "negative": link("condition", 1), "latent_image": link("latent", 0),
			"sampler": link("sampler", 0), "sigmas": link("sigmas", 0)}},
		"decode": {"VAEDecode", inputs{"samples": link("sample", 0), "vae": link("model", 2)}},
		"trim":   {"ImageFromBatch", inputs{"image": link("decode", 0), "batch_index": 0, "length": frames}},
		"resize": {"ImageScale", inputs{"image": link("trim", 0), "width": w, "height": h, "upscale_method": "lanczos", "crop": "center"}},
		"video":  {"CreateVideo", inputs{"images": link("resize", 0), "fps": fps}},
		saveNode: {"SaveVideo", inputs{"video": link("video", 0), "filename_prefix": fmt.Sprintf("crewbase_%08x", seed), "format": "mp4", "format.codec": "h264", "codec": "h264"}},
	}
	if req.Resolution == "720p" {
		g["decode"] = node{"VAEDecodeTiled", inputs{"samples": link("sample", 0), "vae": link("model", 2), "tile_size": 512, "overlap": 64, "temporal_size": 32, "temporal_overlap": 8}}
	}
	if image != "" {
		g["image"] = node{"LoadImage", inputs{"image": image}}
		// LTXVImgToVideo normally crops to the padded latent ratio. Cropping
		// the decoded batch again visibly zooms the first frame. Frame once
		// at the requested aspect, then undo the padding resize on output.
		g["first"] = node{"ImageFromBatch", inputs{"image": link("image", 0), "batch_index": 0, "length": 1}}
		g["frame"] = node{"ImageScale", inputs{"image": link("first", 0), "width": w, "height": h, "upscale_method": "lanczos", "crop": "center"}}
		g["align"] = node{"ImageScale", inputs{"image": link("frame", 0), "width": latent["width"], "height": latent["height"], "upscale_method": "bicubic", "crop": "disabled"}}
		g["resize"].Inputs["crop"] = "disabled"
		latent["positive"], latent["negative"] = link("condition", 0), link("condition", 1)
		latent["image"], latent["strength"], latent["vae"] = link("align", 0), 1.0, link("model", 2)
		g["latent"] = node{"LTXVImgToVideo", latent}
		sample := g["sample"].Inputs
		sample["positive"], sample["negative"], sample["latent_image"] = link("latent", 0), link("latent", 1), link("latent", 2)
	}
	return g, nil
}

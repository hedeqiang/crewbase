// Package studio renders declarative, offline video projects. Only Crewbase's
// own Canvas program runs in the browser. A project cannot supply scripts,
// URLs, FFmpeg flags or output paths.
package studio

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

const Guide = `Local, silent MP4. Use write_file to make a UTF-8 JSON project in the workspace, then video_render(project="film.json", assets=["clip.mp4"]). Keep this editable project for revisions. No network or shell commands.
Example {"title":"Launch","aspect":"16:9","resolution":"1080p","fps":25,"theme":"light","accent":"#047857","scenes":[{"seconds":3,"title":"One bot","text":"Manage every group together."},{"seconds":5,"title":"Select a group","source":"clip.mp4","start":1,"markers":[{"at":2,"x":0.4,"y":0.5}]},{"seconds":4,"title":"This week","bars":[{"label":"Mon","value":24},{"label":"Tue","value":41}]}]}
Defaults 16:9, 720p, 25 fps, light. Also 9:16 or 1:1, 1080p, 24/30 fps, dark. Up to 40 scenes (0.5–60s each, 180s total). Use short titles and captions. Each scene is a title card, an animated bar chart (1-6 nonnegative values), or a PNG/JPEG/WebP/MP4/WebM from the workspace. List every source in the tool's assets. Optional "start" in seconds, "crop":[x,y,width,height] in source pixels, "layout":"full" to fill the screen with media and overlay captions, markers in seconds and 0–1 coordinates within the crop. Keep source clips long enough.
Optional "layers" on any scene, drawn in order. Use "layout":"canvas" without a source for a blank stage. Example [{"type":"text","text":"Hello","color":"#127569","x":0.5,"y":0.6,"w":0.8,"h":0.07,"dy":-0.1,"at":0,"duration":0.6,"fade":true}]. Type text, rect or ellipse. x,y center and w,h size as fractions of frame, h is font size for text. dx,dy animate relative motion. at, duration (motion), until (hide) in seconds. No invented metrics. After completion, check the frames before delivery. Change individual scenes in the same file and render again for revisions.`

type Project struct {
	Title      string  `json:"title"`
	Aspect     string  `json:"aspect"`
	Resolution string  `json:"resolution"`
	FPS        int     `json:"fps"`
	Theme      string  `json:"theme"`
	Accent     string  `json:"accent"`
	Scenes     []Scene `json:"scenes"`
}

type Layer struct {
	Type     string  `json:"type"`
	Text     string  `json:"text"`
	Color    string  `json:"color"`
	X        float64 `json:"x"`
	Y        float64 `json:"y"`
	W        float64 `json:"w"`
	H        float64 `json:"h"`
	DX       float64 `json:"dx"`
	DY       float64 `json:"dy"`
	At       float64 `json:"at"`
	Duration float64 `json:"duration"`
	Until    float64 `json:"until"`
	Fade     bool    `json:"fade"`
}

type Scene struct {
	Layers  []Layer  `json:"layers"`
	Seconds float64  `json:"seconds"`
	Title   string   `json:"title"`
	Text    string   `json:"text"`
	Source  string   `json:"source"`
	Start   float64  `json:"start"`
	Crop    []int    `json:"crop"`
	Layout  string   `json:"layout"`
	Markers []Marker `json:"markers"`
	Bars    []Bar    `json:"bars"`
}

type Marker struct {
	At float64 `json:"at"`
	X  float64 `json:"x"`
	Y  float64 `json:"y"`
}

type Bar struct {
	Label string  `json:"label"`
	Value float64 `json:"value"`
}

func (p Project) Size() (int, int) {
	w, h := 1280, 720
	if p.Resolution == "1080p" {
		w, h = 1920, 1080
	}
	if p.Aspect == "1:1" {
		return h, h
	}
	if p.Aspect == "9:16" {
		return h, w
	}
	return w, h
}

func (s Scene) frames(fps int) int { return int(s.Seconds*float64(fps) + .5) }
func (p Project) Frames() int {
	n := 0
	for _, s := range p.Scenes {
		n += s.frames(p.FPS)
	}
	return n
}

var hex = regexp.MustCompile(`^#[0-9a-fA-F]{6}$`)

func (s Scene) validate(assets []string) error {
	if s.Seconds < 0.5 || s.Seconds > 60 || s.Start < 0 || s.Start > 86400 {
		return errors.New("seconds must be 0.5–60 and start 0–86400")
	}
	if len([]rune(s.Title)) > 90 || len([]rune(s.Text)) > 240 {
		return errors.New("shorten title (90 characters) or text (240 characters)")
	}
	if s.Source == "" {
		if len(s.Crop) > 0 || s.Start != 0 || len(s.Markers) > 0 || (s.Layout != "" && s.Layout != "canvas") {
			return errors.New("crop, start, markers and layout need a source")
		}
		if strings.TrimSpace(s.Title+s.Text) == "" && len(s.Bars) == 0 && len(s.Layers) == 0 {
			return errors.New("empty scene")
		}
	} else {
		if !slices.Contains(assets, s.Source) || !filepath.IsLocal(s.Source) {
			return fmt.Errorf("list workspace source %q in assets", s.Source)
		}
		if len(s.Bars) > 0 || (s.Layout != "" && s.Layout != "full") {
			return errors.New("source cannot have bars, layout must be full or omitted")
		}
		if c := s.Crop; len(c) > 0 && (len(c) != 4 || c[0] < 0 || c[1] < 0 || c[2] < 1 || c[3] < 1 || slices.Max(c) > 32768) {
			return errors.New("invalid crop [x,y,width,height]")
		}
	}
	if s.Layout == "canvas" && (s.Title != "" || s.Text != "" || len(s.Bars) > 0) {
		return errors.New("canvas uses layers only")
	}
	if len(s.Layers) > 80 {
		return errors.New("at most 80 layers per scene")
	}
	for i, l := range s.Layers {
		if !slices.Contains([]string{"text", "ellipse", "rect"}, l.Type) || !hex.MatchString(l.Color) || (l.Type == "text" && (l.Text == "" || len([]rune(l.Text)) > 180)) ||
			l.X < 0 || l.Y < 0 || l.X > 1 || l.Y > 1 || l.W <= 0 || l.H <= 0 || l.W > 2 || l.H > 2 || l.DX < -2 || l.DX > 2 || l.DY < -2 || l.DY > 2 ||
			l.At < 0 || l.At >= s.Seconds || l.Duration < 0 || l.Duration > 60 || l.Until != 0 && (l.Until <= l.At || l.Until > s.Seconds) {
			return fmt.Errorf("invalid layer %d: check type, color, placement and timing", i+1)
		}
	}
	if len(s.Markers) > 40 || len(s.Bars) > 6 {
		return errors.New("at most 40 markers or 6 bars per scene")
	}
	for _, m := range s.Markers {
		if m.At < 0 || m.At >= s.Seconds || m.X < 0 || m.X > 1 || m.Y < 0 || m.Y > 1 {
			return errors.New("marker must be within scene time and 0–1 bounds")
		}
	}
	for _, b := range s.Bars {
		if b.Value < 0 || b.Value > 1e12 || strings.TrimSpace(b.Label) == "" || len([]rune(b.Label)) > 40 {
			return errors.New("bars need short labels and nonnegative values up to 1e12")
		}
	}
	return nil
}

// Open project inputs through os.Root, including when a symlink changes
// between validating the project and starting the background job.
func open(workspace, path string, limit int64) (*os.File, error) {
	if !filepath.IsLocal(path) {
		return nil, errors.New("expected a workspace-relative path")
	}
	root, err := os.OpenRoot(workspace)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	st, err := root.Stat(path)
	if err != nil {
		return nil, err
	}
	if !st.Mode().IsRegular() || st.Size() > limit {
		return nil, fmt.Errorf("%s must be a regular file up to %d bytes", path, limit)
	}
	return root.Open(path)
}

func Load(workspace, path string, assets []string) (Project, error) {
	p := Project{FPS: 25, Aspect: "16:9", Resolution: "720p", Theme: "light", Accent: "#078570"}
	const max = 256 << 10
	f, err := open(workspace, path, max)
	if err != nil {
		return p, err
	}
	defer f.Close()
	d := json.NewDecoder(io.LimitReader(f, max+1))
	d.DisallowUnknownFields()
	if err := d.Decode(&p); err != nil {
		return p, fmt.Errorf("project JSON: %w", err)
	}
	if d.Decode(new(any)) != io.EOF {
		return p, errors.New("unexpected data after project")
	}
	if strings.TrimSpace(p.Title) == "" || len([]rune(p.Title)) > 100 || len(p.Scenes) < 1 || len(p.Scenes) > 40 {
		return p, errors.New("provide a project title (1–100 characters) and 1–40 scenes")
	}
	if !slices.Contains([]string{"16:9", "9:16", "1:1"}, p.Aspect) || (p.Resolution != "720p" && p.Resolution != "1080p") || !slices.Contains([]int{24, 25, 30}, p.FPS) {
		return p, errors.New("choose 16:9, 9:16 or 1:1, 720p or 1080p and 24/25/30 fps")
	}
	if (p.Theme != "light" && p.Theme != "dark") || !hex.MatchString(p.Accent) {
		return p, errors.New("choose light or dark and a #rrggbb accent")
	}
	for i, s := range p.Scenes {
		if err := s.validate(assets); err != nil {
			return p, fmt.Errorf("scene %d: %w", i+1, err)
		}
	}
	if p.Frames() > p.FPS*180 {
		return p, errors.New("project exceeds 180 seconds")
	}
	return p, nil
}

type source struct{ path, mime string }

// Stage only explicitly declared sources. Chrome and FFmpeg never receive
// an agent-supplied path. All clips share one bounded scratch space.
func (p Project) stage(workspace, dir string) (map[string]source, error) {
	out := map[string]source{}
	budget := int64(1 << 30)
	for _, s := range p.Scenes {
		if s.Source == "" || out[s.Source].path != "" {
			continue
		}
		path := filepath.Join(dir, fmt.Sprintf("input-%d", len(out)))
		mime, n, err := copySource(workspace, s.Source, path, budget)
		if err != nil {
			return nil, fmt.Errorf("input %s: %w", s.Source, err)
		}
		budget -= n
		out[s.Source] = source{path, mime}
	}
	return out, nil
}

func copySource(workspace, name, path string, budget int64) (string, int64, error) {
	limit := min(budget, 512<<20)
	f, err := open(workspace, name, limit)
	if err != nil {
		return "", 0, err
	}
	defer f.Close()
	head, err := io.ReadAll(io.LimitReader(f, 512))
	if err != nil {
		return "", 0, err
	}
	mime := http.DetectContentType(head)
	switch mime {
	case "image/jpeg", "image/png", "image/webp":
		limit = min(limit, 20<<20)
	case "video/mp4", "video/webm":
	default:
		return "", 0, errors.New("expected PNG, JPEG, WebP, MP4 or WebM bytes")
	}
	dst, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return "", 0, err
	}
	defer dst.Close()
	n, err := io.Copy(dst, io.LimitReader(io.MultiReader(bytes.NewReader(head), f), limit+1))
	if err != nil {
		return "", 0, err
	}
	if n > limit {
		return "", 0, errors.New("source size limit exceeded")
	}
	return mime, n, nil
}

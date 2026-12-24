package primary

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// This is host evidence, not file contents. Only inspect files for which
// the worker already passed the engine's action + existence checks.
type artifact struct {
	File   string `json:"file"`
	Bytes  int64  `json:"bytes"`
	SHA256 string `json:"sha256"`
	Width  int    `json:"width,omitempty"`
	Height int    `json:"height,omitempty"`
}

func inspectFiles(ctx context.Context, workspace string, checks []string) ([]artifact, error) {
	var files []artifact
	for _, check := range checks {
		name, ok := strings.CutPrefix(check, "file:")
		if !ok {
			continue
		}
		if !filepath.IsLocal(name) || workspace == "" {
			return nil, errors.New("deliverable workspace unavailable")
		}
		a, err := inspect(ctx, workspace, name)
		if err != nil {
			return nil, errors.New("cannot verify " + name + ": " + err.Error())
		}
		files = append(files, a)
	}
	return files, nil
}
func inspect(ctx context.Context, workspace, name string) (artifact, error) {
	a := artifact{File: name}
	root, err := os.OpenRoot(workspace)
	if err != nil {
		return a, errors.New("workspace unavailable")
	}
	defer root.Close()
	info, err := root.Lstat(name)
	if err != nil || !info.Mode().IsRegular() || info.Size() == 0 {
		return a, errors.New("missing, empty or non-regular file")
	}
	f, err := root.Open(name)
	if err != nil {
		return a, errors.New("unreadable")
	}
	defer f.Close()
	before, err := f.Stat()
	if err != nil || !os.SameFile(info, before) {
		return a, errors.New("file replaced")
	}
	h := sha256.New()
	buf := make([]byte, 64<<10)
	for a.Bytes < before.Size() {
		if err := ctx.Err(); err != nil {
			return a, err
		}
		n, err := io.ReadFull(f, buf[:min(int64(len(buf)), before.Size()-a.Bytes)])
		if err != nil {
			return a, errors.New("incomplete file")
		}
		h.Write(buf[:n])
		a.Bytes += int64(n)
	}
	a.SHA256 = hex.EncodeToString(h.Sum(nil))
	if _, err := f.Seek(0, 0); err != nil {
		return a, errors.New("unreadable")
	}
	switch strings.ToLower(filepath.Ext(name)) {
	case ".mp4", ".webm", ".mov":
		if err := checkVideo(ctx, f, &a); err != nil {
			return a, err
		}
	case ".json":
		if a.Bytes <= 8<<20 {
			raw, err := io.ReadAll(io.LimitReader(f, a.Bytes))
			if err != nil || !json.Valid(raw) {
				return a, errors.New("invalid JSON")
			}
		}
	case ".png", ".jpg", ".jpeg", ".gif":
		cfg, format, err := image.DecodeConfig(io.LimitReader(f, 4<<20))
		ext := strings.ToLower(filepath.Ext(name))
		if err != nil || cfg.Width < 1 || cfg.Height < 1 || ("."+format != ext && !(ext == ".jpg" && format == "jpeg")) {
			return a, errors.New("invalid image")
		}
		a.Width, a.Height = cfg.Width, cfg.Height
	}
	after, err := root.Lstat(name)
	if err != nil || !os.SameFile(before, after) || before.Size() != after.Size() || !before.ModTime().Equal(after.ModTime()) {
		return a, errors.New("file changed")
	}
	return a, nil
}

// Feed the already opened regular file to a demuxer pinned to this format.
// The fd protocol allows seeking without reopening a model-controlled path
// or fetching external references embedded in the container.
func checkVideo(ctx context.Context, f *os.File, a *artifact) error {
	format := "mov"
	if strings.EqualFold(filepath.Ext(a.File), ".webm") {
		format = "matroska"
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "ffmpeg", "-v", "error", "-nostdin", "-protocol_whitelist", "fd", "-f", format, "-threads", "1", "-i", "fd:", "-map", "0:v:0", "-frames:v", "1", "-f", "framehash", "-")
	cmd.Stdin = f
	out, err := cmd.Output()
	if err != nil {
		return errors.New("video verification requires FFmpeg with fd support and a decodable video")
	}
	frame := false
	for line := range strings.SplitSeq(string(out), "\n") {
		if strings.HasPrefix(line, "#dimensions 0: ") {
			fmt.Sscanf(line, "#dimensions 0: %dx%d", &a.Width, &a.Height)
		}
		if strings.HasPrefix(line, "0,") {
			frame = true
		}
	}
	if !frame || a.Width <= 0 || a.Height <= 0 {
		return errors.New("no video frame decoded")
	}
	return nil
}

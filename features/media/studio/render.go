package studio

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/chromedp/chromedp"
	"github.com/hedeqiang/crewbase/providers/browser/chrome"
)

//go:embed canvas.js
var canvas string

type Engine struct{ Browser, FFmpeg, Encoder string }

func ffmpegPath() string {
	if p, err := exec.LookPath("ffmpeg"); err == nil && filepath.IsAbs(p) {
		return p
	}
	// Bundled macOS apps don't inherit the terminal's Homebrew PATH.
	if runtime.GOOS == "darwin" {
		for _, p := range []string{"/opt/homebrew/bin/ffmpeg", "/usr/local/bin/ffmpeg"} {
			if _, err := exec.LookPath(p); err == nil {
				return p
			}
		}
	}
	return ""
}

// Probe actually encodes a frame. A driver or device may be missing even
// when the FFmpeg binary advertises a hardware encoder.
func Probe(ctx context.Context) (Engine, error) {
	e := Engine{Browser: chrome.FindExecutable(), FFmpeg: ffmpegPath()}
	if e.Browser == "" || e.FFmpeg == "" {
		return e, fmt.Errorf("install missing local tools (Chrome/Chromium/Edge found: %t, FFmpeg found: %t)", e.Browser != "", e.FFmpeg != "")
	}
	choices := []string{"h264_nvenc", "h264_qsv", "libx264"}
	if runtime.GOOS == "darwin" {
		choices = []string{"h264_videotoolbox", "libx264"}
	}
	for _, name := range choices {
		e.Encoder = name
		timeout, cancel := context.WithTimeout(ctx, 5*time.Second)
		args := []string{"-nostdin", "-v", "error", "-f", "lavfi", "-i", "color=s=640x480:d=0.1", "-frames:v", "1"}
		args = append(args, e.codec()...)
		err := exec.CommandContext(timeout, e.FFmpeg, append(args, "-f", "null", "-")...).Run()
		cancel()
		if err == nil {
			return e, nil
		}
		if ctx.Err() != nil {
			return e, ctx.Err()
		}
	}
	return e, errors.New("FFmpeg needs a working H.264 encoder (e.g. libx264)")
}

func (e Engine) codec() []string {
	args := []string{"-pix_fmt", "yuv420p", "-c:v", e.Encoder}
	switch e.Encoder {
	case "libx264":
		return append(args, "-preset", "veryfast", "-crf", "18")
	case "h264_videotoolbox":
		args = append(args, "-allow_sw", "0")
	}
	return append(args, "-b:v", "7M")
}

// limit diagnostic output even on corrupt input.
type diagnostics struct{ buf bytes.Buffer }

func (d *diagnostics) Write(p []byte) (int, error) {
	if n := min(1024-d.buf.Len(), len(p)); n > 0 {
		d.buf.Write(p[:n])
	}
	return len(p), nil
}
func (d *diagnostics) message(err error) error {
	if d.buf.Len() == 0 {
		return err
	}
	return fmt.Errorf("%w: %s", err, strings.TrimSpace(d.buf.String()))
}

type clip struct {
	frames *multipart.Reader
	cmd    *exec.Cmd
	stderr diagnostics
}

func decode(ctx context.Context, bin string, src source, scene Scene, fps int) (*clip, error) {
	format := "mov"
	if src.mime == "video/webm" {
		format = "matroska"
	}
	// Force the demuxer and prohibit network protocols and external data refs.
	args := []string{"-nostdin", "-v", "error", "-xerror", "-protocol_whitelist", "file", "-f", format,
		"-ss", strconv.FormatFloat(scene.Start, 'f', -1, 64), "-i", src.path,
		"-an", "-sn", "-dn", "-vf", "fps=" + strconv.Itoa(fps), "-frames:v", strconv.Itoa(scene.frames(fps)),
		"-c:v", "mjpeg", "-q:v", "2", "-f", "mpjpeg", "pipe:1"}
	v := &clip{cmd: exec.CommandContext(ctx, bin, args...)}
	v.cmd.Stderr = &v.stderr
	out, err := v.cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err = v.cmd.Start(); err != nil {
		return nil, err
	}
	v.frames = multipart.NewReader(out, "ffmpeg")
	return v, nil
}

func (v *clip) next() ([]byte, error) {
	part, err := v.frames.NextPart()
	if err != nil {
		return nil, fmt.Errorf("video ended early, check start and seconds: %w", err)
	}
	const limit = 20 << 20
	buf, err := io.ReadAll(io.LimitReader(part, limit+1))
	if len(buf) > limit {
		return nil, errors.New("video frame exceeds 20 MB")
	}
	return buf, err
}

// Output removes the private staging directory on close, after the media
// service has checked and copied the final MP4 into generated/.
type Output struct {
	*os.File
	dir string
}

func (o *Output) Close() error {
	err := o.File.Close()
	return errors.Join(err, os.RemoveAll(o.dir))
}

func (e Engine) Render(ctx context.Context, workspace string, p Project, progress func(int)) (*Output, error) {
	dir, err := os.MkdirTemp("", "crewbase-render-*")
	if err != nil {
		return nil, err
	}
	keep := false
	defer func() {
		if !keep {
			os.RemoveAll(dir)
		}
	}()
	sources, err := p.stage(workspace, dir)
	if err != nil {
		return nil, err
	}
	options := append(chromedp.DefaultExecAllocatorOptions[:], chromedp.ExecPath(e.Browser),
		chromedp.Flag("disable-extensions", true), chromedp.Flag("disable-sync", true),
		chromedp.Flag("host-resolver-rules", "MAP * ~NOTFOUND"), chromedp.Flag("disable-crash-reporter", true))
	alloc, release := chromedp.NewExecAllocator(ctx, options...)
	defer release()
	tab, closeTab := chromedp.NewContext(alloc)
	defer closeTab()
	w, h := p.Size()
	spec, _ := json.Marshal(p)
	if _, err := chromedp.Run(tab, chromedp.Evaluate[chromedp.Void](fmt.Sprintf("(%s)(%d,%d,%s)", canvas, w, h, spec))); err != nil {
		return nil, fmt.Errorf("start offline canvas: %w", err)
	}
	out := filepath.Join(dir, "movie.mp4")
	args := []string{"-nostdin", "-v", "error", "-f", "image2pipe", "-framerate", strconv.Itoa(p.FPS), "-vcodec", "mjpeg", "-i", "pipe:0",
		"-an", "-vf", "scale=out_color_matrix=bt709:out_range=tv", "-colorspace", "bt709", "-color_primaries", "bt709", "-color_trc", "bt709"}
	args = append(args, e.codec()...)
	cmd := exec.CommandContext(ctx, e.FFmpeg, append(args, "-movflags", "+faststart", out)...)
	var stderr diagnostics
	cmd.Stderr = &stderr
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	if err = cmd.Start(); err != nil {
		return nil, err
	}
	count, total := 0, p.Frames()
	for i, s := range p.Scenes {
		err = e.scene(tab, sources[s.Source], s, i, p.FPS, stdin, func() {
			count++
			if progress != nil {
				progress(99 * count / total)
			}
		})
		if err != nil {
			err = fmt.Errorf("scene %d: %w", i+1, err)
			break
		}
	}
	stdin.Close()
	if err != nil {
		_ = cmd.Process.Kill()
	}
	wait := cmd.Wait()
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if err != nil {
		return nil, stderr.message(err)
	}
	if wait != nil {
		return nil, fmt.Errorf("encode with %s: %w", e.Encoder, stderr.message(wait))
	}
	// A clean encoder exit is not sufficient for publishing a damaged or
	// truncated MP4. Decode all frames in a separate, bounded verification pass.
	verify := exec.CommandContext(ctx, e.FFmpeg, "-nostdin", "-v", "error", "-xerror", "-i", out, "-progress", "pipe:1", "-nostats", "-stats_period", "3600", "-f", "null", "-")
	stats, err := verify.Output()
	if err != nil {
		return nil, fmt.Errorf("check rendered MP4: %w", err)
	}
	if !strings.Contains("\n"+string(stats), "\nframe="+strconv.Itoa(total)+"\n") {
		return nil, fmt.Errorf("incomplete render, expected %d frames", total)
	}
	f, err := os.Open(out)
	if err != nil {
		return nil, err
	}
	keep = true
	return &Output{File: f, dir: dir}, nil
}

func (e Engine) scene(ctx context.Context, src source, s Scene, index, fps int, writer io.Writer, tick func()) (err error) {
	var v *clip
	var img []byte
	mime := src.mime
	if strings.HasPrefix(mime, "video/") {
		v, err = decode(ctx, e.FFmpeg, src, s, fps)
		if err != nil {
			return err
		}
		defer func() {
			if err != nil {
				_ = v.cmd.Process.Kill()
			}
			if wait := v.cmd.Wait(); wait != nil && err == nil {
				err = wait
			}
			if err != nil {
				err = v.stderr.message(err)
			}
		}()
		mime = "image/jpeg"
	} else if src.path != "" {
		if s.Start != 0 {
			return errors.New("start is for videos only")
		}
		img, err = os.ReadFile(src.path)
		if err != nil {
			return err
		}
	}
	for i := 0; i < s.frames(fps); i++ {
		if v != nil {
			img, err = v.next()
			if err != nil {
				return err
			}
		}
		data := ""
		if len(img) > 0 {
			data = "data:" + mime + ";base64," + base64.StdEncoding.EncodeToString(img)
			img = nil
		}

		// Only a fixed MIME and base64 payload cross into the page on each frame.
		expr := fmt.Sprintf("window.renderFrame(%d,%d,'%s')", index, i, data)
		jpeg, err := chromedp.Run(ctx, chromedp.Evaluate[string](expr, chromedp.EvalAwaitPromise))
		if err != nil {
			return err
		}
		raw, err := base64.StdEncoding.DecodeString(jpeg)
		if err != nil {
			return err
		}
		if _, err = writer.Write(raw); err != nil {
			return err
		}
		tick()
	}
	return nil
}

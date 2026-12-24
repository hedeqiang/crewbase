package comfy

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"mime/multipart"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/coder/websocket"

	"github.com/hedeqiang/crewbase/core/llm"
)

type Adapter struct {
	id, endpoint string
	client       *http.Client
	poll         time.Duration
}

var _ llm.Adapter = (*Adapter)(nil)
var _ llm.VideoGenerator = (*Adapter)(nil)

var transport = &http.Transport{
	Proxy:                 nil,
	DialContext:           (&net.Dialer{Timeout: 3 * time.Second}).DialContext,
	ResponseHeaderTimeout: 30 * time.Second, IdleConnTimeout: 30 * time.Second,
}

// No redirects, DNS, proxy environment or user-controlled URL in a
// generation request. This adapter is eligible for local-only agents.
func New(id, base string) (*Adapter, error) {
	u, err := url.Parse(strings.TrimSuffix(base, "/"))
	if err != nil || u.Scheme != "http" || !net.ParseIP(u.Hostname()).IsLoopback() || u.Port() == "" || u.Path != "" || u.RawQuery != "" || u.Fragment != "" || u.User != nil {
		return nil, errors.New("ComfyUI needs a loopback URL such as http://127.0.0.1:8188")
	}
	return &Adapter{id: id, endpoint: u.String(), poll: time.Second, client: &http.Client{Transport: transport, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}, nil
}

func (a *Adapter) ID() string      { return a.id }
func (a *Adapter) Kind() string    { return "local" }
func (a *Adapter) BaseURL() string { return a.endpoint }
func (a *Adapter) Stream(context.Context, llm.Request, func(llm.Chunk) error) (llm.Response, error) {
	return llm.Response{}, errors.New("ComfyUI is a video provider, not a chat model")
}
func (a *Adapter) Models(ctx context.Context) ([]llm.ModelInfo, error) {
	return []llm.ModelInfo{{ID: Model, Provider: a.id, Name: "LTX-Video 2B Distilled", Enabled: true, Kind: llm.KindVideo, SizeBytes: 6340744492 + 9787841024}}, nil
}

func (a *Adapter) request(ctx context.Context, path, contentType string, body io.Reader) (*http.Response, error) {
	method := "GET"
	if body != nil {
		method = "POST"
	}
	req, err := http.NewRequestWithContext(ctx, method, a.endpoint+path, body)
	if err != nil {
		return nil, err
	}
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	res, err := a.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("local ComfyUI: %w", err)
	}
	if res.StatusCode != http.StatusOK {
		res.Body.Close()
		return nil, fmt.Errorf("local ComfyUI %s returned HTTP %d; check version, model files and local logs", path, res.StatusCode)
	}
	return res, nil
}
func (a *Adapter) json(ctx context.Context, path string, in, out any) error {
	var body io.Reader
	if in != nil {
		data, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = bytes.NewReader(data)
	}
	resp, err := a.request(ctx, path, "application/json", body)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	return json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(out)
}

// Probe checks both model lists. A generic web server or an empty ComfyUI
// install must not become the fallback video model.
func (a *Adapter) Probe(ctx context.Context) error {
	for _, file := range []struct{ folder, name string }{{"checkpoints", Checkpoint}, {"text_encoders", TextEncoder}} {
		var list []string
		if err := a.json(ctx, "/api/models/"+file.folder, nil, &list); err != nil {
			return err
		}
		if !slices.Contains(list, file.name) {
			return fmt.Errorf("ComfyUI needs models/%s/%s", file.folder, file.name)
		}
	}
	return nil
}

func (a *Adapter) upload(ctx context.Context, img *llm.InputImage, seed uint32) (string, error) {
	ext := map[string]string{"image/png": ".png", "image/jpeg": ".jpg", "image/webp": ".webp"}[img.Mime]
	if ext == "" || len(img.Data) > 20<<20 {
		return "", errors.New("expected a PNG, JPEG or WebP up to 20 MiB")
	}
	var buf bytes.Buffer
	w := multipart.NewWriter(&buf)
	name := fmt.Sprintf("crewbase_%08x%s", seed, ext)
	part, err := w.CreateFormFile("image", name)
	if err != nil {
		return "", err
	}
	if _, err = part.Write(img.Data); err != nil {
		return "", err
	}
	if err = w.Close(); err != nil {
		return "", err
	}
	res, err := a.request(ctx, "/api/upload/image", w.FormDataContentType(), &buf)
	if err != nil {
		return "", err
	}
	defer res.Body.Close()
	var result struct{ Name, Subfolder, Type string }
	if err = json.NewDecoder(io.LimitReader(res.Body, 4096)).Decode(&result); err != nil {
		return "", err
	}
	if result.Name != name || result.Subfolder != "" || result.Type != "input" {
		return "", errors.New("ComfyUI returned an unexpected input name")
	}
	return name, nil
}

var jobID = regexp.MustCompile(`^[A-Za-z0-9_-]{1,128}$`)

type history struct {
	Status struct {
		State     string `json:"status_str"`
		Completed bool   `json:"completed"`
	}
	Outputs map[string]struct {
		Images []struct{ Filename, Subfolder, Type string }
	}
}

func (a *Adapter) GenerateVideo(ctx context.Context, req llm.VideoRequest, progress func(llm.VideoProgress)) (llm.Video, error) {
	seed := rand.Uint32()
	g, err := graph(req, "", seed)
	if err != nil {
		return llm.Video{}, err
	}
	if err = a.Probe(ctx); err != nil {
		return llm.Video{}, err
	}
	if req.Image != nil {
		name, err := a.upload(ctx, req.Image, seed)
		if err != nil {
			return llm.Video{}, err
		}
		g, err = graph(req, name, seed)
		if err != nil {
			return llm.Video{}, err
		}
	}
	var job struct {
		ID string `json:"prompt_id"`
	}
	clientID := fmt.Sprintf("crewbase_%016x", rand.Uint64())
	if err = a.json(ctx, "/api/prompt", inputs{"prompt": g, "client_id": clientID}, &job); err != nil {
		return llm.Video{}, err
	}
	if !jobID.MatchString(job.ID) {
		return llm.Video{}, errors.New("invalid ComfyUI job ID")
	}
	// Cancel only this queued/running prompt, even if the caller stopped
	// during a history request. Other clients can be sharing this server.
	pending := true
	defer func() {
		if !pending {
			return
		}
		stop, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = a.json(stop, "/api/jobs/"+job.ID+"/cancel", inputs{}, new(any))
	}()
	var steps chan int
	if progress != nil {
		progress(llm.VideoProgress{Status: "queued", JobID: job.ID, Percent: -1})
		steps = make(chan int, 8)
		watch, stop := context.WithCancel(ctx)
		done := make(chan struct{})
		go func() { defer close(done); a.watch(watch, clientID, job.ID, steps) }()
		defer func() { stop(); <-done }()
	}
	timer := time.NewTicker(a.poll)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return llm.Video{}, ctx.Err()
		case percent := <-steps:
			progress(llm.VideoProgress{Status: "sampling", JobID: job.ID, Percent: percent})
			continue
		case <-timer.C:
		}
		var jobs map[string]history
		if err = a.json(ctx, "/api/history/"+job.ID, nil, &jobs); err != nil {
			return llm.Video{}, err
		}
		h, ok := jobs[job.ID]
		if !ok {
			continue
		}
		pending = false
		if h.Status.State == "error" || !h.Status.Completed {
			return llm.Video{}, errors.New("local inference failed or was interrupted; check ComfyUI logs and available memory")
		}
		files := h.Outputs[saveNode].Images
		if len(files) != 1 || files[0].Type != "output" || files[0].Subfolder != "" || !strings.HasSuffix(files[0].Filename, ".mp4") ||
			!strings.HasPrefix(files[0].Filename, fmt.Sprintf("crewbase_%08x_", seed)) || strings.ContainsAny(files[0].Filename, "/\\") {
			return llm.Video{}, errors.New("no matching local MP4 for this job")
		}
		res, err := a.request(ctx, "/api/view?type=output&filename="+url.QueryEscape(files[0].Filename), "", nil)
		if err != nil {
			return llm.Video{}, err
		}
		return llm.Video{Body: res.Body, Size: res.ContentLength, Mime: "video/mp4"}, nil
	}
}

// /history is authoritative. Losing the optional live channel must not
// interrupt a render. Ignore previews, other jobs and VAE tiling progress.
func (a *Adapter) watch(ctx context.Context, clientID, job string, steps chan<- int) {
	dial, cancel := context.WithTimeout(ctx, 3*time.Second)
	ws, _, err := websocket.Dial(dial, a.endpoint+"/ws?clientId="+clientID, &websocket.DialOptions{HTTPClient: a.client})
	cancel()
	if err != nil {
		return
	}
	defer ws.CloseNow()
	for {
		typ, b, err := ws.Read(ctx)
		if err != nil {
			return
		}
		if typ != websocket.MessageText {
			continue
		}
		var msg struct {
			Type string
			Data struct {
				Job        string `json:"prompt_id"`
				Node       string
				Value, Max int
			}
		}
		if json.Unmarshal(b, &msg) != nil || msg.Type != "progress" || msg.Data.Job != job || msg.Data.Node != "sample" {
			continue
		}
		n, total := msg.Data.Value, msg.Data.Max
		if total <= 0 || total > 1000 || n < 1 || n > total {
			continue
		}
		select {
		case steps <- n * 100 / total:
		case <-ctx.Done():
			return
		}
	}
}

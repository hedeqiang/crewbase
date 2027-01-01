package openai

// Image and video generation in OpenAI's shapes (checked against
// developers.openai.com/api/reference, 2026-11):
//
//	POST /images/generations  JSON {model, prompt, n, size, quality}
//	POST /images/edits        multipart: model, prompt, n, size, quality, image[] (≤ 16)
//	                          → {data: [{b64_json | url, revised_prompt}], usage}
//	POST /videos              JSON {model, prompt, seconds, size} (multipart with
//	                          input_reference when a first frame is given)
//	GET  /videos/{id}         → {id, status: queued|in_progress|completed|failed, progress, error}
//	GET  /videos/{id}/content → the MP4
//
// GPT image models always answer base64; other models behind
// OpenAI-compatible gateways may answer a URL, which is fetched (http/https
// only, size-capped). OpenAI shut its own Videos API (Sora) down on
// 2026-09-24; the same shape is what gateways such as magpie serve for
// their video models, so it stays here for them.

import (
	"bytes"
	"context"
	"encoding/base64"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"net/url"
	"strconv"
	"strings"
	"time"

	sdk "github.com/openai/openai-go/v4"
	"github.com/openai/openai-go/v4/option"
	"github.com/openai/openai-go/v4/packages/param"

	"github.com/hedeqiang/crewbase/core/llm"
	"github.com/hedeqiang/crewbase/providers/llm/internal/common"
)

// Media limits.
const (
	MaxImageBytes = 40 << 20 // one decoded image
)

var (
	_ llm.ImageGenerator = (*Adapter)(nil)
	_ llm.VideoGenerator = (*Adapter)(nil)
)

// SetPollInterval changes how often video jobs are polled (tests).
func (a *Adapter) SetPollInterval(d time.Duration) { a.pollEvery = d }

// sizeFor maps an aspect ratio to a size every GPT image model takes.
func sizeFor(aspect string) string {
	w, h, ok := ratio(aspect)
	switch {
	case !ok:
		return ""
	case w > h:
		return "1536x1024"
	case w < h:
		return "1024x1536"
	}
	return "1024x1024"
}

func ratio(aspect string) (int, int, bool) {
	a, b, ok := strings.Cut(aspect, ":")
	if !ok {
		return 0, 0, false
	}
	w, err1 := strconv.Atoi(strings.TrimSpace(a))
	h, err2 := strconv.Atoi(strings.TrimSpace(b))
	if err1 != nil || err2 != nil || w <= 0 || h <= 0 {
		return 0, 0, false
	}
	return w, h, true
}

func cleanFileName(name string) string {
	name = strings.NewReplacer(`"`, "", "\\", "", "\r", "", "\n", "").Replace(name)
	if name == "" {
		return "image.png"
	}
	return name
}

// GenerateImages implements llm.ImageGenerator (generations, or edits
// when req.Inputs are given) via the official OpenAI SDK.
func (a *Adapter) GenerateImages(ctx context.Context, req llm.ImageRequest) (llm.ImageResult, error) {
	opts, key, err := a.options(ctx)
	if err != nil {
		return llm.ImageResult{}, err
	}
	size := req.Size
	if size == "" {
		size = sizeFor(req.Aspect)
	}
	n := req.N
	if n <= 0 {
		n = 1
	}
	svc := sdk.NewImageService(opts...)
	var out *sdk.ImagesResponse
	if len(req.Inputs) == 0 {
		params := sdk.ImageGenerateParams{
			Model:  sdk.ImageModel(req.Model),
			Prompt: req.Prompt,
			N:      param.NewOpt(int64(n)),
		}
		if size != "" {
			params.Size = sdk.ImageGenerateParamsSize(size)
		}
		if req.Quality != "" {
			params.Quality = sdk.ImageGenerateParamsQuality(req.Quality)
		}
		out, err = svc.Generate(ctx, params)
	} else {
		files := make([]io.Reader, len(req.Inputs))
		for i, in := range req.Inputs {
			files[i] = sdk.File(bytes.NewReader(in.Data), cleanFileName(in.Name), in.Mime)
		}
		params := sdk.ImageEditParams{
			Model:  sdk.ImageModel(req.Model),
			Prompt: req.Prompt,
			N:      param.NewOpt(int64(n)),
			Image:  sdk.ImageEditParamsImageUnion{OfFileArray: files},
		}
		if size != "" {
			params.Size = sdk.ImageEditParamsSize(size)
		}
		if req.Quality != "" {
			params.Quality = sdk.ImageEditParamsQuality(req.Quality)
		}
		out, err = svc.Edit(ctx, params)
	}
	if err != nil {
		return llm.ImageResult{}, a.classifyErr(ctx, err, key)
	}
	var res llm.ImageResult
	if out.JSON.Usage.Valid() {
		res.Usage = llm.Usage{InputTokens: int(out.Usage.InputTokens), OutputTokens: int(out.Usage.OutputTokens)}
	}
	for _, d := range out.Data {
		var data []byte
		switch {
		case d.B64JSON != "":
			b, err := base64.StdEncoding.DecodeString(d.B64JSON)
			if err != nil {
				return res, &llm.Error{Kind: llm.ErrUnavailable, Provider: a.id, Message: "the image is not valid base64"}
			}
			data = b
		case d.URL != "":
			b, err := a.fetchURL(ctx, d.URL, MaxImageBytes)
			if err != nil {
				return res, err
			}
			data = b
		default:
			continue
		}
		if len(data) > MaxImageBytes {
			return res, &llm.Error{Kind: llm.ErrBadRequest, Provider: a.id, Message: "the image is too large"}
		}
		res.Images = append(res.Images, llm.Image{Mime: http.DetectContentType(data), Data: data, RevisedPrompt: d.RevisedPrompt})
	}
	if len(res.Images) == 0 {
		return res, &llm.Error{Kind: llm.ErrUnavailable, Provider: a.id, Message: "the provider returned no image"}
	}
	return res, nil
}

func filePart(mw *multipart.Writer, field string, in llm.InputImage) error {
	h := make(textproto.MIMEHeader)
	h.Set("Content-Disposition", fmt.Sprintf(`form-data; name="%s"; filename="%s"`, field, cleanFileName(in.Name)))
	h.Set("Content-Type", in.Mime)
	w, err := mw.CreatePart(h)
	if err != nil {
		return err
	}
	_, err = w.Write(in.Data)
	return err
}

// fetchURL downloads a result a provider answered by link (no key sent:
// such links are pre-signed).
func (a *Adapter) fetchURL(ctx context.Context, raw string, limit int64) ([]byte, error) {
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
		return nil, &llm.Error{Kind: llm.ErrUnavailable, Provider: a.id, Message: "the provider returned an unusable link"}
	}
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	resp, err := a.httpClient.Do(req)
	if err != nil {
		return nil, common.TransportError(ctx, a.id, err, "")
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		return nil, &llm.Error{Kind: llm.ErrUnavailable, Provider: a.id, Message: "downloading the result failed: " + resp.Status}
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return nil, common.StreamReadError(ctx, a.id, err)
	}
	if int64(len(b)) > limit {
		return nil, &llm.Error{Kind: llm.ErrBadRequest, Provider: a.id, Message: "the result is too large"}
	}
	return b, nil
}

// videoSize maps aspect + resolution to OpenAI's WIDTHxHEIGHT.
func videoSize(req llm.VideoRequest) string {
	if req.Size != "" {
		return req.Size
	}
	if req.Aspect == "" && req.Resolution == "" {
		return ""
	}
	long, short := 1280, 720
	if strings.HasPrefix(req.Resolution, "1080") {
		long, short = 1920, 1080
	}
	if req.Aspect == "9:16" {
		return fmt.Sprintf("%dx%d", short, long)
	}
	return fmt.Sprintf("%dx%d", long, short)
}

type videoJob struct {
	ID       string `json:"id"`
	Status   string `json:"status"`
	Progress int    `json:"progress"`
	Error    *struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

// GenerateVideo implements llm.VideoGenerator: create, poll, download via the
// SDK request pipeline (for OpenAI-compatible gateways such as magpie).
func (a *Adapter) GenerateVideo(ctx context.Context, req llm.VideoRequest, progress func(llm.VideoProgress)) (llm.Video, error) {
	opts, key, err := a.options(ctx)
	if err != nil {
		return llm.Video{}, err
	}
	cl := sdk.Client{Options: opts}
	var job videoJob
	size := videoSize(req)
	if req.Image == nil {
		body := map[string]any{"model": req.Model, "prompt": req.Prompt}
		if req.Seconds > 0 {
			body["seconds"] = strconv.Itoa(req.Seconds)
		}
		if size != "" {
			body["size"] = size
		}
		if err := cl.Post(ctx, "videos", body, &job); err != nil {
			return llm.Video{}, a.classifyErr(ctx, err, key)
		}
	} else {
		var buf bytes.Buffer
		mw := multipart.NewWriter(&buf)
		_ = mw.WriteField("model", req.Model)
		_ = mw.WriteField("prompt", req.Prompt)
		if req.Seconds > 0 {
			_ = mw.WriteField("seconds", strconv.Itoa(req.Seconds))
		}
		if size != "" {
			_ = mw.WriteField("size", size)
		}
		if err := filePart(mw, "input_reference", *req.Image); err != nil {
			return llm.Video{}, err
		}
		_ = mw.Close()
		if err := cl.Post(ctx, "videos", nil, &job, option.WithRequestBody(mw.FormDataContentType(), &buf)); err != nil {
			return llm.Video{}, a.classifyErr(ctx, err, key)
		}
	}
	if job.ID == "" || strings.ContainsAny(job.ID, "/?#") {
		return llm.Video{}, &llm.Error{Kind: llm.ErrUnavailable, Provider: a.id, Message: "the provider returned no usable video id"}
	}
	every := a.pollEvery
	if every <= 0 {
		every = 10 * time.Second
	}
	for {
		if progress != nil {
			progress(llm.VideoProgress{Status: job.Status, Percent: job.Progress, JobID: job.ID})
		}
		switch job.Status {
		case "completed":
			var resp *http.Response
			if err := cl.Get(ctx, "videos/"+url.PathEscape(job.ID)+"/content", nil, &resp, option.WithHeader("Accept", "application/binary")); err != nil {
				return llm.Video{}, a.classifyErr(ctx, err, key)
			}
			mime := resp.Header.Get("Content-Type")
			if mime == "" || !strings.HasPrefix(mime, "video/") {
				mime = "video/mp4"
			}
			return llm.Video{Mime: mime, Body: resp.Body, Size: resp.ContentLength}, nil
		case "failed", "cancelled", "expired":
			msg := "the video job " + job.Status
			if job.Error != nil && job.Error.Message != "" {
				msg += ": " + job.Error.Message
			}
			return llm.Video{}, &llm.Error{Kind: llm.ErrBadRequest, Provider: a.id, Message: msg}
		}
		select {
		case <-ctx.Done():
			return llm.Video{}, ctx.Err()
		case <-time.After(every):
		}
		id, prevProgress := job.ID, job.Progress
		job = videoJob{}
		if err := cl.Get(ctx, "videos/"+url.PathEscape(id), nil, &job); err != nil {
			cerr := a.classifyErr(ctx, err, key)
			if llm.KindOf(cerr) == llm.ErrRateLimited || llm.KindOf(cerr) == llm.ErrUnavailable {
				job = videoJob{ID: id, Status: "in_progress", Progress: prevProgress}
				continue // a blip while polling: keep waiting
			}
			return llm.Video{}, cerr
		}
		if job.ID == "" {
			job.ID = id
		}
	}
}

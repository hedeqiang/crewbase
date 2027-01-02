package gemini

// Image and video generation through the Gemini Interactions API, the
// path Google documents for its image (Nano Banana) and video (Gemini
// Omni) models (aistudio.google.com/docs/image-generation, /docs/omni,
// checked 2026-11):
//
//	POST {base}/v1beta/interactions   x-goog-api-key, Api-Revision: 2026-05-20
//	{"model": "...", "input": [{"type":"text","text":...},
//	                           {"type":"image","mime_type":...,"data":<base64>}],
//	 "response_format": {"type":"image","aspect_ratio":"16:9","image_size":"1K"}
//	                 or {"type":"video","aspect_ratio":"16:9","resolution":"720p",
//	                     "duration":"8s","delivery":"uri"},
//	 "store": false}
//	→ {"status":"completed","steps":[{"type":"model_output","content":[
//	     {"type":"image"|"video","mime_type":...,"data":<base64>} | {"uri":...}]}]}
//
// Generation is synchronous (no job to poll). Videos larger than ~4 MB
// (1080p / 4k) are asked for by URI: the file is polled until ACTIVE
// (GET /v1beta/files/{id}) and then downloaded with the same key — only
// from the API's own host. Imagen (:predict) and the Veo 3.1 preview
// models (:predictLongRunning) are shut down on the Gemini API, so they are
// not implemented.

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"google.golang.org/genai"
	"google.golang.org/genai/interactions"
	"google.golang.org/genai/interactions/models/apierrors"
	imodel "google.golang.org/genai/interactions/models/interactions"
	"google.golang.org/genai/interactions/models/operations"
	"google.golang.org/genai/interactions/retry"

	"github.com/hedeqiang/crewbase/core/llm"
	"github.com/hedeqiang/crewbase/providers/llm/internal/common"
)

// APIRevision is the Interactions API revision the requests are written for.
const APIRevision = "2026-05-20"

const (
	defaultAPIBase = "https://generativelanguage.googleapis.com/"
	maxImageBytes  = 40 << 20
	maxImagesPerGo = 4
)

var (
	_ llm.ImageGenerator = (*Adapter)(nil)
	_ llm.VideoGenerator = (*Adapter)(nil)

	imageSizeRe = regexp.MustCompile(`^(512px|1K|2K|4K)$`)
	fileNameRe  = regexp.MustCompile(`/(?:v1|v1beta|v1alpha)/(files/[A-Za-z0-9_-]+)`)
)

func (a *Adapter) apiBase() string {
	if a.baseURL != "" {
		return a.baseURL
	}
	return defaultAPIBase
}

func (a *Adapter) version() string {
	if a.apiVersion != "" {
		return a.apiVersion
	}
	return "v1beta"
}

func (a *Adapter) classifyInteractionErr(ctx context.Context, err error, key string) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	var ce *apierrors.CreateInteractionClientError
	if errors.As(err, &ce) {
		code := 400
		var hdr http.Header
		if ce.HTTPMeta.Response != nil {
			code = ce.HTTPMeta.Response.StatusCode
			hdr = ce.HTTPMeta.Response.Header
		}
		return common.Classify(a.id, code, hdr, deref(ce.Error_.Message), deref(ce.Error_.Code), key)
	}
	var se *apierrors.CreateInteractionServerError
	if errors.As(err, &se) {
		code := 500
		var hdr http.Header
		if se.HTTPMeta.Response != nil {
			code = se.HTTPMeta.Response.StatusCode
			hdr = se.HTTPMeta.Response.Header
		}
		return common.Classify(a.id, code, hdr, deref(se.Error_.Message), deref(se.Error_.Code), key)
	}
	var ae *apierrors.APIError
	if errors.As(err, &ae) {
		var hdr http.Header
		if ae.RawResponse != nil {
			hdr = ae.RawResponse.Header
		}
		return common.Classify(a.id, ae.StatusCode, hdr, ae.Message, "", key)
	}
	return a.classifyErr(ctx, err, key)
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

func (a *Adapter) createInteraction(ctx context.Context, req imodel.CreateModelInteraction) (*imodel.Interaction, error) {
	cl, key, err := a.client(ctx)
	if err != nil {
		return nil, err
	}
	resp, err := cl.Interactions.Create(ctx, operations.CreateInteractionRequest{
		APIVersion: interactions.String(a.version()),
		Body:       operations.NewCreateInteractionRequestBody(req),
	}, operations.WithRetries(retry.Config{Strategy: "none"}))
	if err != nil {
		return nil, a.classifyInteractionErr(ctx, err, key)
	}
	it := resp.GetInteraction()
	if it == nil {
		return nil, &llm.Error{Kind: llm.ErrUnavailable, Provider: a.id, Message: "unexpected response"}
	}
	if it.Status != "" && it.Status != imodel.InteractionStatusCompleted {
		return it, &llm.Error{Kind: llm.ErrBadRequest, Provider: a.id, Message: "the generation ended " + string(it.Status)}
	}
	return it, nil
}

func imageInputContent(in llm.InputImage) imodel.Content {
	data := base64.StdEncoding.EncodeToString(in.Data)
	mt := imodel.ImageContentMimeType(in.Mime)
	return imodel.NewContent(imodel.ImageContent{MimeType: &mt, Data: &data})
}

func outputImages(it *imodel.Interaction) []*imodel.ImageContent {
	var out []*imodel.ImageContent
	for _, s := range it.Steps {
		if s.ModelOutputStep == nil {
			continue
		}
		for _, c := range s.ModelOutputStep.Content {
			if c.ImageContent != nil {
				out = append(out, c.ImageContent)
			}
		}
	}
	if len(out) == 0 && it.OutputImage != nil {
		out = append(out, it.OutputImage)
	}
	return out
}

func outputVideos(it *imodel.Interaction) []*imodel.VideoContent {
	var out []*imodel.VideoContent
	for _, s := range it.Steps {
		if s.ModelOutputStep == nil {
			continue
		}
		for _, c := range s.ModelOutputStep.Content {
			if c.VideoContent != nil {
				out = append(out, c.VideoContent)
			}
		}
	}
	if len(out) == 0 && it.OutputVideo != nil {
		out = append(out, it.OutputVideo)
	}
	return out
}

// aspectOf turns "1536x1024" into "3:2" when it is a common ratio.
func aspectOf(size string) string {
	w, h := 0, 0
	if _, err := fmt.Sscanf(size, "%dx%d", &w, &h); err != nil || w <= 0 || h <= 0 {
		return ""
	}
	g := gcd(w, h)
	r := fmt.Sprintf("%d:%d", w/g, h/g)
	switch r {
	case "1:1", "2:3", "3:2", "3:4", "4:3", "4:5", "5:4", "9:16", "16:9", "21:9":
		return r
	}
	return ""
}

func gcd(a, b int) int {
	for b != 0 {
		a, b = b, a%b
	}
	return a
}

// GenerateImages implements llm.ImageGenerator via google.golang.org/genai
// Interactions. Gemini answers one image per call, so N > 1 makes N calls (at most 4).
func (a *Adapter) GenerateImages(ctx context.Context, req llm.ImageRequest) (llm.ImageResult, error) {
	contents := make([]imodel.Content, 0, 1+len(req.Inputs))
	contents = append(contents, imodel.NewContent(imodel.TextContent{Text: req.Prompt}))
	for _, in := range req.Inputs {
		contents = append(contents, imageInputContent(in))
	}
	in := imodel.NewInteractionsInput(contents)
	body := imodel.CreateModelInteraction{
		Model: imodel.Model(req.Model),
		Input: &in,
		Store: interactions.Bool(false),
	}
	var imgRF imodel.ImageResponseFormat
	hasRF := false
	aspect := req.Aspect
	if aspect == "" {
		aspect = aspectOf(req.Size)
	}
	if aspect != "" {
		ar := imodel.ImageResponseFormatAspectRatio(aspect)
		imgRF.AspectRatio = &ar
		hasRF = true
	}
	if imageSizeRe.MatchString(req.Size) {
		sz := imodel.ImageResponseFormatImageSize(req.Size)
		imgRF.ImageSize = &sz
		hasRF = true
	}
	if hasRF {
		rf := imodel.NewCreateModelInteractionResponseFormat(imodel.NewResponseFormat(imgRF))
		body.ResponseFormat = &rf
	}
	n := min(max(req.N, 1), maxImagesPerGo)
	var res llm.ImageResult
	for range n {
		it, err := a.createInteraction(ctx, body)
		if err != nil {
			if len(res.Images) > 0 {
				return res, nil // keep what was already paid for
			}
			return res, err
		}
		for _, c := range outputImages(it) {
			data, err := base64.StdEncoding.DecodeString(deref(c.Data))
			if err != nil || len(data) == 0 || len(data) > maxImageBytes {
				continue
			}
			res.Images = append(res.Images, llm.Image{Mime: http.DetectContentType(data), Data: data})
		}
	}
	if len(res.Images) == 0 {
		return res, &llm.Error{Kind: llm.ErrUnavailable, Provider: a.id, Message: "the model returned no image (it may have declined the prompt)"}
	}
	return res, nil
}

// GenerateVideo implements llm.VideoGenerator via google.golang.org/genai Interactions.
func (a *Adapter) GenerateVideo(ctx context.Context, req llm.VideoRequest, progress func(llm.VideoProgress)) (llm.Video, error) {
	var in imodel.InteractionsInput
	if req.Image != nil {
		in = imodel.NewInteractionsInput([]imodel.Content{
			imodel.NewContent(imodel.TextContent{Text: req.Prompt}),
			imageInputContent(*req.Image),
		})
	} else {
		in = imodel.NewInteractionsInput(req.Prompt)
	}
	var vidRF imodel.VideoResponseFormat
	if req.Aspect != "" {
		ar := imodel.VideoResponseFormatAspectRatio(req.Aspect)
		vidRF.AspectRatio = &ar
	}
	if req.Resolution != "" {
		res := imodel.Resolution(req.Resolution)
		vidRF.Resolution = &res
	}
	if req.Seconds > 0 {
		dur := fmt.Sprintf("%ds", req.Seconds)
		vidRF.Duration = &dur
	}
	// Large results must come by URI (inline answers are limited).
	if req.Resolution == "1080p" || req.Resolution == "4k" {
		del := imodel.VideoResponseFormatDeliveryURI
		vidRF.Delivery = &del
	}
	rf := imodel.NewCreateModelInteractionResponseFormat(imodel.NewResponseFormat(vidRF))
	if progress != nil {
		progress(llm.VideoProgress{Status: "in_progress", Percent: -1})
	}
	it, err := a.createInteraction(ctx, imodel.CreateModelInteraction{
		Model:          imodel.Model(req.Model),
		Input:          &in,
		ResponseFormat: &rf,
		Store:          interactions.Bool(false),
		Background:     interactions.Bool(false),
	})
	if err != nil {
		return llm.Video{}, err
	}
	vs := outputVideos(it)
	if len(vs) == 0 {
		return llm.Video{}, &llm.Error{Kind: llm.ErrUnavailable, Provider: a.id, Message: "the model returned no video (it may have declined the prompt)"}
	}
	v := vs[0]
	mime := ""
	if v.MimeType != nil {
		mime = string(*v.MimeType)
	}
	if !strings.HasPrefix(mime, "video/") {
		mime = "video/mp4"
	}
	if dataB64 := deref(v.Data); dataB64 != "" {
		data, err := base64.StdEncoding.DecodeString(dataB64)
		if err != nil {
			return llm.Video{}, &llm.Error{Kind: llm.ErrUnavailable, Provider: a.id, Message: "the video is not valid base64"}
		}
		return llm.Video{Mime: mime, Body: io.NopCloser(bytes.NewReader(data)), Size: int64(len(data))}, nil
	}
	return a.downloadFile(ctx, deref(v.URI), mime, progress)
}

// downloadFile waits for a URI-delivered file to be ACTIVE via Files.Get and
// streams it directly after enforcing same-origin validation (preventing SSRF
// and API key leakage to non-API hosts).
func (a *Adapter) downloadFile(ctx context.Context, uri, mime string, progress func(llm.VideoProgress)) (llm.Video, error) {
	u, err := url.Parse(uri)
	base, _ := url.Parse(a.apiBase())
	if err != nil || base == nil || u.Host != base.Host || u.Scheme != base.Scheme {
		// never send the key to another host
		return llm.Video{}, &llm.Error{Kind: llm.ErrUnavailable, Provider: a.id, Message: "the video link is not on the API host"}
	}
	m := fileNameRe.FindStringSubmatch(u.Path)
	if m == nil {
		return llm.Video{}, &llm.Error{Kind: llm.ErrUnavailable, Provider: a.id, Message: "unexpected video link"}
	}
	cl, key, err := a.client(ctx)
	if err != nil {
		return llm.Video{}, err
	}
	every := a.pollEvery
	if every <= 0 {
		every = 5 * time.Second
	}
	getCfg := &genai.GetFileConfig{HTTPOptions: &genai.HTTPOptions{APIVersion: a.version()}}
	for {
		f, err := cl.Files.Get(ctx, m[1], getCfg)
		if err != nil {
			return llm.Video{}, a.classifyErr(ctx, err, key)
		}
		switch f.State {
		case genai.FileStateActive:
			return a.streamAPIFile(ctx, u.String(), mime, key)
		case genai.FileStateFailed:
			return llm.Video{}, &llm.Error{Kind: llm.ErrUnavailable, Provider: a.id, Message: "the video file failed to process"}
		}
		if progress != nil {
			progress(llm.VideoProgress{Status: "processing", Percent: -1})
		}
		select {
		case <-ctx.Done():
			return llm.Video{}, ctx.Err()
		case <-time.After(every):
		}
	}
}

// streamAPIFile opens a streaming GET to a verified same-origin file download
// URI so large videos are not buffered wholly in RAM (genai.Files.Download
// reads the entire response into []byte).
func (a *Adapter) streamAPIFile(ctx context.Context, addr, mime, key string) (llm.Video, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, addr, nil)
	if err != nil {
		return llm.Video{}, &llm.Error{Kind: llm.ErrBadRequest, Provider: a.id, Message: "bad request url"}
	}
	req.Header.Set("x-goog-api-key", key)
	req.Header.Set("Api-Revision", APIRevision)
	for k, v := range a.headers {
		req.Header.Set(k, v)
	}
	resp, err := a.httpClient.Do(req)
	if err != nil {
		return llm.Video{}, common.TransportError(ctx, a.id, err, key)
	}
	if resp.StatusCode/100 != 2 {
		defer resp.Body.Close()
		return llm.Video{}, common.HTTPError(a.id, resp, key)
	}
	return llm.Video{Mime: mime, Body: resp.Body, Size: resp.ContentLength}, nil
}

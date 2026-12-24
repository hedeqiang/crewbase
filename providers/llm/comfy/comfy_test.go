package comfy

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/hedeqiang/crewbase/core/llm"
)

func TestLoopbackOnly(t *testing.T) {
	for _, base := range []string{"https://127.0.0.1:8188", "http://video.test:8188", "http://192.0.2.1:8080", "http://localhost:8188", "http://user@127.0.0.1:8188", "http://127.0.0.1:8188/elsewhere"} {
		if _, err := New("x", base); err == nil {
			t.Errorf("accepted %s", base)
		}
	}
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/redirected" {
			t.Error("followed redirect")
		}
		http.Redirect(w, r, "/redirected", http.StatusFound)
	}))
	defer s.Close()
	a, _ := New("x", s.URL)
	if err := a.Probe(context.Background()); err == nil {
		t.Error("accepted redirect")
	}
}

func TestGraph(t *testing.T) {
	req := llm.VideoRequest{Model: Model, Prompt: "seagull", Seconds: 4, Resolution: "720p", Aspect: "9:16"}
	g, err := graph(req, "first.png", 5)
	if err != nil {
		t.Fatal(err)
	}
	l := g["latent"]
	if g["resize"].Inputs["crop"] != "disabled" || g["align"].Inputs["width"] != 736 || g["frame"].Inputs["width"] != 720 {
		t.Fatal("first frame should be cropped only once")
	}
	if l.Type != "LTXVImgToVideo" || l.Inputs["width"] != 736 || l.Inputs["height"] != 1280 || l.Inputs["length"] != 97 || g["trim"].Inputs["length"] != 96 || g["resize"].Inputs["width"] != 720 || g["decode"].Type != "VAEDecodeTiled" {
		t.Fatalf("bad portrait graph: %+v", g)
	}
	req.Seconds = 5
	if _, err := graph(req, "", 5); err == nil {
		t.Error("unbounded high-res request")
	}
	req.Resolution = "360p"
	req.Seconds = 0
	g, err = graph(req, "", 5)
	if err != nil || g["latent"].Type != "EmptyLTXVLatentVideo" || g["trim"].Inputs["length"] != 72 {
		t.Fatal("bad text-to-video defaults")
	}
}

func withModels(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/models/checkpoints":
			_ = json.NewEncoder(w).Encode([]string{Checkpoint})
		case "/api/models/text_encoders":
			_ = json.NewEncoder(w).Encode([]string{TextEncoder})
		default:
			next(w, r)
		}
	}
}

func TestProbeRejectsMissingEncoder(t *testing.T) {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode([]string{Checkpoint})
	}))
	defer s.Close()
	a, _ := New("x", s.URL)
	if err := a.Probe(context.Background()); err == nil || !strings.Contains(err.Error(), TextEncoder) {
		t.Fatalf("missing T5: %v", err)
	}
}

func TestFirstFrameToMP4(t *testing.T) {
	input := make(chan string, 1)
	output := make(chan string, 1)
	step := make(chan struct{})
	s := httptest.NewServer(withModels(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/upload/image":
			file, h, err := r.FormFile("image")
			if err != nil {
				t.Error(err)
				w.WriteHeader(400)
				return
			}
			defer file.Close()
			b, _ := io.ReadAll(file)
			if !strings.HasPrefix(h.Filename, "crewbase_") || string(b) != "image" {
				t.Error("unexpected upload")
			}
			input <- h.Filename
			_ = json.NewEncoder(w).Encode(inputs{"name": h.Filename, "type": "input"})
		case "/api/prompt":
			var req struct{ Prompt map[string]node }
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				t.Error(err)
				return
			}
			if req.Prompt["image"].Inputs["image"] != <-input {
				t.Error("wrong first frame")
			}
			output <- fmt.Sprint(req.Prompt[saveNode].Inputs["filename_prefix"]) + "_00001_.mp4"
			fmt.Fprint(w, `{"prompt_id":"mine"}`)
		case "/ws":
			ws, err := websocket.Accept(w, r, nil)
			if err != nil {
				t.Error(err)
				return
			}
			defer ws.CloseNow()
			for _, id := range []string{"other", "mine"} {
				_ = ws.Write(r.Context(), websocket.MessageText, []byte(fmt.Sprintf(`{"type":"progress","data":{"prompt_id":%q,"node":"sample","value":2,"max":8}}`, id)))
			}
			select {
			case <-r.Context().Done():
			case <-time.After(time.Second):
			}
		case "/api/history/mine":
			select {
			case <-step:
				fmt.Fprintf(w, `{"mine":{"status":{"completed":true},"outputs":{"save":{"images":[{"filename":%q,"type":"output"}]}}}}`, <-output)
			default:
				fmt.Fprint(w, "{}")
			}
		case "/api/view":
			if !strings.HasSuffix(r.URL.Query().Get("filename"), ".mp4") {
				t.Error("wrong output")
			}
			fmt.Fprint(w, "video")
		default:
			t.Errorf("unexpected request %s", r.URL.Path)
			w.WriteHeader(404)
		}
	}))
	defer s.Close()
	a, _ := New("x", s.URL)
	a.poll = 5 * time.Millisecond
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	v, err := a.GenerateVideo(ctx, llm.VideoRequest{Model: Model, Prompt: "clouds", Image: &llm.InputImage{Mime: "image/png", Data: []byte("image")}}, func(p llm.VideoProgress) {
		if p.Percent == 25 {
			close(step)
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	defer v.Body.Close()
	b, _ := io.ReadAll(v.Body)
	if v.Mime != "video/mp4" || string(b) != "video" {
		t.Error("unexpected result")
	}
}

func TestCancelTargetsOnlyThisPrompt(t *testing.T) {
	cancelled := make(chan struct{}, 1)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s := httptest.NewServer(withModels(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/prompt":
			fmt.Fprint(w, `{"prompt_id":"ours"}`)
		case "/api/history/ours":
			cancel()
			select {
			case <-r.Context().Done():
			case <-time.After(time.Second):
			}
		case "/api/jobs/ours/cancel":
			cancelled <- struct{}{}
			fmt.Fprint(w, "{}")
		default:
			t.Errorf("unexpected request %s", r.URL.Path)
			w.WriteHeader(404)
		}
	}))
	defer s.Close()
	a, _ := New("x", s.URL)
	a.poll = time.Millisecond
	_, err := a.GenerateVideo(ctx, llm.VideoRequest{Model: Model, Prompt: "clouds"}, nil)
	if err == nil || len(cancelled) != 1 {
		t.Fatalf("targeted cancellation missing: %v", err)
	}
}

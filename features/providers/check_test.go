package providers_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/hedeqiang/crewbase/core/llm"
	"github.com/hedeqiang/crewbase/features/providers"
)

func fakeOpenAIWithEmbed(t *testing.T) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+secret {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(401)
			fmt.Fprint(w, `{"error":{"message":"invalid api key `+r.Header.Get("Authorization")+`"}}`)
			return
		}
		if strings.HasSuffix(r.URL.Path, "/models") {
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, `{"object":"list","data":[
				{"id":"deepseek-v4-pro","object":"model"},
				{"id":"deepseek-flash","object":"model"},
				{"id":"text-embedding-3-small","object":"model","kind":"embedding"}
			]}`)
			return
		}
		if strings.HasSuffix(r.URL.Path, "/embeddings") {
			var body struct {
				Model string `json:"model"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			w.Header().Set("Content-Type", "application/json")
			if body.Model == "bad-embed" {
				w.WriteHeader(429)
				fmt.Fprint(w, `{"error":{"message":"quota exceeded for `+secret+`"}}`)
				return
			}
			fmt.Fprint(w, `{"object":"list","data":[{"object":"embedding","index":0,"embedding":[0.1,0.2,0.3,0.4]}],"model":"text-embedding-3-small"}`)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {\"id\":\"x\",\"object\":\"chat.completion.chunk\",\"created\":1,\"model\":\"deepseek-flash\",\"choices\":[{\"index\":0,\"delta\":{\"content\":\"OK\"},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n")
	}))
}

func TestCheckProviderAndModels(t *testing.T) {
	srv := fakeOpenAIWithEmbed(t)
	defer srv.Close()
	_, s, _, _ := setup(t)

	_, err := s.Add(providers.Input{
		ID:      "ds",
		Name:    "DeepSeek",
		API:     "openai",
		BaseURL: srv.URL,
		APIKey:  secret,
		Models:  []string{"deepseek-v4-pro", "deepseek-flash", "text-embedding-3-small", "bad-embed"},
		Kinds: map[string]string{
			"text-embedding-3-small": llm.KindEmbedding,
			"bad-embed":              llm.KindEmbedding,
		},
	})
	if err != nil {
		t.Fatalf("add provider: %v", err)
	}

	// 1. Auto check: should list models and prefer fast chat model "deepseek-flash".
	res, err := s.Check(context.Background(), "ds", providers.CheckInput{})
	if err != nil {
		t.Fatalf("check auto: %v", err)
	}
	if !res.OK || !res.ListOK || !res.ProbeOK {
		t.Fatalf("expected OK auto check, got %+v", res)
	}
	if res.ProbeKind != llm.KindChat || res.ProbeModel != "deepseek-flash" {
		t.Fatalf("expected fast chat probe deepseek-flash, got kind=%q model=%q", res.ProbeKind, res.ProbeModel)
	}
	if res.Reply != "OK" || res.TTFTMs <= 0 || res.Endpoint != srv.URL || !res.SupportsEmbed {
		t.Fatalf("unexpected auto check telemetry: %+v", res)
	}
	if res.Counts[llm.KindChat] != 2 || res.Counts[llm.KindEmbedding] != 2 {
		t.Fatalf("unexpected counts: %+v", res.Counts)
	}

	// 2. List-only check: should not run inference probe.
	listRes, err := s.Check(context.Background(), "ds", providers.CheckInput{Probe: "list"})
	if err != nil {
		t.Fatalf("check list: %v", err)
	}
	if !listRes.OK || !listRes.ListOK || listRes.ProbeKind != "list" || listRes.ProbeModel != "" {
		t.Fatalf("unexpected list check: %+v", listRes)
	}

	// 3. Per-model embedding probe.
	embRes, err := s.Check(context.Background(), "ds", providers.CheckInput{Model: "text-embedding-3-small"})
	if err != nil {
		t.Fatalf("check embed: %v", err)
	}
	if !embRes.OK || !embRes.ProbeOK || embRes.ProbeKind != llm.KindEmbedding || embRes.EmbedDim != 4 {
		t.Fatalf("unexpected embed check: %+v", embRes)
	}

	// 4. Failing model probe scrubs API secret from error text.
	failRes, err := s.Check(context.Background(), "ds", providers.CheckInput{Model: "bad-embed", Probe: "embed"})
	if err != nil {
		t.Fatalf("check bad-embed: %v", err)
	}
	if failRes.OK || failRes.ProbeOK || failRes.Error == "" {
		t.Fatalf("expected failing probe, got %+v", failRes)
	}
	if strings.Contains(failRes.Error, secret) {
		t.Fatalf("secret leaked in error: %s", failRes.Error)
	}

	// 5. Unknown provider returns error.
	if _, err := s.Check(context.Background(), "nonexistent", providers.CheckInput{}); err == nil {
		t.Fatalf("expected error for unknown provider")
	}
}

func TestAddLocalPresetsWithoutAPIKey(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if strings.HasSuffix(r.URL.Path, "/models") {
			fmt.Fprint(w, `{"object":"list","data":[{"id":"qwen3-8b-4bit","object":"model"}]}`)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {\"id\":\"x\",\"object\":\"chat.completion.chunk\",\"created\":1,\"model\":\"qwen3-8b-4bit\",\"choices\":[{\"index\":0,\"delta\":{\"content\":\"OK\"},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n")
	}))
	defer srv.Close()

	_, s, reg, _ := setup(t)
	for _, preset := range []string{"omlx", "gpustack", "mlx-serve", "llama-cpp", "lmstudio"} {
		_, err := s.Add(providers.Input{
			Preset:  preset,
			BaseURL: srv.URL + "/v1",
			Models:  []string{"qwen3-8b-4bit"},
		})
		if err != nil {
			t.Fatalf("add local preset %q without api key: %v", preset, err)
		}
		ad, ok := reg.Get(preset)
		if !ok || ad.Kind() != "local" {
			t.Fatalf("expected %q mounted as local, ok=%v kind=%v", preset, ok, ad)
		}
		res, err := s.Check(context.Background(), preset, providers.CheckInput{})
		if err != nil || !res.OK || !res.ProbeOK {
			t.Fatalf("check local preset %q: res=%+v err=%v", preset, res, err)
		}
	}
}

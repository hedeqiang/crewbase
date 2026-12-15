package magpie_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/hedeqiang/crewbase/core/llm"
	"github.com/hedeqiang/crewbase/kernel"
	"github.com/hedeqiang/crewbase/providers/llm/magpie"
)

type fakeMagpie struct {
	mu       sync.Mutex
	only     string // when set, /v1/models lists just this chat model
	gotModel string
	gotAuth  string
	gotUA    string
	effort   any
}

func (f *fakeMagpie) handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/api/hello", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"name":"magpie","version":"9.9.9"}`)
	})
	mux.HandleFunc("/v1/models", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("kind") != "chat,image,video,embedding" {
			http.Error(w, "want every kind", 400)
			return
		}
		f.mu.Lock()
		only := f.only
		f.mu.Unlock()
		if only != "" {
			fmt.Fprintf(w, `{"object":"list","data":[{"id":%q,"owned_by":"x"}]}`, only)
			return
		}
		fmt.Fprint(w, `{"object":"list","data":[
		 {"id":"claude/claude-opus-5-5","display_name":"Claude Opus 5.5","owned_by":"claude","reasoning":true,
		  "supported_reasoning_levels":[{"effort":"low"},{"effort":"high"}],"context_window":1000000,"modalities":{"input":["text","image"]}},
		 {"id":"opus-anywhere","display_name":"opus-anywhere","owned_by":"group"},
		 {"id":"flux/flux-2","kind":"image","supported_endpoint_types":["image-generation","image-edit"]},
		 {"id":"x/embed","kind":"embedding"}]}`)
	})
	mux.HandleFunc("/v1/chat/completions", func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		var body map[string]any
		json.Unmarshal(b, &body)
		f.mu.Lock()
		f.gotModel, _ = body["model"].(string)
		f.gotAuth, f.gotUA, f.effort = r.Header.Get("Authorization"), r.Header.Get("User-Agent"), body["reasoning_effort"]
		f.mu.Unlock()
		w.Header().Set("Content-Type", "text/event-stream")
		for _, s := range []string{
			`{"id":"x","object":"chat.completion.chunk","created":1,"model":"m","choices":[{"index":0,"delta":{"role":"assistant","content":"hi "}}]}`,
			`{"id":"x","object":"chat.completion.chunk","created":1,"model":"m","choices":[{"index":0,"delta":{"content":"from magpie"},"finish_reason":"stop"}]}`,
		} {
			fmt.Fprintf(w, "data: %s\n\n", s)
		}
		fmt.Fprint(w, "data: [DONE]\n\n")
	})
	return mux
}

func TestDiscoveryModelsStreamAndDisappear(t *testing.T) {
	f := &fakeMagpie{}
	srv := httptest.NewServer(f.handler())
	port := srv.Listener.Addr().(*net.TCPAddr).Port
	cfgHome := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", cfgHome)
	os.MkdirAll(filepath.Join(cfgHome, "magpie"), 0o755)
	os.WriteFile(filepath.Join(cfgHome, "magpie", "settings.json"), []byte(fmt.Sprintf(`{"port":%d,"theme":"dark"}`, port)), 0o644)

	h := kernel.NewHost(nil)
	defer h.Close()
	h.Load(llm.Plugin, kernel.LoadOptions{})
	if _, err := h.Load(magpie.Plugin, kernel.LoadOptions{Config: map[string]any{"rescanInterval": "0"}}); err != nil {
		t.Fatal(err)
	}
	reg := kernel.Use[*llm.Registry](h.Root(), llm.ServiceKey)
	ad, ok := reg.Get("magpie")
	if !ok {
		t.Fatal("magpie adapter not registered")
	}
	if ad.Kind() != magpie.Kind {
		t.Fatal(ad.Kind())
	}
	ms, _ := ad.Models(context.Background())
	if len(ms) != 4 { // chat + image + embedding
		t.Fatalf("%+v", ms)
	}
	if img := ms[1]; img.ID != "flux/flux-2" || img.Kind != llm.KindImage || len(img.Capabilities) != 1 || img.Capabilities[0] != llm.CapImageEdit {
		t.Fatalf("image model: %+v", img)
	}
	if emb := ms[3]; emb.ID != "x/embed" || emb.Kind != llm.KindEmbedding {
		t.Fatalf("embedding model: %+v", emb)
	}
	ms = []llm.ModelInfo{ms[0], ms[2]}
	opus := ms[0]
	if opus.ID != "claude/claude-opus-5-5" || opus.ContextWindow != 1000000 || !strings.Contains(strings.Join(opus.Capabilities, ","), "reasoning") || !strings.Contains(strings.Join(opus.Capabilities, ","), "vision") {
		t.Fatalf("%+v", opus)
	}
	if ms[1].ID != "opus-anywhere" || ms[1].ContextWindow != 128000 {
		t.Fatalf("routing group: %+v", ms[1])
	}

	// full ref "magpie/claude/claude-opus-5-5" parses to provider magpie
	ref, err := llm.ParseRef("magpie/claude/claude-opus-5-5@high")
	if err != nil || ref.Provider != "magpie" || ref.Model != "claude/claude-opus-5-5" {
		t.Fatal(ref, err)
	}
	var text strings.Builder
	resp, err := ad.Stream(context.Background(), llm.Request{Model: ref.Model, Effort: ref.Effort, Messages: []llm.Message{llm.TextMessage(llm.RoleUser, "hi")}},
		func(c llm.Chunk) error { text.WriteString(c.Text); return nil })
	if err != nil || resp.Message.Text() != "hi from magpie" || text.String() != "hi from magpie" {
		t.Fatalf("%v %q %q", err, resp.Message.Text(), text.String())
	}
	f.mu.Lock()
	if f.gotModel != "claude/claude-opus-5-5" || f.gotAuth != "Bearer "+magpie.AppKey || !strings.HasPrefix(f.gotUA, "Crewbase") || f.effort != "high" {
		t.Fatalf("model=%q auth=%q ua=%q effort=%v", f.gotModel, f.gotAuth, f.gotUA, f.effort)
	}
	f.mu.Unlock()

	st := kernel.Use[*magpie.Discovery](h.Root(), magpie.ServiceKey).Status()
	if !st.Running || st.Version != "9.9.9" || st.Models != 4 {
		t.Fatalf("%+v", st)
	}

	// magpie stops → adapter unregistered; a non-magpie server is ignored
	srv.Close()
	d := kernel.Use[*magpie.Discovery](h.Root(), magpie.ServiceKey)
	// one missed scan (magpie busy) keeps its models; three in a row drop them
	d.Rescan(context.Background())
	if _, ok := reg.Get("magpie"); !ok {
		t.Fatal("one missed scan dropped magpie")
	}
	d.Rescan(context.Background())
	d.Rescan(context.Background())
	if _, ok := reg.Get("magpie"); ok {
		t.Fatal("adapter should be removed when magpie stops")
	}
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, `{"name":"other"}`) }))
	defer other.Close()
	h2 := kernel.NewHost(nil)
	defer h2.Close()
	h2.Load(llm.Plugin, kernel.LoadOptions{})
	h2.Load(magpie.Plugin, kernel.LoadOptions{Config: map[string]any{"baseURL": other.URL + "/v1", "rescanInterval": "0"}})
	if _, ok := kernel.Use[*llm.Registry](h2.Root(), llm.ServiceKey).Get("magpie"); ok {
		t.Fatal("non-magpie server must not register")
	}
}

func TestEnabledModels(t *testing.T) {
	f := &fakeMagpie{}
	srv := httptest.NewServer(f.handler())
	defer srv.Close()
	state := t.TempDir()
	load := func() (*kernel.Host, llm.Adapter, *magpie.Discovery) {
		h := kernel.NewHost(nil)
		h.Load(llm.Plugin, kernel.LoadOptions{})
		if _, err := h.Load(magpie.Plugin, kernel.LoadOptions{Config: map[string]any{"baseURL": srv.URL + "/v1", "rescanInterval": "0", "stateDir": state}}); err != nil {
			t.Fatal(err)
		}
		ad, ok := kernel.Use[*llm.Registry](h.Root(), llm.ServiceKey).Get("magpie")
		if !ok {
			t.Fatal("not registered")
		}
		return h, ad, kernel.Use[*magpie.Discovery](h.Root(), magpie.ServiceKey)
	}
	ids := func(ad llm.Adapter) string {
		ms, _ := ad.Models(context.Background())
		var out []string
		for _, m := range ms {
			out = append(out, m.ID)
		}
		return strings.Join(out, ",")
	}
	h, ad, d := load()
	// default: everything, including embedding models
	if got := ids(ad); got != "claude/claude-opus-5-5,flux/flux-2,opus-anywhere,x/embed" {
		t.Fatal(got)
	}
	if ch := d.Choice(); !ch.Running || len(ch.Models) != 4 || ch.Enabled != nil {
		t.Fatalf("%+v", ch)
	}
	var changed atomic.Int32
	llm.AdaptersChanged.Listen(h.Root(), func(struct{}) { changed.Add(1) })
	if err := d.SetEnabled([]string{"flux/flux-2", "claude/claude-opus-5-5", "gone/model"}); err != nil {
		t.Fatal(err)
	}
	if got := ids(ad); got != "claude/claude-opus-5-5,flux/flux-2" || changed.Load() == 0 {
		t.Fatal(got, changed.Load())
	}
	if st := d.Status(); st.Models != 2 || st.Total != 4 || !st.Chosen {
		t.Fatalf("%+v", st)
	}
	// a disabled model still streams for an agent that already uses it
	if _, err := ad.Stream(context.Background(), llm.Request{Model: "opus-anywhere", Messages: []llm.Message{llm.TextMessage(llm.RoleUser, "hi")}}, func(llm.Chunk) error { return nil }); err != nil {
		t.Fatal(err)
	}
	// kept across restarts and rescans
	h.Close()
	h, ad, d = load()
	defer h.Close()
	d.Rescan(context.Background())
	if got := ids(ad); got != "claude/claude-opus-5-5,flux/flux-2" {
		t.Fatal(got)
	}
	// null = all again
	if err := d.SetEnabled(nil); err != nil {
		t.Fatal(err)
	}
	if got := ids(ad); got != "claude/claude-opus-5-5,flux/flux-2,opus-anywhere,x/embed" {
		t.Fatal(got)
	}
}

// OpenAI reasoning models go through magpie's /v1/responses, others stay
// on Chat Completions; the Codex-account refusal is model_unavailable.
func TestResponsesThroughMagpie(t *testing.T) {
	var mu sync.Mutex
	var paths []string
	var gotEffort string
	var responses, codexRefuses atomic.Bool // whether this magpie serves /v1/responses; refuses codex
	responses.Store(true)
	mux := http.NewServeMux()
	mux.HandleFunc("/api/hello", func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, `{"name":"magpie","version":"9.9.9"}`) })
	mux.HandleFunc("/v1/models", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"object":"list","data":[
		 {"id":"openai/gpt-6.1-sol","reasoning":true,"supported_reasoning_levels":[{"effort":"low"},{"effort":"medium"},{"effort":"high"},{"effort":"xhigh"}]},
		 {"id":"codex/gpt-6.1-sol","reasoning":true},
		 {"id":"codex/gpt-6.3-astra","reasoning":true,"supported_reasoning_levels":[{"effort":"medium"},{"effort":"max"},{"effort":"ultra"},{"effort":"persistent"}]},
		 {"id":"deepseek/deepseek-v4-pro","reasoning":true},
		 {"id":"claude/claude-opus-5-5","reasoning":true}]}`)
	})
	mux.HandleFunc("/v1/", func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		json.NewDecoder(r.Body).Decode(&body)
		mu.Lock()
		paths = append(paths, r.URL.Path+":"+fmt.Sprint(body["model"]))
		reasoning, _ := body["reasoning"].(map[string]any)
		gotEffort, _ = reasoning["effort"].(string)
		mu.Unlock()
		w.Header().Set("Content-Type", "text/event-stream")
		switch r.URL.Path {
		case "/v1/responses":
			if !responses.Load() {
				http.NotFound(w, r)
				return
			}
			if codexRefuses.Load() && body["model"] == "codex/gpt-6.1-sol" {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(400)
				fmt.Fprint(w, `{"error":{"message":"jsonrpc error -32603: {\"message\":\"The 'gpt-6.1-sol' model is not supported when using Codex with a ChatGPT account.\",\"code\":\"model_not_found\"}","type":"invalid_request_error"}}`)
				return
			}
			fmt.Fprint(w, "data: "+`{"type":"response.output_text.delta","delta":"hi"}`+"\n\n")
			fmt.Fprint(w, "data: "+`{"type":"response.completed","response":{"id":"r","status":"completed","output":[{"type":"message","content":[{"type":"output_text","text":"hi"}]}]}}`+"\n\n")
		case "/v1/chat/completions":
			fmt.Fprint(w, "data: "+`{"id":"x","choices":[{"index":0,"delta":{"content":"hi"},"finish_reason":"stop"}]}`+"\n\ndata: [DONE]\n\n")
		}
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	h := kernel.NewHost(nil)
	defer h.Close()
	h.Load(llm.Plugin, kernel.LoadOptions{})
	if _, err := h.Load(magpie.Plugin, kernel.LoadOptions{Config: map[string]any{"baseURL": srv.URL + "/v1", "rescanInterval": "0"}}); err != nil {
		t.Fatal(err)
	}
	ad, _ := kernel.Use[*llm.Registry](h.Root(), llm.ServiceKey).Get("magpie")
	send := func(model, effort string) error {
		_, err := ad.Stream(context.Background(), llm.Request{Model: model, Effort: effort, Tools: []llm.ToolSchema{{Name: "read_file"}},
			Messages: []llm.Message{llm.TextMessage(llm.RoleUser, "hi")}}, func(llm.Chunk) error { return nil })
		return err
	}
	lastPath := func() string {
		mu.Lock()
		defer mu.Unlock()
		return paths[len(paths)-1]
	}
	for model, want := range map[string]string{
		"openai/gpt-6.1-sol":       "/v1/responses",
		"codex/gpt-6.1-sol":        "/v1/responses",
		"deepseek/deepseek-v4-pro": "/v1/chat/completions",
		"claude/claude-opus-5-5":   "/v1/chat/completions",
	} {
		if err := send(model, "medium"); err != nil {
			t.Fatalf("%s: %v", model, err)
		}
		if p := lastPath(); p != want+":"+model {
			t.Errorf("%s went to %s", model, p)
		}
	}

	// OpenAI's newer models through Responses are built append-only;
	// other vendors' models are not
	pk, ok := ad.(llm.PrefixKeeper)
	if !ok || !pk.KeepsPrefix("openai/gpt-6.1-sol") || !pk.KeepsPrefix("codex/gpt-6.1-sol") || pk.KeepsPrefix("deepseek/deepseek-v4-pro") || pk.KeepsPrefix("claude/claude-opus-5-5") {
		t.Fatal("magpie: wrong models keep the prefix")
	}

	const astra = "codex/gpt-6.3-astra"
	ms, err := ad.Models(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	var levels []string
	for _, m := range ms {
		if m.ID == astra {
			levels = m.Efforts
		}
	}
	if !pk.KeepsPrefix(astra) || strings.Join(levels, ",") != "medium,max,ultra,persistent" {
		t.Fatalf("GPT-6.3 prefix=%v levels=%v", pk.KeepsPrefix(astra), levels)
	}
	for _, level := range levels {
		if err := send(astra, level); err != nil {
			t.Fatal(err)
		}
		mu.Lock()
		got := gotEffort
		mu.Unlock()
		if path := lastPath(); path != "/v1/responses:"+astra || got != level {
			t.Errorf("GPT-6.3 @%s: path=%s effort=%q", level, path, got)
		}
	}

	codexRefuses.Store(true)
	err = send("codex/gpt-6.1-sol", "medium")
	var le *llm.Error
	if !errors.As(err, &le) || le.Kind != llm.ErrModelUnavailable || le.Provider != "magpie" || !llm.ShouldFailover(err) {
		t.Fatalf("codex account: %v", err)
	}

	// a magpie without /v1/responses: Chat Completions, remembered across rescans
	responses.Store(false)
	if err := send("openai/gpt-6.1-sol", "medium"); err != nil {
		t.Fatal(err)
	}
	kernel.Use[*magpie.Discovery](h.Root(), magpie.ServiceKey).Rescan(context.Background())
	if err := send("openai/gpt-6.1-sol", "medium"); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	tail := strings.Join(paths[len(paths)-3:], " ")
	mu.Unlock()
	if tail != "/v1/responses:openai/gpt-6.1-sol /v1/chat/completions:openai/gpt-6.1-sol /v1/chat/completions:openai/gpt-6.1-sol" {
		t.Fatalf("fallback: %s", tail)
	}
}

// magpie's list changes (a provider left it): the pickers are told, once.
func TestListChangeIsAnnounced(t *testing.T) {
	f := &fakeMagpie{}
	srv := httptest.NewServer(f.handler())
	defer srv.Close()
	port := srv.Listener.Addr().(*net.TCPAddr).Port
	cfgHome := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", cfgHome)
	os.MkdirAll(filepath.Join(cfgHome, "magpie"), 0o755)
	os.WriteFile(filepath.Join(cfgHome, "magpie", "settings.json"), []byte(fmt.Sprintf(`{"port":%d}`, port)), 0o644)
	h := kernel.NewHost(nil)
	defer h.Close()
	h.Load(llm.Plugin, kernel.LoadOptions{})
	if _, err := h.Load(magpie.Plugin, kernel.LoadOptions{Config: map[string]any{"rescanInterval": "0"}}); err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	n := 0
	llm.AdaptersChanged.Listen(h.Root(), func(struct{}) { mu.Lock(); n++; mu.Unlock() })
	d := kernel.Use[*magpie.Discovery](h.Root(), magpie.ServiceKey)
	count := func() int { mu.Lock(); defer mu.Unlock(); return n }
	d.Rescan(context.Background())
	if c := count(); c != 0 {
		t.Fatalf("an unchanged list was announced %d times", c)
	}
	f.mu.Lock()
	f.only = "openai/gpt-6.2"
	f.mu.Unlock()
	d.Rescan(context.Background())
	d.Rescan(context.Background())
	if c := count(); c != 1 {
		t.Fatalf("announced %d times, want 1", c)
	}
	ad, _ := kernel.Use[*llm.Registry](h.Root(), llm.ServiceKey).Get("magpie")
	if ms, _ := ad.Models(context.Background()); len(ms) != 1 || ms[0].ID != "openai/gpt-6.2" {
		t.Fatalf("%+v", ms)
	}
}

type priceCatalog map[string]llm.CatalogEntry

func (c priceCatalog) Lookup(id string) (llm.CatalogEntry, bool) {
	if i := strings.LastIndex(id, "/"); i >= 0 {
		id = id[i+1:]
	}
	e, ok := c[id]
	return e, ok
}

// Codex (a ChatGPT subscription) has no cache-write price; OpenAI's API,
// for the same model name, has one: the catalog's write price is kept
// for the API and dropped for Codex.
func TestCodexHasNoCacheWritePrice(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/api/hello", func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, `{"name":"magpie","version":"1"}`) })
	mux.HandleFunc("/v1/models", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"data":[{"id":"codex/gpt-5.6-luna","owned_by":"codex"},{"id":"openai/gpt-5.6-luna","owned_by":"openai"}]}`)
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	h := kernel.NewHost(nil)
	defer h.Close()
	h.Load(llm.Plugin, kernel.LoadOptions{})
	if _, err := h.Load(magpie.Plugin, kernel.LoadOptions{Config: map[string]any{"baseURL": srv.URL + "/v1", "rescanInterval": "0"}}); err != nil {
		t.Fatal(err)
	}
	reg := kernel.Use[*llm.Registry](h.Root(), llm.ServiceKey)
	reg.SetCatalog(h.Root(), priceCatalog{"gpt-5.6-luna": {Pricing: &llm.Pricing{Input: 0.2, Output: 1.2, CacheRead: 0.02, CacheWrite: 0.25}}})
	cx := reg.PriceOf(llm.ModelRef{Provider: "magpie", Model: "codex/gpt-5.6-luna"})
	api := reg.PriceOf(llm.ModelRef{Provider: "magpie", Model: "openai/gpt-5.6-luna"})
	if cx == nil || api == nil {
		t.Fatal("no price")
	}
	if cx.CacheWrite != 0 || cx.CacheRead != 0.02 || cx.Input != 0.2 {
		t.Fatalf("codex %+v", cx)
	}
	if api.CacheWrite != 0.25 {
		t.Fatalf("api %+v", api)
	}
	// 1M written to the cache: Codex at the input price, the API at the write price
	u := llm.Usage{InputTokens: 1_000_000, CacheWrite: 1_000_000}
	if c, a := cx.Cost(u), api.Cost(u); c != 0.2 || a != 0.25 {
		t.Fatalf("cost codex %v api %v", c, a)
	}
	// the catalog's own entry is not changed by it
	if e, _ := (priceCatalog{"gpt-5.6-luna": {Pricing: &llm.Pricing{CacheWrite: 0.25}}}).Lookup("x/gpt-5.6-luna"); e.Pricing.CacheWrite != 0.25 {
		t.Fatal("catalog changed")
	}
}

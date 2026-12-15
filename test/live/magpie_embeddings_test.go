//go:build live

package live

import (
	"context"
	"encoding/json"
	"maps"
	"net/http"
	"net/http/httptrace"
	"path"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hedeqiang/crewbase/core/llm"
	"github.com/hedeqiang/crewbase/core/session"
	"github.com/hedeqiang/crewbase/features/library"
	"github.com/hedeqiang/crewbase/features/memory"
	"github.com/hedeqiang/crewbase/kernel"
	"github.com/hedeqiang/crewbase/providers/llm/magpie"
)

// Exercise the same source switch as the memory drawer, then rebuild and
// query the real SQLite indexes. A hash-only match cannot satisfy the test.
func TestMagpieEmbeddings(t *testing.T) {
	e, base, token := startWebGateway(t)
	root := e.h.Root()
	mem := kernel.Use[*memory.Store](root, memory.ServiceKey)
	lib := kernel.Use[*library.Service](root, library.ServiceKey)
	reg := kernel.Use[*llm.Registry](root, llm.ServiceKey)
	ad, ok := reg.Get(magpie.ProviderID)
	if !ok {
		t.Fatal("Magpie unavailable")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
	defer cancel()
	if err := ad.(*magpie.Adapter).Refresh(ctx); err != nil {
		t.Fatal(err)
	}
	dimensions := map[string]int{"text-embedding-3-large": 3072, "text-embedding-3-small": 1536, "text-embedding-ada-002": 1536}
	models := map[string]int{}
	for _, m := range mem.AvailableSemanticModels(ctx) {
		if m.Provider == magpie.ProviderID {
			models[m.Ref] = dimensions[path.Base(m.Model)]
		}
	}
	if len(models) == 0 {
		t.Fatal("no enabled Magpie embedding models")
	}
	cfg := mem.SemanticConfig()
	cfg.AutoIndex = false
	setModel := func(t *testing.T, ref string) {
		t.Helper()
		cfg.Model = ref
		if _, err := mem.SetSemanticConfig(cfg, ""); err != nil {
			t.Fatal(err)
		}
	}
	setModel(t, "local")
	// A blank selection explicitly requests auto, even with local saved.
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+"/api/memory/semantic/test", strings.NewReader(`{"model":"","endpoint":""}`))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	var probe memory.SemanticTestResult
	if err := json.NewDecoder(res.Body).Decode(&probe); err != nil || res.StatusCode != http.StatusOK {
		t.Fatalf("probe HTTP %d: %v", res.StatusCode, err)
	}
	if dim, ok := models[probe.Model]; !ok || !probe.OK || probe.Mode != "neural" || probe.Dim <= 0 || (dim != 0 && probe.Dim != dim) || mem.SemanticConfig().Model != "local" {
		t.Errorf("testing auto must probe Magpie without changing the saved source: %+v", probe)
	} else {
		t.Logf("auto selected %s (%d dimensions)", probe.Model, probe.Dim)
	}

	a := e.newAgent(t, "Archivist", "maintain project notes", toolModel)
	const migration = "生产数据库迁移前，先完整备份 PostgreSQL，再切换主库。"
	const query = "How should I back up my production database before moving it?"
	for _, doc := range []string{migration, "周末去海边散步，路上买一束鲜花。", "早餐面包烤好后再搭配牛奶。"} {
		if _, err := mem.Add(a.ID(), doc); err != nil {
			t.Fatal(err)
		}
	}
	search := memory.SearchRequest{Agent: a.ID(), Kind: "memory", Mode: "lexical", Query: query, Limit: 3}
	if hits, err := mem.HybridSearch(ctx, search); err != nil || len(hits) != 0 {
		t.Fatalf("unexpected lexical match for English query: %+v %v", hits, err)
	}
	search.Mode = "semantic"
	for _, ref := range slices.Sorted(maps.Keys(models)) {
		dim := models[ref]
		t.Run(ref, func(t *testing.T) {
			setModel(t, ref)
			if err := mem.ReindexVectors(ctx); err != nil {
				t.Fatal(err)
			}
			status := mem.SemanticStatus(ctx)
			if status.Mode != "neural" || status.Model != ref || status.Dim <= 0 || (dim != 0 && status.Dim != dim) || status.ByModel[ref] != 3 {
				t.Fatalf("expected three vectors for %s, got %+v", ref, status)
			}
			hits, err := mem.HybridSearch(ctx, search)
			if err != nil || len(hits) == 0 || !strings.Contains(hits[0].Text, "PostgreSQL") || hits[0].MatchMode != "semantic" {
				t.Fatalf("semantic ranking: %+v %v", hits, err)
			}
			t.Logf("%s dim=%d indexed=%d top=PostgreSQL score=%.4f", ref, status.Dim, status.ByModel[ref], hits[0].Score)
		})
	}
	lastIndexed := cfg.Model
	setModel(t, "")
	owner := library.Viewer{Team: "default", Agent: a.ID()}
	for _, private := range []bool{false, true} {
		name, text, source := "notes.md", migration, library.SourceUpload
		if private {
			name, text, source = "private.md", "数据库搬迁前先备份生产数据，内部迁移方案仅限本人查看。", library.SourceAgent
		}
		if _, err := lib.Add(ctx, library.AddRequest{Name: name, Data: []byte("## 运维记录\n\n" + text), Source: source, Agent: a.ID(), Private: private}); err != nil {
			t.Fatal(err)
		}
	}
	if items, err := lib.Search(ctx, owner, "", 3); err != nil || len(items) != 2 || !items[0].Text || !items[1].Text {
		t.Fatalf("library extraction: %+v %v", items, err)
	}
	for _, index := range []struct {
		name    string
		rebuild func(context.Context) error
	}{{"memory", mem.ReindexVectors}, {"library", lib.ReindexVectors}} {
		// Cancel only after the HTTP request to the actual model was sent.
		c, stop := context.WithCancel(ctx)
		trace := &httptrace.ClientTrace{WroteRequest: func(i httptrace.WroteRequestInfo) {
			if i.Err == nil {
				stop()
			}
		}}
		err := index.rebuild(httptrace.WithClientTrace(c, trace))
		if c.Err() == nil || err == nil {
			t.Errorf("%s rebuild did not surface a cancelled embedding request: %v", index.name, err)
		}
		stop()
	}
	if got := mem.SemanticStatus(ctx).ByModel[lastIndexed]; got != 3 {
		t.Fatalf("cancelled rebuild left %d of 3 previously indexed vectors", got)
	}
	if err := lib.ReindexVectors(ctx); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		viewer library.Viewer
		want   int
	}{{owner, 2}, {library.Viewer{Team: owner.Team, Agent: "reader"}, 1}, {library.Viewer{Team: "other", Agent: "reader"}, 0}} {
		hits, err := lib.Search(ctx, tc.viewer, query, 3)
		if err != nil || len(hits) != tc.want {
			t.Fatalf("library search as %+v: %+v %v", tc.viewer, hits, err)
		}
		if tc.want == 1 && (hits[0].Private || hits[0].Passage == nil || hits[0].Passage.Heading != "运维记录" || !strings.Contains(hits[0].Snippet, "PostgreSQL")) {
			t.Fatalf("unexpected shared passage: %+v", hits[0])
		}
	}

	cfg.AutoIndex = true
	setModel(t, probe.Model)
	if _, err := mem.Add(a.ID(), "春季安排一次徒步旅行。"); err != nil {
		t.Fatal(err)
	}
	for mem.SemanticStatus(ctx).ByModel[probe.Model] != 4 {
		if ctx.Err() != nil {
			t.Fatal("background indexing did not complete")
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Logf("verified private and shared passages, background indexing with %s", probe.Model)

	// A correct final answer alone is insufficient: MEMORY.md also appears in the prompt.
	answer, msg := ask(t, a, "请调用 memory_search，用「生产数据库」检索迁移步骤。只依据工具回执，原文回答备份 PostgreSQL 后的下一步。", 90*time.Second)
	ss, _ := a.Session()
	ev, ok := ss.Last(session.TypeToolResult)
	var result llm.ToolResult
	if !ok || ev.Decode(&result) != nil || result.Name != "memory_search" || !strings.Contains(result.Content, migration) {
		t.Fatalf("incomplete memory_search result: %s %q", result.Name, result.Content)
	}
	if msg.Model.Provider != magpie.ProviderID || !strings.Contains(answer, "切换主库") {
		t.Fatalf("missing migration step from %s: %q", msg.Model.Full(), answer)
	}
}

package memory_test

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hedeqiang/crewbase/core/agent"
	"github.com/hedeqiang/crewbase/core/llm"
	"github.com/hedeqiang/crewbase/features/memory"
	"github.com/hedeqiang/crewbase/kernel"
)

// flakyEmbedder fails its first failN Embed calls, like a provider that is
// briefly down.
type flakyEmbedder struct {
	bilingualNeuralEmbedder
	failN int32
	calls atomic.Int32
}

func (f *flakyEmbedder) Embed(ctx context.Context, req llm.EmbedRequest) (llm.EmbedResponse, error) {
	if f.calls.Add(1) <= f.failN {
		return llm.EmbedResponse{}, errors.New("provider unavailable")
	}
	return f.bilingualNeuralEmbedder.Embed(ctx, req)
}

func waitNeural(t *testing.T, mem *memory.Store, model string, want int, d time.Duration) int {
	t.Helper()
	deadline := time.Now().Add(d)
	for {
		n := mem.SemanticStatus(context.Background()).ByModel[model]
		if n >= want || time.Now().After(deadline) {
			return n
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestNeuralEmbeddingFailureIsRetried(t *testing.T) {
	t.Cleanup(memory.SetEmbedRetry(20*time.Millisecond, 5)) // restored after the host closes
	e := newEnv(t, t.TempDir(), true)
	emb := &flakyEmbedder{bilingualNeuralEmbedder: bilingualNeuralEmbedder{id: "flaky"}, failN: 2}
	if err := kernel.Use[*llm.Registry](e.h.Root(), llm.ServiceKey).Register(e.h.Root(), emb); err != nil {
		t.Fatal(err)
	}
	const model = "flaky/neural-embed-v1"
	if _, err := e.mem.SetSemanticConfig(memory.SemanticConfig{Enabled: true, Model: model, Alpha: 0.5, AutoIndex: true}, ""); err != nil {
		t.Fatal(err)
	}
	a, _ := e.agents.Create(agent.Spec{Name: "Luna"})
	if _, err := e.mem.Add(a.ID(), "第三季度营收增长达到百分之二十五"); err != nil {
		t.Fatal(err)
	}
	if n := waitNeural(t, e.mem, model, 1, 5*time.Second); n < 1 {
		t.Fatalf("neural vector never indexed after transient failures (calls=%d)", emb.calls.Load())
	}
	if c := emb.calls.Load(); c < 3 {
		t.Fatalf("expected retries, embedder called %d times", c)
	}
}

func TestNeuralEmbeddingGivesUpAfterMaxAttempts(t *testing.T) {
	t.Cleanup(memory.SetEmbedRetry(5*time.Millisecond, 3)) // restored after the host closes
	e := newEnv(t, t.TempDir(), true)
	emb := &flakyEmbedder{bilingualNeuralEmbedder: bilingualNeuralEmbedder{id: "down"}, failN: 1 << 30}
	if err := kernel.Use[*llm.Registry](e.h.Root(), llm.ServiceKey).Register(e.h.Root(), emb); err != nil {
		t.Fatal(err)
	}
	const model = "down/neural-embed-v1"
	if _, err := e.mem.SetSemanticConfig(memory.SemanticConfig{Enabled: true, Model: model, Alpha: 0.5, AutoIndex: true}, ""); err != nil {
		t.Fatal(err)
	}
	a, _ := e.agents.Create(agent.Spec{Name: "Luna"})
	if _, err := e.mem.Add(a.ID(), "客户喜欢美式咖啡"); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(3 * time.Second)
	for emb.calls.Load() < 3 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	time.Sleep(200 * time.Millisecond) // longer than any further backoff
	if c := emb.calls.Load(); c != 3 {
		t.Fatalf("embedder called %d times, want exactly 3 attempts", c)
	}
	if n := e.mem.SemanticStatus(context.Background()).ByModel[model]; n != 0 {
		t.Fatal("no neural vector expected", n)
	}
}

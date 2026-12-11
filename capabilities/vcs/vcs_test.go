package vcs_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/hedeqiang/crewbase/capabilities/vcs"
	"github.com/hedeqiang/crewbase/kernel"
)

func newHost(t *testing.T) *kernel.Host {
	t.Helper()
	h := kernel.NewHost(nil)
	t.Cleanup(h.Close)
	return h
}

func TestErrorsAreDistinctAndWrappable(t *testing.T) {
	all := []error{vcs.ErrNotRepo, vcs.ErrUnavailable, vcs.ErrConflict, vcs.ErrNotFF,
		vcs.ErrUpToDate, vcs.ErrDirty, vcs.ErrStaleHunk, vcs.ErrNothing}
	for i, e := range all {
		wrapped := fmt.Errorf("gitcli: merge feature/x: %w", e)
		for j, other := range all {
			if got := errors.Is(wrapped, other); got != (i == j) {
				t.Errorf("errors.Is(wrap(%v), %v) = %v", e, other, got)
			}
		}
	}
}

func TestDiffLineCompactJSON(t *testing.T) {
	// hunks are the bulk of a diff payload: lines use one-letter keys and
	// omit zero line numbers
	b, err := json.Marshal(vcs.Line{Kind: "+", Text: "x := 1", New: 7})
	if err != nil {
		t.Fatal(err)
	}
	if string(b) != `{"k":"+","t":"x := 1","n":7}` {
		t.Fatalf("line JSON %s", b)
	}
	b, _ = json.Marshal(vcs.Line{Kind: "-", Text: "y", Old: 3, NoEOL: true})
	if string(b) != `{"k":"-","t":"y","o":3,"noEol":true}` {
		t.Fatalf("line JSON %s", b)
	}
}

func TestFileDiffHidesPatchHeader(t *testing.T) {
	d := vcs.FileDiff{Path: "a.go", Status: vcs.StModified, Added: 1,
		Head:  "diff --git a/a.go b/a.go\n--- a/a.go\n+++ b/a.go\n",
		Hunks: []vcs.Hunk{{ID: "h1", Header: "@@ -1 +1 @@", OldStart: 1, OldLines: 1, NewStart: 1, NewLines: 1, Lines: []vcs.Line{{Kind: "+", Text: "x", New: 1}}}}}
	b, err := json.Marshal(d)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), "diff --git") {
		t.Fatalf("patch header leaked into JSON: %s", b)
	}
	var back vcs.FileDiff
	if err := json.Unmarshal(b, &back); err != nil {
		t.Fatal(err)
	}
	d.Head = ""
	if !reflect.DeepEqual(back, d) {
		t.Fatalf("round trip:\n got %+v\nwant %+v", back, d)
	}
}

func TestStatusAndCommitJSONRoundTrip(t *testing.T) {
	st := vcs.Status{Branch: "main", Head: "abc", Ahead: 1, Files: []vcs.FileStatus{
		{Path: "new.go", Orig: "old.go", Index: "R", Work: " ", Status: vcs.StRenamed, Staged: true},
	}}
	b, _ := json.Marshal(st)
	var m map[string]any
	_ = json.Unmarshal(b, &m)
	// counters and clean are always present so the UI can rely on them
	for _, k := range []string{"ahead", "behind", "files", "clean"} {
		if _, ok := m[k]; !ok {
			t.Errorf("status JSON lacks %q: %s", k, b)
		}
	}
	var stBack vcs.Status
	if err := json.Unmarshal(b, &stBack); err != nil || !reflect.DeepEqual(stBack, st) {
		t.Fatalf("status round trip: %+v %v", stBack, err)
	}

	c := vcs.Commit{Hash: "abcdef0123", Short: "abcdef0", Subject: "fix", Author: "A", When: time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC), Parents: []string{"p1", "p2"}}
	b, _ = json.Marshal(c)
	var cBack vcs.Commit
	if err := json.Unmarshal(b, &cBack); err != nil || !reflect.DeepEqual(cBack, c) {
		t.Fatalf("commit round trip: %+v %v", cBack, err)
	}
}

func TestAllocateWorkspaceFirstAnswerWins(t *testing.T) {
	h := newHost(t)
	ctx := context.Background()
	req := vcs.AllocateRequest{Parent: "lead", Child: "sub1", Workspace: "/repo", Mode: "edit", Task: "fix"}

	if _, ok := vcs.AllocateWorkspace.Run(h.Root(), ctx, req); ok {
		t.Fatal("no listener should mean no allocation (default folder)")
	}

	var seen []string
	pass := h.Root().Fork("")
	vcs.AllocateWorkspace.Listen(pass, func(_ context.Context, r vcs.AllocateRequest) (vcs.Allocation, bool) {
		seen = append(seen, "pass:"+r.Child)
		return vcs.Allocation{}, false
	})
	released := ""
	pool := h.Root().Fork("")
	vcs.AllocateWorkspace.Listen(pool, func(_ context.Context, r vcs.AllocateRequest) (vcs.Allocation, bool) {
		seen = append(seen, "pool:"+r.Child)
		return vcs.Allocation{Dir: "/wt/" + r.Child, Worktree: "wt1", Branch: "crew/" + r.Child,
			Release: func(context.Context) string { released = "wt1"; return "kept" }}, true
	})
	late := h.Root().Fork("")
	vcs.AllocateWorkspace.Listen(late, func(context.Context, vcs.AllocateRequest) (vcs.Allocation, bool) {
		t.Error("listener after the one that answered was asked")
		return vcs.Allocation{}, true
	})

	a, ok := vcs.AllocateWorkspace.Run(h.Root(), ctx, req)
	if !ok || a.Dir != "/wt/sub1" || a.Branch != "crew/sub1" {
		t.Fatalf("allocation %+v %v", a, ok)
	}
	if !reflect.DeepEqual(seen, []string{"pass:sub1", "pool:sub1"}) {
		t.Fatalf("asked %v", seen)
	}
	if note := a.Release(ctx); note != "kept" || released != "wt1" {
		t.Fatalf("release %q %q", note, released)
	}

	// listeners are withdrawn with their context
	pool.Dispose()
	late.Dispose()
	if _, ok := vcs.AllocateWorkspace.Run(h.Root(), ctx, req); ok {
		t.Fatal("disposed listeners still answer")
	}
}

func TestPreMergeCanVeto(t *testing.T) {
	h := newHost(t)
	ctx := context.Background()
	vcs.PreMerge.Use(h.Root(), func(ctx context.Context, c *vcs.PreMergeCheck, next kernel.Next[*vcs.PreMergeCheck, *vcs.PreMergeCheck]) (*vcs.PreMergeCheck, error) {
		for _, f := range c.Changed {
			if f.Path == "frozen.go" {
				c.Deny, c.Code = "frozen.go is locked", "GIT_LOCK_FROZEN"
				return c, nil // short-circuit
			}
		}
		return next(ctx, c)
	})
	var reached []string
	vcs.PreMerge.Use(h.Root(), func(ctx context.Context, c *vcs.PreMergeCheck, next kernel.Next[*vcs.PreMergeCheck, *vcs.PreMergeCheck]) (*vcs.PreMergeCheck, error) {
		reached = append(reached, c.Source)
		return next(ctx, c)
	})
	identity := func(_ context.Context, c *vcs.PreMergeCheck) (*vcs.PreMergeCheck, error) { return c, nil }

	ok, err := vcs.PreMerge.Run(h.Root(), ctx, &vcs.PreMergeCheck{Source: "a", Changed: []vcs.FileDiff{{Path: "main.go"}}}, identity)
	if err != nil || ok.Deny != "" {
		t.Fatalf("allowed merge: %+v %v", ok, err)
	}
	denied, err := vcs.PreMerge.Run(h.Root(), ctx, &vcs.PreMergeCheck{Source: "b", Changed: []vcs.FileDiff{{Path: "frozen.go"}}}, identity)
	if err != nil || denied.Code != "GIT_LOCK_FROZEN" || denied.Deny == "" {
		t.Fatalf("veto: %+v %v", denied, err)
	}
	if !reflect.DeepEqual(reached, []string{"a"}) {
		t.Fatalf("a vetoed merge went on down the chain: %v", reached)
	}
}

func TestChangedAndForgeEvents(t *testing.T) {
	h := newHost(t)
	var got []vcs.Event
	vcs.Changed.Listen(h.Root(), func(e vcs.Event) { got = append(got, e) })
	vcs.Changed.Listen(h.Root(), func(vcs.Event) { panic("bad listener") })
	vcs.Changed.Emit(h.Root(), vcs.Event{Type: "git/commit", Repo: "r1", ID: "abc"})
	if len(got) != 1 || got[0].Type != "git/commit" {
		t.Fatalf("changed: %+v", got)
	}

	b, _ := json.Marshal(vcs.Event{Type: "git/push"})
	if string(b) != `{"type":"git/push"}` {
		t.Fatalf("event JSON %s", b)
	}

	ctx := context.Background()
	if _, ok := vcs.Forge.Run(h.Root(), ctx, vcs.ForgeEvent{Provider: "github", Event: "check_run"}); ok {
		t.Fatal("forge event handled with no listener")
	}
	vcs.Forge.Listen(h.Root(), func(_ context.Context, e vcs.ForgeEvent) (vcs.ForgeResult, bool) {
		if e.Event != "pull_request" {
			return vcs.ForgeResult{}, false
		}
		return vcs.ForgeResult{Detail: "synced", Ref: "rv1"}, true
	})
	if r, ok := vcs.Forge.Run(h.Root(), ctx, vcs.ForgeEvent{Provider: "github", Event: "pull_request"}); !ok || r.Ref != "rv1" {
		t.Fatalf("forge: %+v %v", r, ok)
	}
	if _, ok := vcs.Forge.Run(h.Root(), ctx, vcs.ForgeEvent{Provider: "github", Event: "check_suite"}); ok {
		t.Fatal("unhandled forge event reported handled")
	}
}

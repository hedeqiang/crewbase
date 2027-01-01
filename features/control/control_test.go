package control_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hedeqiang/crewbase/capabilities/credentials"
	"github.com/hedeqiang/crewbase/capabilities/subagent"
	"github.com/hedeqiang/crewbase/core/agent"
	"github.com/hedeqiang/crewbase/core/agentloop"
	"github.com/hedeqiang/crewbase/core/llm"
	"github.com/hedeqiang/crewbase/core/prompt"
	"github.com/hedeqiang/crewbase/core/session"
	"github.com/hedeqiang/crewbase/core/tools"
	"github.com/hedeqiang/crewbase/features/channel"
	"github.com/hedeqiang/crewbase/features/control"
	"github.com/hedeqiang/crewbase/features/datasources"
	"github.com/hedeqiang/crewbase/features/gateway"
	"github.com/hedeqiang/crewbase/features/mcp"
	"github.com/hedeqiang/crewbase/features/primary"
	"github.com/hedeqiang/crewbase/features/providers"
	"github.com/hedeqiang/crewbase/features/proxy"
	"github.com/hedeqiang/crewbase/features/routines"
	"github.com/hedeqiang/crewbase/features/rules"
	"github.com/hedeqiang/crewbase/features/schedule"
	"github.com/hedeqiang/crewbase/features/skills"
	"github.com/hedeqiang/crewbase/features/workflows"
	"github.com/hedeqiang/crewbase/kernel"
	"github.com/hedeqiang/crewbase/providers/llm/mock"
)

type ctrlEnv struct {
	h       *kernel.Host
	root    string
	agents  *agent.Registry
	tools   *tools.Registry
	primary *primary.Service
	creds   *credentials.Service
}

func newCtrlEnv(t *testing.T) *ctrlEnv {
	t.Helper()
	root := t.TempDir()
	h := kernel.NewHost(nil)
	t.Cleanup(h.Close)

	load := func(sp kernel.Spec, cfg map[string]any) {
		t.Helper()
		if _, err := h.Load(sp, kernel.LoadOptions{Config: cfg}); err != nil {
			t.Fatalf("load %s: %v", sp.Name, err)
		}
	}

	load(session.Plugin, map[string]any{"dir": filepath.Join(root, "sessions")})
	load(prompt.Plugin, nil)
	load(tools.Plugin, map[string]any{"requirePolicy": "rules"})
	load(rules.Plugin, map[string]any{"dir": root})
	load(credentials.Plugin, map[string]any{"root": root})
	load(proxy.Plugin, map[string]any{"dir": root})
	load(llm.Plugin, nil)
	load(providers.Plugin, map[string]any{"dir": root})
	load(agent.Plugin, map[string]any{"root": root})
	load(channel.Plugin, nil)
	load(subagent.Plugin, nil)
	load(skills.Plugin, map[string]any{"dirs": []string{filepath.Join(root, "skills")}})
	load(datasources.Plugin, map[string]any{"dir": root})
	load(gateway.Plugin, map[string]any{"addr": "127.0.0.1:0"})
	load(proxy.APIPlugin, nil)
	load(schedule.Plugin, map[string]any{"dir": root})
	load(routines.Plugin, map[string]any{"dir": root, "brief": "off"})
	load(routines.APIPlugin, nil)
	load(workflows.Plugin, map[string]any{"dir": root})
	load(mcp.Plugin, map[string]any{"dir": root})
	load(primary.Plugin, nil)
	load(primary.APIPlugin, nil)
	load(control.Plugin, nil)

	llms := kernel.Use[*llm.Registry](h.Root(), llm.ServiceKey)
	if err := llms.Register(h.Root(), mock.New("mock", 0)); err != nil {
		t.Fatal(err)
	}

	return &ctrlEnv{
		h:       h,
		root:    root,
		agents:  kernel.Use[*agent.Registry](h.Root(), agent.ServiceKey),
		tools:   kernel.Use[*tools.Registry](h.Root(), tools.ServiceKey),
		primary: kernel.Use[*primary.Service](h.Root(), primary.Key),
		creds:   kernel.Use[*credentials.Service](h.Root(), credentials.ServiceKey),
	}
}

func (e *ctrlEnv) runAsOwner(t *testing.T, toolName string, args any) string {
	t.Helper()
	exe := e.ownerResult(t, toolName, args, "")
	if exe.Denied || exe.Result.IsError {
		t.Fatalf("%s failed (denied=%v): %s", toolName, exe.Denied, exe.Result.Content)
	}
	return exe.Result.Content
}

func (e *ctrlEnv) ownerResult(t *testing.T, toolName string, args any, mode string) tools.Execution {
	t.Helper()
	lead := e.primary.Assistant()
	ss, err := lead.Session()
	if err != nil {
		t.Fatal(err)
	}
	in := agent.Input{
		ID:      session.NewID("in"),
		Agent:   lead.ID(),
		Session: ss.ID(),
		Text:    "owner command", Mode: mode,
		Personal:       lead.PersonalAudience("desktop", "owner"),
		OwnerConfirmed: true,
	}
	lead.SetCurrent(in.ID, func() {})
	defer lead.SetCurrent("", nil)
	agentloopTurnStart(e.h.Root(), lead, ss, in)
	defer agentloopTurnEnd(e.h.Root(), lead.ID(), ss.ID(), in)

	raw, err := json.Marshal(args)
	if err != nil {
		t.Fatal(err)
	}
	return e.tools.Run(context.Background(), e.h.Root(), tools.Call{
		ID:             session.NewID("call"),
		Name:           toolName,
		Args:           raw,
		Agent:          lead.ID(),
		Session:        ss,
		Mode:           agent.Stricter(lead.Mode(), mode),
		Workspace:      lead.Workspace(),
		OwnerConfirmed: true,
	})
}

func agentloopTurnStart(c *kernel.Context, a *agent.Agent, ss *session.Session, in agent.Input) {
	agentloop.TurnStarted.Emit(c, agentloop.TurnStartEvent{Agent: a, Session: ss, Input: in})
}

func agentloopTurnEnd(c *kernel.Context, agentID, sid string, in agent.Input) {
	agentloop.TurnEnded.Emit(c, agentloop.TurnEndEvent{Agent: agentID, Session: sid, Input: in})
}

func TestControlPlaneEndToEndAndGuardIsolation(t *testing.T) {
	e := newCtrlEnv(t)

	// 1. Non-primary worker must neither see nor be able to invoke crew_* tools.
	worker, err := e.agents.Create(agent.Spec{Name: "Worker"})
	if err != nil {
		t.Fatal(err)
	}
	_ = worker.Update(func(sp *agent.Spec) { sp.Mode = agent.ModeHost })
	for _, tl := range e.tools.Offerable(worker.ID(), "agent") {
		if strings.HasPrefix(tl.Name, "crew_") {
			t.Fatalf("worker should not be offered %s", tl.Name)
		}
	}
	wss, _ := worker.Session()
	denied := e.tools.Run(context.Background(), e.h.Root(), tools.Call{
		ID: "unauth", Name: "crew_agents", Args: []byte(`{"action":"list"}`),
		Agent: worker.ID(), Session: wss, Mode: agent.ModeHost,
	})
	if !denied.Denied {
		t.Fatalf("expected worker call to crew_agents to be denied: %+v", denied)
	}

	// 2. Owner primary assistant creates a host-mode specialist, updates it, deletes it, and restores from snapshot.
	projDir := t.TempDir()
	createdOut := e.runAsOwner(t, "crew_agents", map[string]any{
		"action":       "create",
		"id":           "clash-ops",
		"name":         "Clash 排障专员",
		"role":         "本机网络与代理诊断",
		"mode":         "host",
		"project_dir":  projDir,
		"instructions": "负责排查本机 Clash 与系统代理。",
	})
	if !strings.Contains(createdOut, `"clash-ops"`) {
		t.Fatalf("unexpected create output: %s", createdOut)
	}
	ops, ok := e.agents.Get("clash-ops")
	if !ok || ops.Mode() != agent.ModeHost || ops.OriginProjectDir() == "" {
		t.Fatalf("created agent mismatch: ok=%v mode=%v dir=%v", ok, ops.Mode(), ops.OriginProjectDir())
	}

	// 3. Create a channel with clash-ops & worker, then post to it.
	chOut := e.runAsOwner(t, "crew_channels", map[string]any{
		"action":  "create",
		"name":    "网络排障频道",
		"members": []string{"clash-ops", worker.ID()},
		"to":      "clash-ops",
	})
	if !strings.Contains(chOut, "网络排障频道") {
		t.Fatalf("channel create failed: %s", chOut)
	}

	// 4. Add a provider via vault reference (zero plaintext in tool args).
	if err := e.creds.Set("vault:crewbase/my_anthropic", "sk-secret-value-123456"); err != nil {
		t.Fatal(err)
	}
	provOut := e.runAsOwner(t, "crew_providers", map[string]any{
		"action":  "add",
		"preset":  "anthropic",
		"key_ref": "vault:crewbase/my_anthropic",
		"models":  []string{"claude-demo"},
	})
	if !strings.Contains(provOut, `"anthropic"`) || strings.Contains(provOut, "sk-secret-value-123456") {
		t.Fatalf("provider add failed or leaked secret: %s", provOut)
	}

	// 5. Create & update a SQLite data source + glossary via crew_datasources.
	dbPath := filepath.Join(t.TempDir(), "metrics.sqlite")
	dsOut := e.runAsOwner(t, "crew_datasources", map[string]any{
		"action":           "create",
		"id":               "local_metrics",
		"name":             "本地指标库",
		"driver":           "sqlite",
		"url":              dbPath,
		"auto_sync_schema": false,
	})
	if !strings.Contains(dsOut, `"local_metrics"`) {
		t.Fatalf("datasource create failed: %s", dsOut)
	}
	e.runAsOwner(t, "crew_datasources", map[string]any{
		"action": "upsert_glossary",
		"id":     "local_metrics",
		"glossary_term": map[string]any{
			"term":       "活跃节点",
			"definition": "延迟低于 300ms 的健康代理节点",
		},
	})

	// 6. Update Crewbase proxy settings and invoke /api/settings/proxy via crew_api.
	e.runAsOwner(t, "crew_settings", map[string]any{
		"domain": "proxy",
		"action": "set",
		"params": map[string]any{"enabled": true, "type": "http", "host": "127.0.0.1", "port": 7897},
	})
	apiOut := e.runAsOwner(t, "crew_api", map[string]any{
		"method": "GET",
		"path":   "/api/settings/proxy",
	})
	if !strings.Contains(apiOut, "7897") {
		t.Fatalf("expected proxy port 7897 from crew_api: %s", apiOut)
	}

	// 7. Delete clash-ops and restore it from control snapshot!
	if err := os.WriteFile(filepath.Join(ops.Home(), "history.txt"), []byte("keep me"), 0600); err != nil {
		t.Fatal(err)
	}
	delOut := e.runAsOwner(t, "crew_agents", map[string]any{"action": "delete", "id": "clash-ops"})
	if _, exists := e.agents.Get("clash-ops"); exists {
		t.Fatal("clash-ops should be deleted")
	}
	var delRes struct {
		Snapshot string `json:"snapshot"`
	}
	_ = json.Unmarshal([]byte(delOut), &delRes)
	if delRes.Snapshot == "" {
		t.Fatalf("missing snapshot ID: %s", delOut)
	}
	e.runAsOwner(t, "crew_settings", map[string]any{
		"domain": "snapshots",
		"action": "restore",
		"id":     delRes.Snapshot,
	})
	restored, ok := e.agents.Get("clash-ops")
	if !ok || !strings.Contains(restored.Instructions(), "Clash") || restored.Mode() != agent.ModeHost || restored.Spec().Session != ops.Spec().Session {
		t.Fatalf("restored agent missing or lost instructions: ok=%v", ok)
	}
	if b, err := os.ReadFile(filepath.Join(restored.Home(), "history.txt")); err != nil || string(b) != "keep me" {
		t.Fatal("workspace lost", err)
	}
}

func TestOwnerManagementRespectsEffectiveTurnMode(t *testing.T) {
	e := newCtrlEnv(t)
	for _, tc := range []struct {
		name string
		args map[string]any
	}{
		{"crew_agents", map[string]any{"action": "create", "name": "not-created"}},
		{"crew_settings", map[string]any{"domain": "proxy", "action": "set", "params": map[string]any{"enabled": false}}},
		{"crew_api", map[string]any{"method": "GET", "path": "/api/settings/proxy"}},
		{"crew_api", map[string]any{"method": "DELETE", "path": "/api/routines/anything"}},
	} {
		got := e.ownerResult(t, tc.name, tc.args, agent.ModeReadOnly)
		if !got.Denied {
			t.Fatalf("read-only %s allowed: %+v", tc.name, got)
		}
	}
	got := e.ownerResult(t, "crew_agents", map[string]any{"action": "list"}, agent.ModeReadOnly)
	if got.Denied || got.Result.IsError || got.Category != tools.CategoryRead {
		t.Fatal(got)
	}
	for _, mode := range []string{agent.ModeAsk, agent.ModeSandbox} {
		got = e.ownerResult(t, "crew_agents", map[string]any{"action": "create", "name": "not-created"}, mode)
		if !got.Denied && !got.Result.IsError {
			t.Fatalf("unconfirmed %s mutation: %+v", mode, got)
		}
	}
	if _, ok := e.agents.Get("not-created"); ok {
		t.Fatal("unauthorized mutation")
	}
}

func TestDeleteRequiresDurableSnapshot(t *testing.T) {
	e := newCtrlEnv(t)
	a, err := e.agents.Create(agent.Spec{Name: "Protected"})
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(e.root, "control-snapshots.json")
	if err := os.WriteFile(path, []byte("{"), 0600); err != nil {
		t.Fatal(err)
	}
	x := e.ownerResult(t, "crew_agents", map[string]any{"action": "delete", "id": a.ID()}, "")
	if !x.Result.IsError || !strings.Contains(x.Result.Content, "snapshot") {
		t.Fatal(x)
	}
	if _, ok := e.agents.Get(a.ID()); !ok {
		t.Fatal("deleted despite corrupt snapshot file")
	}
	if b, err := os.ReadFile(path); err != nil || string(b) != "{" {
		t.Fatal("previous backup overwritten")
	}
}

func (e *ctrlEnv) restore(t *testing.T, out string) string {
	t.Helper()
	var d struct{ Snapshot string }
	if err := json.Unmarshal([]byte(out), &d); err != nil || d.Snapshot == "" {
		t.Fatal(out)
	}
	e.runAsOwner(t, "crew_settings", map[string]any{"domain": "snapshots", "action": "restore", "id": d.Snapshot})
	return d.Snapshot
}

func TestRecoverSchedulesAndChannels(t *testing.T) {
	e := newCtrlEnv(t)
	a, err := e.agents.Create(agent.Spec{Name: "Report"})
	if err != nil {
		t.Fatal(err)
	}
	c := e.h.Root()
	rs := kernel.Use[*routines.Service](c, routines.ServiceKey)
	r, err := rs.Create(routines.Routine{Name: "Morning", Agent: a.ID(), Prompt: "report", Schedule: "daily 08:30"})
	if err != nil {
		t.Fatal(err)
	}
	e.runAsOwner(t, "crew_settings", map[string]any{"domain": "routines", "action": "update", "id": r.ID, "params": map[string]any{"enabled": false, "schedule": "daily 09:45"}})
	out := e.runAsOwner(t, "crew_api", map[string]any{"method": "DELETE", "path": "/api/routines/" + r.ID + "/?check=1"})
	if _, ok := rs.Get(r.ID); ok {
		t.Fatal("still present")
	}
	e.restore(t, out)
	if got, ok := rs.Get(r.ID); !ok || got.Session != r.Session || got.Enabled || got.Schedule != "daily 09:45" {
		t.Fatal(got)
	}
	ws := kernel.Use[*workflows.Service](c, workflows.ServiceKey)
	w, err := ws.Create(workflows.Workflow{Name: "Flow", Steps: []workflows.Step{{ID: "check", Agent: a.ID(), Prompt: "check"}}})
	if err != nil {
		t.Fatal(err)
	}
	e.restore(t, e.runAsOwner(t, "crew_settings", map[string]any{"action": "delete", "domain": "workflows", "id": w.ID}))
	if got, ok := ws.Get(w.ID); !ok || got.Steps[0].Agent != a.ID() {
		t.Fatal(got)
	}
	ch := kernel.Use[*channel.Service](c, channel.ServiceKey)
	v, err := ch.Create("News", []string{a.ID()}, "", "desktop")
	if err != nil {
		t.Fatal(err)
	}
	e.restore(t, e.runAsOwner(t, "crew_channels", map[string]any{"action": "delete", "id": v.ID}))
	if got, err := ch.Get(v.ID); err != nil || got.Title != "News" || got.State != v.State {
		t.Fatal(got, err)
	}
}

func TestPrivateCredentialRecovery(t *testing.T) {
	e := newCtrlEnv(t)
	const secret = "local-fixture-credential"
	provider := kernel.Use[*providers.Service](e.h.Root(), providers.ServiceKey)
	p, err := provider.Add(providers.Input{ID: "fixture", Preset: "anthropic", APIKey: secret, Models: []string{"claude-demo"}})
	if err != nil {
		t.Fatal(err)
	}
	check := func(out, ref string) {
		t.Helper()
		if _, err := e.creds.Resolve(t.Context(), ref); err == nil {
			t.Fatal("source credential still present")
		}
		b, err := os.ReadFile(filepath.Join(e.root, "control-snapshots.json"))
		if err != nil || strings.Contains(string(b)+out, secret) {
			t.Fatal("snapshot unavailable or secret exposed")
		}
		id := e.restore(t, out)
		if got, err := e.creds.Resolve(t.Context(), ref); err != nil || got != secret {
			t.Fatal("credential not restored", err)
		}
		if _, err := e.creds.Resolve(t.Context(), "vault:control/"+id); err == nil {
			t.Fatal("backup credential not retired")
		}
	}
	check(e.runAsOwner(t, "crew_providers", map[string]any{"action": "remove", "id": p.ID}), p.KeyRef)
	ds := kernel.Use[*datasources.Service](e.h.Root(), datasources.ServiceKey)
	src, err := ds.Create(datasources.SaveRequest{DataSourceConfig: datasources.DataSourceConfig{ID: "local", Name: "Local", Driver: datasources.DriverSQLite, URL: filepath.Join(t.TempDir(), "fixture.db")}, Password: secret})
	if err != nil {
		t.Fatal(err)
	}
	check(e.runAsOwner(t, "crew_datasources", map[string]any{"action": "delete", "id": src.ID}), src.PasswordRef)
	ms := kernel.Use[*mcp.Service](e.h.Root(), mcp.ServiceKey)
	ref := mcp.SecretRef("fixture", "TOKEN")
	if err := e.creds.Set(ref, secret); err != nil {
		t.Fatal(err)
	}
	_, err = ms.Add(mcp.Server{Name: "fixture", Transport: "stdio", Command: []string{"test"}, Enabled: false, Env: map[string]string{"TOKEN": ref, "LITERAL": secret}})
	if err != nil {
		t.Fatal(err)
	}
	check(e.runAsOwner(t, "crew_settings", map[string]any{"action": "delete", "domain": "mcp", "id": "fixture"}), ref)
}

func TestWebhookRecovery(t *testing.T) {
	e := newCtrlEnv(t)
	c := e.h.Root()
	a, err := e.agents.Create(agent.Spec{Name: "Notifier"})
	if err != nil {
		t.Fatal(err)
	}
	rs := kernel.Use[*routines.Service](c, routines.ServiceKey)
	ws := kernel.Use[*workflows.Service](c, workflows.ServiceKey)
	sched := kernel.Use[*schedule.Service](c, schedule.ServiceKey)
	r, err := rs.Create(routines.Routine{Name: "Arrival", Agent: a.ID(), Prompt: "inspect", Schedule: "webhook"})
	if err != nil {
		t.Fatal(err)
	}
	w, err := ws.Create(workflows.Workflow{Name: "Followup", Trigger: "webhook", Steps: []workflows.Step{{ID: "check", Agent: a.ID(), Prompt: "check"}}})
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ domain, id, job, secret string }{{"routines", r.ID, r.ID, r.Secret}, {"workflows", w.ID, w.Job, w.Secret}} {
		out := e.runAsOwner(t, "crew_settings", map[string]any{"action": "delete", "domain": tc.domain, "id": tc.id})
		b, err := os.ReadFile(filepath.Join(e.root, "control-snapshots.json"))
		if err != nil || strings.Contains(string(b)+out, tc.secret) {
			t.Fatal("webhook secret not protected")
		}
		e.restore(t, out)
		if !sched.CheckSecret(tc.job, tc.secret) {
			t.Fatalf("%s signature changed", tc.domain)
		}
	}
}

func TestRoutinePauseObeysReadOnlyMode(t *testing.T) {
	e := newCtrlEnv(t)
	rs := kernel.Use[*routines.Service](e.h.Root(), routines.ServiceKey)
	r, err := rs.Create(routines.Routine{Name: "Check", Agent: e.primary.Assistant().ID(), Prompt: "check", Schedule: "daily 08:30"})
	if err != nil {
		t.Fatal(err)
	}
	got := e.ownerResult(t, routines.ToolUpdate, map[string]any{"id": r.ID, "enabled": false}, agent.ModeReadOnly)
	if latest, ok := rs.Get(r.ID); !ok || !latest.Enabled || !got.Denied {
		t.Fatalf("read-only pause: %+v", got)
	}
}

func TestOwnerPrimarySettingsPatch(t *testing.T) {
	e := newCtrlEnv(t)
	want := e.primary.CurrentSettings()
	if e.primary.Assistant().Mode() != agent.ModeHost || want.RestrictPrivateDM || !want.AllTeams || want.Review || want.Parallel != 4 {
		t.Fatal("unexpected fresh owner defaults", want)
	}
	// Keep unrelated, non-default values even through the fallback HTTP route.
	want.RestrictPrivateDM, want.Economy, want.Hour, want.TokenLimit = true, true, 21, 831
	if err := e.primary.SetSettings(want); err != nil {
		t.Fatal(err)
	}
	action := func(params any) map[string]any {
		return map[string]any{"domain": "primary", "action": "set", "params": params}
	}
	change := action(map[string]any{"parallel": 3, "review": true})
	if got := e.ownerResult(t, "crew_settings", change, agent.ModeReadOnly); !got.Denied || e.primary.CurrentSettings() != want {
		t.Fatal("read-only mutation", got)
	}
	for _, params := range []any{nil, map[string]any{}, "bad", map[string]any{"review": nil}, map[string]any{"hour": 24}, map[string]any{"parallel": 9}, map[string]any{"review": "true"}, map[string]any{"parallel": 2, "typo": false}, map[string]any{"remote": true}} {
		if got := e.ownerResult(t, "crew_settings", action(params), ""); !got.Result.IsError || e.primary.CurrentSettings() != want {
			t.Fatalf("invalid change %#v: %+v", params, got)
		}
	}
	assertSaved := func(out string) {
		t.Helper()
		var res struct{ Settings primary.Settings }
		if err := json.Unmarshal([]byte(out), &res); err != nil || res.Settings != want || e.primary.CurrentSettings() != want || e.primary.Assistant().Mode() != agent.ModeHost {
			t.Fatalf("wanted %+v, got %s: %v", want, out, err)
		}
	}
	want.Parallel, want.Review = 3, true
	assertSaved(e.runAsOwner(t, "crew_settings", change))
	get := map[string]any{"domain": "primary", "action": "get"}
	assertSaved(e.ownerResult(t, "crew_settings", get, agent.ModeReadOnly).Result.Content)
	e.runAsOwner(t, "crew_api", map[string]any{"method": "POST", "path": "/api/primary", "body": map[string]any{"action": "settings", "settings": map[string]any{"review": false, "hour": 0}}})
	want.Review, want.Hour = false, 0
	assertSaved(e.runAsOwner(t, "crew_settings", get))
}

func TestControlToolsAreDeferred(t *testing.T) {
	e := newCtrlEnv(t)
	lead := e.primary.Assistant()
	for _, name := range []string{
		"crew_agents", "crew_providers", "crew_channels",
		"crew_datasources", "crew_settings", "crew_api", "crew_api_routes",
	} {
		tl, ok := e.tools.Get(lead.ID(), name)
		if !ok {
			t.Fatalf("missing control tool %s", name)
		}
		if tl.Load != tools.LoadDeferred || tl.Group != control.GroupName {
			t.Fatalf("%s: load=%q group=%q, want deferred/%q", name, tl.Load, tl.Group, control.GroupName)
		}
	}
}

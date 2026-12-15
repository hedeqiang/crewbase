package im

import "testing"

func TestPrimaryGroupRequiresExplicitGrants(t *testing.T) {
	cfg := Config{BriefOnly: true, RelayReplies: true, DefaultAgent: "worker",
		PrimaryGroups: []string{"a", "b"}, AllowChats: []string{"a", "b", "c"},
		AllowUsers: []string{"ada", "bob"}, ChatUsers: map[string][]string{"a": {"ada", "eve"}, "b": {"bob"}, "c": {"ada"}}}
	g := &Gateway{provider: "feishu", cfg: cfg}
	if !g.primaryGroup("a", "ada") || !g.primaryGroup("b", "bob") || g.primaryGroup("a", "eve") || g.primaryGroup("a", "bob") || g.primaryGroup("c", "ada") || g.primaryGroup("", "") {
		t.Fatal("membership mismatch")
	}
	for _, revoke := range []func(*Gateway){
		func(g *Gateway) { g.cfg.PrimaryGroups = nil },
		func(g *Gateway) { g.cfg.AllowChats = nil },
		func(g *Gateway) { g.cfg.ChatUsers = nil },
		func(g *Gateway) { g.cfg.AllowUsers = nil },
		func(g *Gateway) { g.cfg.BriefOnly = false },
		func(g *Gateway) { g.cfg.RelayReplies = false },
		func(g *Gateway) { g.cfg.DefaultAgent = "" },
		func(g *Gateway) { g.provider = "telegram" },
	} {
		g := &Gateway{provider: "feishu", cfg: cfg}
		revoke(g)
		if g.primaryGroup("a", "ada") {
			t.Fatal("missing grant did not revoke access")
		}
	}
}

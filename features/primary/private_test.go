package primary

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/hedeqiang/crewbase/core/agent"
	"github.com/hedeqiang/crewbase/features/im"
	"github.com/hedeqiang/crewbase/features/im/imtest"
)

func TestPrivatePairFromDesktop(t *testing.T) {
	for _, mode := range []string{"private", "both"} {
		t.Run(mode, func(t *testing.T) {
			e := imtest.New(t)
			a, err := e.Agents.Create(agent.Spec{Name: "Lead", Primary: true, Owner: "owner"})
			if err != nil {
				t.Fatal(err)
			}
			worker := e.Agent("worker")
			s := &Service{a: a, c: e.Host.Root(), path: filepath.Join(t.TempDir(), "links.json")}
			if err := s.c.Provide(Key, s); err != nil {
				t.Fatal(err)
			}
			tr := imtest.NewFake()
			cfg := im.Config{Name: "lark", ChatMode: mode, PrivateScope: "token", NotifyTarget: "private", RelayReplies: true, RatePerMinute: 6000, StateDir: t.TempDir()}
			if mode == "both" {
				cfg.DefaultAgent, cfg.Channel = worker.ID(), "oc_group"
				cfg.AllowChats = []string{"oc_group"}
				cfg.AllowUsers = []string{"ou_team"}
				cfg.ChatUsers = map[string][]string{"oc_group": {"ou_team"}}
			}
			t.Cleanup(e.Host.Close)
			g, err := im.Start(s.c, "feishu", cfg, func(*im.Gateway) (im.Transport, error) { return tr, nil })
			if err != nil {
				t.Fatal(err)
			}
			tr.Events(t)
			ctx := t.Context()
			if _, err := g.Test(ctx); err == nil {
				t.Fatal("sent before pairing")
			}
			if _, err := s.update(action{Action: "pair", ID: "missing"}); err == nil {
				t.Fatal("paired unavailable bot")
			}
			result, err := s.update(action{Action: "pair", ID: g.Name()})
			if err != nil {
				t.Fatal(err)
			}
			code := result.(map[string]any)["code"].(string)
			if s.PairPrivate("feishu", "token", "oc_dm", "ou_me", code) || s.PairPrivate("lark", "different", "oc_dm", "ou_me", code) || s.Pair(a.PersonalAudience("dm", "lark", "oc_dm", "ou_me"), "lark", code) {
				t.Fatal("another app could redeem the code")
			}
			send := func(user, chat, id, text string, dm bool) {
				g.Message(ctx, im.Inbound{User: im.User{ID: user}, Chat: chat, MessageID: id, Direct: true, Private: dm, Text: text})
			}
			send("ou_team", "oc_group", "m1", "/pair "+code, false)
			send("ou_team", "oc_group", "m2", "@worker /pair "+code, false)
			send("ou_team", "oc_other", "m3", "hello", true)
			if _, ok := worker.Claim(); ok || len(tr.Posts()) != 0 {
				t.Fatal("group command or unpaired DM reached fallback")
			}
			send("ou_me", "oc_dm", "m4", "/pair "+code, true)
			chat, user, id, at := s.PrivateContact("lark", "token")
			if chat != "oc_dm" || user != "ou_me" || id == "" || at.IsZero() {
				t.Fatal("missing private link")
			}
			if _, ready := g.PairingScope(); ready {
				t.Fatal("cannot replace a paired account")
			}
			if ref, err := g.Test(ctx); err != nil || ref.Chat != chat {
				t.Fatal(ref, err)
			}
			send("ou_team", chat, "m5", "intruder", true)
			send(user, "oc_other", "m6", "wrong room", true)
			if _, ok := a.Claim(); ok {
				t.Fatal("DM identity mismatch accepted")
			}
			send(user, chat, "m7", "@worker confidential", true)
			in, ok := a.Claim()
			if !ok || !g.AllowsInput(in) || in.Personal == "" {
				t.Fatal("missing authorized private input")
			}
			if _, ok := worker.Claim(); ok {
				t.Fatal("private request went to group worker")
			}
			send("ou_team", "oc_group", "m8", "hello", false)
			if job, ok := worker.Claim(); ok != (mode == "both") || job.Personal != "" {
				t.Fatal("group access or personal memory mixed up")
			}
			if _, err := s.update(action{Action: "unlink", ID: id}); err != nil {
				t.Fatal(err)
			}
			if g.AllowsInput(in) || s.PairPrivate("lark", "token", chat, user, code) {
				t.Fatal("stale input or code accepted after unlink")
			}
			if _, err := g.Test(ctx); err == nil {
				t.Fatal("notification fell back to a group")
			}
			expired, _ := s.issueCode("lark", "token")
			s.mu.Lock()
			s.expires = time.Now().Add(-time.Second)
			s.mu.Unlock()
			if s.PairPrivate("lark", "token", chat, user, expired) {
				t.Fatal("expired pairing accepted")
			}
			next, _ := s.issueCode("lark", "token")
			if err := s.ForgetPrivate("lark", "token"); err != nil || s.PairPrivate("lark", "token", chat, user, next) {
				t.Fatal("retired app still paired", err)
			}
		})
	}
}

func TestPairCommandsNeverReachDefaultAgent(t *testing.T) {
	for _, mode := range []string{"groups", "legacy-without-relay"} {
		t.Run(mode, func(t *testing.T) {
			e := imtest.New(t)
			a := e.Agent("worker")
			cfg := im.Config{Channel: "oc_group", DefaultAgent: a.ID(), AllowUsers: []string{"ou_team"}, RatePerMinute: 6000}
			if mode == "groups" {
				cfg.ChatMode, cfg.RelayReplies, cfg.AllowChats = mode, true, []string{"oc_group"}
			}
			tr := imtest.NewFake()
			t.Cleanup(e.Host.Close)
			g, err := im.Start(e.Host.Root(), "feishu", cfg, func(*im.Gateway) (im.Transport, error) { return tr, nil })
			if err != nil {
				t.Fatal(err)
			}
			tr.Events(t)
			for _, text := range []string{"/pair secret", "/pair@bot secret", "@worker /pair secret", "/PAIR"} {
				for _, dm := range []bool{true, false} {
					g.Message(t.Context(), im.Inbound{User: im.User{ID: "ou_team"}, Chat: "oc_group", Direct: true, Private: dm, Text: text})
				}
			}
			if _, ok := a.Claim(); ok || len(tr.Posts()) != 0 {
				t.Fatal("command leaked into chat or agent queue")
			}
			g.Message(t.Context(), im.Inbound{User: im.User{ID: "ou_team"}, Chat: "oc_group", MessageID: "m1", Direct: true, Text: "hello"})
			if _, ok := a.Claim(); !ok {
				t.Fatal("ordinary group routing blocked")
			}
		})
	}
}

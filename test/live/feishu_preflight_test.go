//go:build live

package live

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/hedeqiang/crewbase/core/tools"
	"github.com/hedeqiang/crewbase/features/lark"
	"github.com/hedeqiang/crewbase/kernel"
)

// TestFeishuPreflight verifies the current CLI user's login and the bot's
// event check capability. No event consumer starts and no message is sent.
// Missing subscriptions are a deployment finding, not a broken parser.
func TestFeishuPreflight(t *testing.T) {
	binary := os.Getenv("CREWBASE_LARK_CLI")
	if binary == "" {
		t.Skip("set CREWBASE_LARK_CLI to an authenticated lark-cli binary")
	}
	if st, err := os.Stat(binary); err != nil || !st.Mode().IsRegular() {
		t.Fatal("invalid CREWBASE_LARK_CLI")
	}
	h := kernel.NewHost(nil)
	t.Cleanup(h.Close)
	if _, err := h.Load(tools.Plugin, kernel.LoadOptions{}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.Load(lark.Plugin, kernel.LoadOptions{Config: map[string]any{"dir": t.TempDir(), "binary": binary}}); err != nil {
		t.Fatal(err)
	}
	svc := kernel.Use[*lark.Service](h.Root(), lark.ServiceKey)
	ctx, cancel := context.WithTimeout(context.Background(), 35*time.Second)
	defer cancel()
	st, err := svc.Verify(ctx)
	if err != nil || !st.Auth.LoggedIn || st.Auth.Verified == nil || !*st.Auth.Verified || st.Auth.OpenID == "" {
		t.Fatal("CLI user was not verified")
	}
	if st.EventChecks == nil {
		t.Fatal("no bot event checks")
	}
	t.Logf("user grants=%d, message event=%s, card callback=%s", st.Auth.ScopesCount, st.EventChecks.Messages, st.EventChecks.Cards)
	for _, v := range []string{st.EventChecks.Messages, st.EventChecks.Cards} {
		if v != "ready" && v != "missing" && v != "blocked" {
			t.Fatal("unable to check subscriptions")
		}
	}
}

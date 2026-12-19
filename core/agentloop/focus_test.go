package agentloop_test

import (
	"strings"
	"testing"

	"github.com/hedeqiang/crewbase/core/agentloop"
	"github.com/hedeqiang/crewbase/core/llm"
	"github.com/hedeqiang/crewbase/core/session"
)

// A channel message waits in a busy agent's queue while the conversation
// goes on; when its turn comes, the note repeats it at the end.
func TestFocusNote(t *testing.T) {
	st, err := session.NewStore(nil, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ss, _ := st.Create(session.Meta{Kind: "channel", Agents: []string{"rex"}})
	ss.Append(session.TypeUserMessage, "", session.UserMessage{Text: "contrast AA?", From: "Mia", To: "rex", Topic: true, Inputs: map[string]string{"rex": "in2"}})
	if got := agentloop.FocusNote(ss, "rex", "in2"); got != "" {
		t.Fatalf("still the latest: %q", got)
	}
	// rex answers something else meanwhile
	ss.Append(session.TypeAssistantMessage, "rex", session.AssistantMessage{Message: llm.TextMessage(llm.RoleAssistant, "not blocking")})
	got := agentloop.FocusNote(ss, "rex", "in2")
	if !strings.Contains(got, "from Mia opening topic #") || !strings.HasSuffix(got, "\ncontrast AA?") {
		t.Fatalf("%q", got)
	}
	if agentloop.FocusNote(ss, "rex", "missing") != "" {
		t.Fatal("no message for that input")
	}
}

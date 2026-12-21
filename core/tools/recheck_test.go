package tools

import (
	"encoding/json"
	"testing"
)

func TestRecheckRequiresFreshApproval(t *testing.T) {
	for _, tc := range []struct {
		name, args string
		want       Verdict
	}{
		{"bash", `{"command":"go test ./..."}`, Ask},
		{"bash", `{"command":"go test ./...","background":true}`, Deny},
		{"bash", `{"command":"echo anything"}`, Deny},
		{"write_file", `{"path":"report.md"}`, Ask},
		{"write_file", `{"path":"unrelated.md"}`, Deny},
		{"delegate", `{}`, Deny},
		{"send_message", `{}`, Deny},
	} {
		d := &Decision{Call: &Call{Name: tc.name, Args: json.RawMessage(tc.args), Recheck: []string{"test:go test ./...", "file:report.md"}}, Verdict: Allow, Rememberable: true}
		restrictRecheck(d)
		if d.Verdict != tc.want || tc.want == Ask && (!d.HumanRequired || d.Rememberable) {
			t.Fatal(tc, d)
		}
		d.Verdict = Deny
		restrictRecheck(d)
		if d.Verdict != Deny {
			t.Fatal("denial bypassed")
		}
	}
}

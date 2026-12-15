package webhooks_test

import (
	"testing"

	"github.com/hedeqiang/crewbase/features/routines"
	"github.com/hedeqiang/crewbase/features/webhooks"
	"github.com/hedeqiang/crewbase/features/webhooks/verifiers"
)

func TestGitHubReplayWithNewDeliveryIDIsDuplicate(t *testing.T) {
	r := setup(t)
	rt, err := r.rt.Create(routines.Routine{Name: "deploy on push", Agent: "dev", Prompt: "Deploy.", Schedule: "webhook"})
	if err != nil {
		t.Fatal(err)
	}
	secret := "gh-secret-123"
	e, _, err := r.s.SaveEndpoint("", "", "person:owner", webhooks.EndpointInput{
		Provider: ptr(verifiers.GitHub), Secret: &secret, Events: &[]string{"push"},
		Targets: &[]webhooks.Target{{Kind: "routine", ID: rt.ID}},
	})
	if err != nil {
		t.Fatal(err)
	}
	u := r.base + "/api/webhooks/ingest/" + e.ID
	body := []byte(`{"ref":"refs/heads/main","repository":{"full_name":"acme/api"}}`)
	sig := ghSig(secret, body) // captured once
	accepted := 0
	for _, id := range []string{"d-1", "d-1", "attacker-2", "attacker-3"} {
		_, out := post(t, u, body, map[string]string{"X-Hub-Signature-256": sig, "X-GitHub-Event": "push", "X-GitHub-Delivery": id})
		t.Logf("delivery %s -> %v", id, out["status"])
		if out["status"] == webhooks.StAccepted {
			accepted++
		}
	}
	if accepted > 1 {
		t.Errorf("one signed GitHub request triggered the routine %d times by changing the unsigned X-GitHub-Delivery header", accepted)
	}
}

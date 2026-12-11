package credentials_test

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/hedeqiang/crewbase/capabilities/credentials"
)

func TestTrackedSecretsPrunedAfterRotation(t *testing.T) {
	s := credentials.New()
	s.SetRetireGrace(50 * time.Millisecond)
	v0 := s.SecretsVersion()

	if err := s.Set("mem:tok", "old-token-value-1"); err != nil {
		t.Fatal(err)
	}
	v1 := s.SecretsVersion()
	if v1 == v0 {
		t.Fatal("version must bump when a secret is tracked")
	}
	// re-resolving the same value changes nothing
	if _, err := s.Resolve(context.Background(), "mem:tok"); err != nil {
		t.Fatal(err)
	}
	if s.SecretsVersion() != v1 {
		t.Fatal("version bumped without a change")
	}

	// a refresh replaces the value: the old one is still scrubbed during
	// the grace period (in-flight output), then dropped
	err := s.RefreshLocked("mem:tok", func(old string) (string, error) { return "new-token-value-2", nil })
	if err != nil {
		t.Fatal(err)
	}
	got := s.Secrets()
	if !slices.Contains(got, "old-token-value-1") || !slices.Contains(got, "new-token-value-2") {
		t.Fatalf("within grace both values are tracked: %v", got)
	}
	v2 := s.SecretsVersion()
	time.Sleep(80 * time.Millisecond)
	if s.SecretsVersion() == v2 {
		t.Fatal("version must bump when a retired value expires")
	}
	got = s.Secrets()
	if slices.Contains(got, "old-token-value-1") || !slices.Contains(got, "new-token-value-2") {
		t.Fatalf("after grace only the current value is tracked: %v", got)
	}

	// delete retires the current value too
	if err := s.Delete("mem:tok"); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(s.Secrets(), "new-token-value-2") {
		t.Fatal("deleted value is scrubbed during grace")
	}
	time.Sleep(80 * time.Millisecond)
	if got := s.Secrets(); len(got) != 0 {
		t.Fatalf("deleted value pruned after grace: %v", got)
	}
}

func TestTrackedJSONSecretsFollowTheirRef(t *testing.T) {
	s := credentials.New()
	s.SetRetireGrace(time.Millisecond)
	if err := s.Set("mem:oauth", `{"access_token":"access-aaaaaa","refresh_token":"refresh-bbbbbb"}`); err != nil {
		t.Fatal(err)
	}
	if got := s.Secrets(); !slices.Contains(got, "access-aaaaaa") || !slices.Contains(got, "refresh-bbbbbb") {
		t.Fatal(got)
	}
	if err := s.Set("mem:oauth", `{"access_token":"access-cccccc","refresh_token":"refresh-bbbbbb"}`); err != nil {
		t.Fatal(err)
	}
	time.Sleep(10 * time.Millisecond)
	got := s.Secrets()
	if slices.Contains(got, "access-aaaaaa") {
		t.Fatalf("rotated access token still tracked: %v", got)
	}
	if !slices.Contains(got, "access-cccccc") || !slices.Contains(got, "refresh-bbbbbb") {
		t.Fatalf("current values must stay tracked: %v", got)
	}
	// pinned values (Track) are never pruned
	s.Track("pinned-secret-x")
	if err := s.Delete("mem:oauth"); err != nil {
		t.Fatal(err)
	}
	time.Sleep(10 * time.Millisecond)
	if got := s.Secrets(); len(got) != 1 || got[0] != "pinned-secret-x" {
		t.Fatal(got)
	}
}

package control

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestScrubSecretsCoversJSONEscapedForms(t *testing.T) {
	secret := `p@ss&<>"secret`
	payload, err := json.MarshalIndent(map[string]any{"token": secret}, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	scrubbed := scrubSecrets(string(payload), []string{secret})
	if strings.Contains(scrubbed, `\u0026`) || strings.Contains(scrubbed, `\u003c`) || strings.Contains(scrubbed, `p@ss`) {
		t.Fatalf("JSON-escaped secret leaked after scrubSecrets: %s", scrubbed)
	}
	if !strings.Contains(scrubbed, "[REDACTED]") {
		t.Fatalf("expected [REDACTED] in output: %s", scrubbed)
	}
}

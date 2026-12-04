package kernel

import (
	"testing"

	"gopkg.in/yaml.v3"
)

func TestPatchMergesConfig(t *testing.T) {
	base := []Entry{{ID: "relay", Name: "@x/relay", Config: map[string]any{"dir": "/data", "a": 1}, Disabled: true}}
	// Patching config without setting Disabled preserves base Disabled=true.
	out := ApplyPatch(base, []Entry{{ID: "relay", Config: map[string]any{"url": "https://r", "a": 2}}})
	if out[0].Name != "@x/relay" || !out[0].Disabled || out[0].Config["dir"] != "/data" || out[0].Config["url"] != "https://r" || out[0].Config["a"] != 2 {
		t.Fatalf("merge should preserve disabled: %+v", out[0])
	}
	if base[0].Config["url"] != nil {
		t.Fatal("base mutated")
	}
	// a name replaces the whole entry
	out = ApplyPatch(base, []Entry{{ID: "relay", Name: "@y/relay", Config: map[string]any{"url": "u"}}})
	if out[0].Name != "@y/relay" || out[0].Config["dir"] != nil {
		t.Fatalf("replace: %+v", out[0])
	}
	// explicitly setting disabled=false enables a disabled entry
	out = ApplyPatch(base, []Entry{Entry{ID: "relay"}.WithDisabled(false)})
	if out[0].Disabled || out[0].Config["dir"] != "/data" {
		t.Fatalf("toggle with WithDisabled(false): %+v", out[0])
	}
	// YAML patch without disabled preserves base Disabled=true
	var yamlPatch []Entry
	if err := yaml.Unmarshal([]byte("- id: relay\n  config:\n    url: https://r\n"), &yamlPatch); err != nil {
		t.Fatal(err)
	}
	out = ApplyPatch(base, yamlPatch)
	if !out[0].Disabled || out[0].Config["url"] != "https://r" {
		t.Fatalf("yaml config-only patch should preserve disabled: %+v", out[0])
	}
	// YAML patch with explicit disabled: false enables it
	yamlPatch = nil
	if err := yaml.Unmarshal([]byte("- id: relay\n  disabled: false\n  config:\n    url: https://r\n"), &yamlPatch); err != nil {
		t.Fatal(err)
	}
	out = ApplyPatch(base, yamlPatch)
	if out[0].Disabled || out[0].Config["url"] != "https://r" {
		t.Fatalf("yaml explicit disabled:false should enable: %+v", out[0])
	}
}

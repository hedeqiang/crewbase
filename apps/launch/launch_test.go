package launch

import "testing"

func TestSubstitutePreservesNilInSlice(t *testing.T) {
	in := map[string]any{
		"dir":  "${root}/data",
		"list": []any{"${root}/a", nil, "b"},
		"none": nil,
	}
	out := substitute(in, "/tmp/root").(map[string]any)
	if out["dir"] != "/tmp/root/data" {
		t.Fatalf("dir = %v", out["dir"])
	}
	if out["none"] != nil {
		t.Fatalf("none = %#v, want nil", out["none"])
	}
	list := out["list"].([]any)
	if len(list) != 3 || list[0] != "/tmp/root/a" || list[1] != nil || list[2] != "b" {
		t.Fatalf("list = %#v", list)
	}
}

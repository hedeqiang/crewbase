package main

import "testing"

func TestBaseURL(t *testing.T) {
	for in, want := range map[string]string{
		"127.0.0.1:7799":          "http://127.0.0.1:7799",
		"localhost:7799/":         "http://localhost:7799",
		":7799":                   "http://127.0.0.1:7799",
		"http://127.0.0.1:7788":   "http://127.0.0.1:7788",
		"https://crew.example/x/": "https://crew.example/x",
	} {
		if got := baseURL(in); got != want {
			t.Errorf("%q = %q, want %q", in, got, want)
		}
	}
}

// A malformed address is an error, not a crash.
func TestBadAddressIsReported(t *testing.T) {
	old := addr
	t.Cleanup(func() { addr = old })
	addr = baseURL("bad host\x7f")
	if err := call("GET", "/api/health", nil, nil); err == nil {
		t.Fatal("no error")
	}
	if err := chat([]string{"a", "hi"}); err == nil {
		t.Fatal("no error")
	}
}

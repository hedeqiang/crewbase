package main

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"

	"testing"
)

func TestMachineOrigin(t *testing.T) {
	for _, input := range []string{"https://crew.example.org", "http://127.0.0.1:17888", "http://[::1]:7788"} {
		if got, err := machineOrigin(input + "/"); err != nil || got != input {
			t.Error(input, got, err)
		}
	}
	for _, input := range []string{"http://example.org", "https://u:p@host", "https://host/x", "https://host/?token=1", "file:///tmp", "https://host/#abc", "http://localhost.example.org"} {
		if _, err := machineOrigin(input); err == nil {
			t.Errorf("accepted %q", input)
		}
	}
}

func TestMachineProbe(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "" || r.URL.RawQuery != "" {
			t.Error("probe sent credentials")
		}
		if r.URL.Path == "/redirect/api/health" {
			http.Redirect(w, r, "/api/health", 302)
			return
		}
		if r.URL.Path == "/api/health" {
			w.WriteHeader(401)
			fmt.Fprint(w, `{"error":{"code":"unauthorized"}}`)
		}
	}))
	defer srv.Close()
	if !machineReady(context.Background(), srv.URL) || machineReady(context.Background(), srv.URL+"/redirect") || machineReady(context.Background(), srv.URL+"/other") {
		t.Fatal("expected only a direct gateway challenge")
	}
}

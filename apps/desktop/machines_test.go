package main

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
)

func TestMachineSSHArgs(t *testing.T) {
	m := Machine{Kind: "ssh", Address: "dev@build-box", Service: 7788}
	args, err := m.sshArgs(19222)
	if err != nil {
		t.Fatal(err)
	}
	for _, flag := range []string{"-NT", "StrictHostKeyChecking=yes", "BatchMode=yes", "ExitOnForwardFailure=yes", "127.0.0.1:19222:127.0.0.1:7788"} {
		if !slices.Contains(args, flag) {
			t.Fatalf("missing %s in %v", flag, args)
		}
	}
	if slices.Contains(args, "-p") || !slices.Equal(args[len(args)-2:], []string{"--", m.Address}) {
		t.Fatal(args)
	}
	m.Port = 2202
	if args, err = m.sshArgs(19222); err != nil || !slices.Contains(args, "2202") {
		t.Fatal(args, err)
	}
	for _, bad := range []string{"", "-V", "user@-p", "a@a@b", "a b", "host\nother", "name:password@host", "https://example.com", "a/b"} {
		m.Address = bad
		if _, err := m.sshArgs(19222); err == nil {
			t.Errorf("accepted %q", bad)
		}
	}
	m.Address = "build-box"
	m.Service = 65536
	if _, err := m.sshArgs(19222); err == nil {
		t.Error("accepted out-of-range port")
	}
}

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

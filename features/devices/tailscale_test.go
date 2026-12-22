package devices

import (
	"context"
	"encoding/json"
	"errors"
	"os/exec"
	"strings"
	"testing"
)

const (
	testNode = `{"BackendState":"Running","Self":{"DNSName":"desk.example.ts.net."},"CertDomains":["desk.example.ts.net"],"AuthURL":"private","User":{"1":{"LoginName":"hidden"}}}`
	testAddr = "127.0.0.1:23879"
	testURL  = "https://desk.example.ts.net"
	testWeb  = `{"TCP":{"443":{"HTTPS":true}},"Web":{"desk.example.ts.net:443":{"Handlers":{"/":{"Proxy":"http://127.0.0.1:23879"}}}}}`
)

func TestTailscaleStatus(t *testing.T) {
	for _, tc := range []struct {
		name, node, config, state, url string
		disable                        bool
	}{
		{"not installed", "", "", "missing", "", false},
		{"stopped with stale DNS", strings.Replace(testNode, "Running", "Stopped", 1), "", "stopped", "", false},
		{"login", `{"BackendState":"NeedsLogin"}`, "", "login", "", false},
		{"malformed DNS", strings.Replace(testNode, "desk.", "fake/path#", 1), "", "dns", "", false},
		{"certificates off", `{"BackendState":"Running","Self":{"DNSName":"desk.example.ts.net."}}`, "{}", "https", "", false},
		{"malformed response", testNode, "null", "unavailable", "", false},
		{"idle", testNode, "{}", "available", testURL, false},
		{"active", testNode, testWeb, "ready", testURL, true},
		{"alternate port", testNode, strings.ReplaceAll(testWeb, "443", "9443"), "ready", testURL + ":9443", true},
		{"different proxy", testNode, strings.Replace(testWeb, "23879", "7788", 1), "available", testURL + ":8443", false},
		{"http only", testNode, strings.Replace(testWeb, "HTTPS", "HTTP", 1), "available", testURL + ":8443", false},
		{"shared root", testNode, strings.Replace(testWeb, `"Handlers":{`, `"Handlers":{"/other/":{"Path":"/srv"},`, 1), "ready", testURL, false},
		{"busy ports", testNode, `{"Foreground":{"one":{"TCP":{"443":{"HTTPS":true}}}},"TCP":{"8443":{"HTTPS":true}}}`, "conflict", "", false},
		{"public", testNode, `{"AllowFunnel":{"desk.example.ts.net:443":true},` + testWeb[1:], "public", "", false},
		{"funnel on an unused port", testNode, `{"AllowFunnel":{"desk.example.ts.net:443":true}}`, "available", testURL + ":8443", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			run := tailCLI(func(_ context.Context, args ...string) ([]byte, error) {
				switch strings.Join(args, " ") {
				case "status --json --peers=false":
					if tc.node == "" {
						return nil, exec.ErrNotFound
					}
					return []byte(tc.node), nil
				case "serve status --json":
					if tc.config != "" {
						return []byte(tc.config), nil
					}
				}
				t.Fatalf("unexpected CLI call %v", args)
				return nil, nil
			})
			got := run.status(t.Context(), testAddr)
			if got.State != tc.state || got.URL != tc.url || got.CanDisable != tc.disable {
				t.Fatalf("%+v", got)
			}
			out, _ := json.Marshal(got)
			if strings.Contains(string(out), "hidden") || strings.Contains(string(out), "private") || strings.Contains(string(out), testAddr) {
				t.Fatalf("unexpected data %s", out)
			}
		})
	}
}

func TestTailscaleChangesOnlyTheDisplayedMapping(t *testing.T) {
	cfg := "{}"
	changes := 0
	run := tailCLI(func(_ context.Context, args ...string) ([]byte, error) {
		switch strings.Join(args, " ") {
		case "status --json --peers=false":
			return []byte(testNode), nil
		case "serve status --json":
			return []byte(cfg), nil
		case "serve --bg --https=443 http://127.0.0.1:23879":
			cfg = testWeb
		case "serve --bg --https=443 http://127.0.0.1:23879 off":
			cfg = "{}"
		default:
			t.Fatalf("unexpected change %v", args)
		}
		changes++
		return nil, nil
	})
	ctx := t.Context()
	if got := run.status(ctx, "0.0.0.0:7788"); got.State != "unsupported" {
		t.Fatal(got)
	}
	if _, err := run.change(ctx, testAddr, "enable", "https://other.example.ts.net"); err == nil {
		t.Fatal("accepted stale node")
	}
	if got, err := run.change(ctx, testAddr, "enable", testURL); err != nil || got.State != "ready" {
		t.Fatal(got, err)
	}
	if _, err := run.change(ctx, testAddr, "enable", testURL); err == nil {
		t.Fatal("overwrote active mapping")
	}
	if _, err := run.change(ctx, "127.0.0.1:9000", "disable", testURL); err == nil {
		t.Fatal("removed another proxy")
	}
	if got, err := run.change(ctx, testAddr, "disable", testURL); err != nil || got.State != "available" {
		t.Fatal(got, err)
	}
	if changes != 2 {
		t.Fatalf("got %d mutations", changes)
	}
}

func TestTailscaleRequiresReadback(t *testing.T) {
	run := tailCLI(func(_ context.Context, args ...string) ([]byte, error) {
		if args[0] == "status" {
			return []byte(testNode), nil
		}
		if args[1] == "status" {
			return []byte("{}"), nil
		}
		return nil, nil // command returned successfully but the daemon did not apply the mapping
	})
	if _, err := run.change(t.Context(), testAddr, "enable", testURL); err == nil {
		t.Fatal("reported success without mapping")
	}
	fail := tailCLI(func(context.Context, ...string) ([]byte, error) { return nil, errors.New("private credentials") })
	if got := fail.status(t.Context(), testAddr); got.State != "unavailable" || got.URL != "" {
		t.Fatal(got)
	}
}

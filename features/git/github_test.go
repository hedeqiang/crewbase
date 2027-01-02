package git

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/hedeqiang/crewbase/internal/netproxy"
	"github.com/hedeqiang/crewbase/providers/gitcli"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestGitHubRESTPagination(t *testing.T) {
	t.Parallel()
	var pages atomic.Int32
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "token test-pat" {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"message":"Bad credentials"}`))
			return
		}
		if r.Header.Get("X-GitHub-Api-Version") != "2022-11-28" {
			t.Errorf("missing api version header: %q", r.Header.Get("X-GitHub-Api-Version"))
		}
		w.Header().Set("Content-Type", "application/json")
		page := r.URL.Query().Get("page")
		pages.Add(1)
		switch page {
		case "", "1":
			w.Header().Set("Link", fmt.Sprintf(`<%s%s?per_page=100&page=2>; rel="next", <%s%s?per_page=100&page=2>; rel="last"`, srv.URL, r.URL.Path, srv.URL, r.URL.Path))
			_ = json.NewEncoder(w).Encode([]ghFile{
				{Filename: "a.go", Status: "modified", Additions: 3},
				{Filename: "b.go", Status: "added", Additions: 10},
			})
		case "2":
			// Include an evil cross-origin rel="next" to verify it is ignored.
			w.Header().Set("Link", `<https://evil.example/steal?page=3>; rel="next"`)
			_ = json.NewEncoder(w).Encode([]ghFile{
				{Filename: "c.go", Status: "removed", Deletions: 2},
			})
		default:
			t.Fatalf("unexpected page %q", page)
		}
	}))
	t.Cleanup(srv.Close)

	c := &ghClient{
		host: "github.com",
		repo: gitcli.Remote{Host: "github.com", Owner: "acme", Repo: "api"},
		restCfg: &ghRESTConfig{
			BaseURL:   srv.URL,
			AuthToken: "test-pat",
			Transport: srv.Client().Transport,
		},
	}

	files, err := c.prFiles(context.Background(), 42)
	if err != nil {
		t.Fatalf("prFiles: %v", err)
	}
	if pages.Load() != 2 {
		t.Fatalf("expected 2 pages fetched, got %d", pages.Load())
	}
	if len(files) != 3 || files[0].Filename != "a.go" || files[2].Filename != "c.go" {
		t.Fatalf("unexpected paginated files: %+v", files)
	}
}

func TestGitHubRESTPaginationCycleGuard(t *testing.T) {
	t.Parallel()
	var reqs atomic.Int32
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reqs.Add(1)
		w.Header().Set("Content-Type", "application/json")
		page := r.URL.Query().Get("page")
		switch page {
		case "":
			w.Header().Set("Link", fmt.Sprintf(`<%s%s?per_page=100&page=2>; rel="next"`, srv.URL, r.URL.Path))
			_ = json.NewEncoder(w).Encode([]ghFile{{Filename: "p1.go"}})
		case "2":
			// Cycle back to the initial page URL.
			w.Header().Set("Link", fmt.Sprintf(`<%s%s?per_page=100>; rel="next"`, srv.URL, r.URL.Path))
			_ = json.NewEncoder(w).Encode([]ghFile{{Filename: "p2.go"}})
		default:
			t.Fatalf("unexpected cycle request %s", r.URL.String())
		}
	}))
	t.Cleanup(srv.Close)

	c := &ghClient{
		host: "github.com",
		repo: gitcli.Remote{Host: "github.com", Owner: "acme", Repo: "api"},
		restCfg: &ghRESTConfig{
			BaseURL:   srv.URL,
			AuthToken: "tok",
			Transport: srv.Client().Transport,
		},
	}

	files, err := c.prFiles(context.Background(), 42)
	if err != nil {
		t.Fatalf("prFiles: %v", err)
	}
	if reqs.Load() != 2 || len(files) != 2 {
		t.Fatalf("expected cycle stopped at 2 pages, reqs=%d files=%+v", reqs.Load(), files)
	}
}

func TestGitHubRESTErrorCodes(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name       string
		status     int
		ct         string
		body       string
		wantSubstr string
	}{
		{
			name:       "401 unauthorized",
			status:     http.StatusUnauthorized,
			ct:         "application/json; charset=utf-8",
			body:       `{"message":"Bad credentials"}`,
			wantSubstr: "Bad credentials",
		},
		{
			name:       "403 rate limit",
			status:     http.StatusForbidden,
			ct:         "application/json",
			body:       `{"message":"API rate limit exceeded"}`,
			wantSubstr: "rate limit",
		},
		{
			name:       "404 not found",
			status:     http.StatusNotFound,
			ct:         "application/json",
			body:       `{"message":"Not Found"}`,
			wantSubstr: "Not Found",
		},
		{
			name:       "422 validation errors",
			status:     http.StatusUnprocessableEntity,
			ct:         "application/json",
			body:       `{"message":"Validation Failed","errors":[{"resource":"PullRequest","field":"head","code":"invalid"}]}`,
			wantSubstr: "PullRequest.head is invalid",
		},
		{
			name:       "502 plain text gateway error",
			status:     http.StatusBadGateway,
			ct:         "text/plain",
			body:       "upstream down",
			wantSubstr: "502",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", tc.ct)
				w.WriteHeader(tc.status)
				_, _ = io.WriteString(w, tc.body)
			}))
			t.Cleanup(srv.Close)

			c := &ghClient{
				host: "github.com",
				repo: gitcli.Remote{Host: "github.com", Owner: "acme", Repo: "api"},
				restCfg: &ghRESTConfig{
					BaseURL:   srv.URL,
					AuthToken: "tok",
					Transport: srv.Client().Transport,
				},
			}
			_, err := c.getPR(context.Background(), 99)
			var ge *GHError
			if !errors.As(err, &ge) {
				t.Fatalf("expected *GHError, got %T (%v)", err, err)
			}
			if ge.Status != tc.status || !strings.Contains(ge.Msg, tc.wantSubstr) {
				t.Fatalf("GHError = %+v, want status=%d msg containing %q", ge, tc.status, tc.wantSubstr)
			}
		})
	}
}

type nilRequestRoundTripper struct{}

func (nilRequestRoundTripper) RoundTrip(*http.Request) (*http.Response, error) {
	return &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Link": []string{`<https://api.github.com/next>; rel="next"`}},
		Body:       io.NopCloser(strings.NewReader(`{"ok":true}`)),
		Request:    nil,
	}, nil
}

// B-33: doRaw must not panic when a custom RoundTripper returns resp.Request == nil.
func TestGitHubDoRawNilRespRequest(t *testing.T) {
	c := &ghClient{
		host: "github.com",
		repo: gitcli.Remote{Host: "github.com", Owner: "acme", Repo: "api"},
		restCfg: &ghRESTConfig{
			BaseURL:   "https://api.github.com",
			AuthToken: "tok",
			Transport: nilRequestRoundTripper{},
		},
	}
	b, reqURL, _, err := c.doRaw(context.Background(), http.MethodGet, "/repos/acme/api", nil)
	if err != nil {
		t.Fatalf("doRaw with nil resp.Request failed: %v", err)
	}
	if reqURL != "" || string(b) != `{"ok":true}` {
		t.Fatalf("unexpected result: reqURL=%q body=%q", reqURL, string(b))
	}
}

func TestGitHubRESTHostRoutingAndGHE(t *testing.T) {
	t.Parallel()
	cases := []struct {
		host     string
		wantHost string
		wantPath string
	}{
		{"github.com", "api.github.com", "/repos/acme/api/pulls/7"},
		{"ghe.corp.internal", "ghe.corp.internal", "/api/v3/repos/acme/api/pulls/7"},
	}

	for _, tc := range cases {
		t.Run(tc.host, func(t *testing.T) {
			t.Parallel()
			var gotHost, gotPath, gotAuth string
			rt := roundTripFunc(func(r *http.Request) (*http.Response, error) {
				gotHost = r.URL.Host
				gotPath = r.URL.Path
				gotAuth = r.Header.Get("Authorization")
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     http.Header{"Content-Type": []string{"application/json"}},
					Body:       io.NopCloser(strings.NewReader(`{"number":7,"title":"GHE PR","state":"open"}`)),
					Request:    r,
				}, nil
			})
			c := &ghClient{
				host: tc.host,
				repo: gitcli.Remote{Host: tc.host, Owner: "acme", Repo: "api"},
				restCfg: &ghRESTConfig{
					AuthToken: "ghe-tok",
					Transport: rt,
				},
			}
			pr, err := c.getPR(context.Background(), 7)
			if err != nil {
				t.Fatalf("getPR: %v", err)
			}
			if pr.Number != 7 || gotHost != tc.wantHost || gotPath != tc.wantPath || gotAuth != "token ghe-tok" {
				t.Fatalf("got host=%q path=%q auth=%q pr=%+v", gotHost, gotPath, gotAuth, pr)
			}
		})
	}
}

func TestGitHubAuthEnvAndProxy(t *testing.T) {
	// Not parallel because it mutates env and netproxy.
	t.Setenv("GH_TOKEN", "env-token-123")
	t.Setenv("GH_ENTERPRISE_TOKEN", "ghe-token-456")

	if got := probeGHReach("github.com"); got != "ok" {
		t.Fatalf("probeGHReach(github.com) with GH_TOKEN = %q, want ok", got)
	}
	if got := probeGHReach("ghe.example.org"); got != "ok" {
		t.Fatalf("probeGHReach(ghe.example.org) with GH_ENTERPRISE_TOKEN = %q, want ok", got)
	}

	// Verify go-gh RESTClient honors Crewbase's netproxy via http.DefaultTransport.
	var proxied atomic.Bool
	proxySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		proxied.Store(true)
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"login":"proxy-user"}`)
	}))
	t.Cleanup(proxySrv.Close)

	pu, _ := url.Parse(proxySrv.URL)
	port, _ := strconv.Atoi(pu.Port())
	netproxy.Set(&netproxy.Proxy{Type: netproxy.HTTP, Host: pu.Hostname(), Port: port})
	t.Cleanup(func() { netproxy.Set(nil) })

	c := &ghClient{
		host: "github.example.test",
		repo: gitcli.Remote{Host: "github.example.test", Owner: "acme", Repo: "api"},
		restCfg: &ghRESTConfig{
			// Plain HTTP target goes through HTTP proxy directly without CONNECT TLS.
			BaseURL:   "http://github.example.test",
			AuthToken: "proxy-tok",
		},
	}
	login, err := c.me(context.Background())
	if err != nil {
		t.Fatalf("me through netproxy: %v", err)
	}
	if !proxied.Load() || login != "proxy-user" {
		t.Fatalf("expected request through netproxy, proxied=%v login=%q", proxied.Load(), login)
	}
}

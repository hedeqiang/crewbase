package git

// GitHub REST v3 client (github.com and GitHub Enterprise Server) built on
// GitHub's official go-gh/v2 SDK (pkg/api + pkg/auth). It reuses the user's
// local gh login (hosts.yml, system keyring, GH_TOKEN / GH_ENTERPRISE_TOKEN)
// and routes outbound HTTP requests through Crewbase's netproxy without
// spawning a `gh api` subprocess on every call. Tests can inject a mock HTTP
// RoundTripper / baseURL via Service.ghRESTFor (or legacy Service.ghCallFor).

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/cli/go-gh/v2/pkg/api"
	"github.com/cli/go-gh/v2/pkg/auth"
	"golang.org/x/sync/singleflight"

	// Importing netproxy points http.DefaultTransport.Proxy at netproxy.Func,
	// so go-gh's RESTClient automatically honors Settings › 网络代理.
	_ "github.com/hedeqiang/crewbase/internal/netproxy"
	"github.com/hedeqiang/crewbase/providers/gitcli"
)

const (
	ghMaxResponseBytes = 16 << 20
	ghMaxPages         = 10
)

// ghCall answers one REST request (path from the API root): the HTTP
// status and the body. Retained as a lightweight test hook.
type ghCall func(ctx context.Context, method, path string, body []byte) (int, []byte, error)

// ghRESTConfig customizes the go-gh REST client (used by tests to inject a
// mock HTTP transport and/or httptest.Server baseURL).
type ghRESTConfig struct {
	BaseURL   string
	AuthToken string
	Transport http.RoundTripper
	Headers   map[string]string
}

type ghClient struct {
	host    string
	repo    gitcli.Remote
	call    ghCall
	restCfg *ghRESTConfig

	restOnce sync.Once
	rest     *api.RESTClient
	baseURL  string
	restErr  error
}

// GHError is an error answer from GitHub.
type GHError struct {
	Status int
	Msg    string
}

func (e *GHError) Error() string { return fmt.Sprintf("GitHub %d: %s", e.Status, e.Msg) }

// ghUser is a user (or bot) on GitHub.
type ghUser struct {
	Login string `json:"login"`
	Type  string `json:"type,omitempty"`
}

type ghRef struct {
	Ref  string `json:"ref"`
	SHA  string `json:"sha"`
	Repo *struct {
		FullName string `json:"full_name"`
	} `json:"repo"`
}

// ghPR is a pull request as GitHub returns it.
type ghPR struct {
	Number         int       `json:"number"`
	Title          string    `json:"title"`
	Body           string    `json:"body"`
	State          string    `json:"state"` // open | closed
	Draft          bool      `json:"draft"`
	Merged         bool      `json:"merged"`
	Mergeable      *bool     `json:"mergeable"`
	MergeableState string    `json:"mergeable_state"`
	HTMLURL        string    `json:"html_url"`
	User           ghUser    `json:"user"`
	Head           ghRef     `json:"head"`
	Base           ghRef     `json:"base"`
	Additions      int       `json:"additions"`
	Deletions      int       `json:"deletions"`
	ChangedFiles   int       `json:"changed_files"`
	Comments       int       `json:"comments"`
	ReviewComments int       `json:"review_comments"`
	CreatedAt      time.Time `json:"created_at"`
	UpdatedAt      time.Time `json:"updated_at"`
	MergeCommitSHA string    `json:"merge_commit_sha"`
}

// Fork reports whether the PR comes from another repository.
func (p ghPR) Fork() bool {
	return p.Head.Repo == nil || p.Base.Repo == nil || !strings.EqualFold(p.Head.Repo.FullName, p.Base.Repo.FullName)
}

type ghCheckRun struct {
	ID         int64  `json:"id"`
	Name       string `json:"name"`
	Status     string `json:"status"`     // queued | in_progress | completed
	Conclusion string `json:"conclusion"` // success | failure | timed_out | cancelled | skipped | neutral | action_required
	HTMLURL    string `json:"html_url"`
	Output     struct {
		Title       string `json:"title"`
		Summary     string `json:"summary"`
		Annotations int    `json:"annotations_count"`
	} `json:"output"`
}

type ghAnnotation struct {
	Path      string `json:"path"`
	StartLine int    `json:"start_line"`
	EndLine   int    `json:"end_line"`
	Level     string `json:"annotation_level"` // notice | warning | failure
	Message   string `json:"message"`
	Title     string `json:"title"`
}

type ghStatus struct {
	State       string `json:"state"` // success | pending | failure | error
	Context     string `json:"context"`
	Description string `json:"description"`
	TargetURL   string `json:"target_url"`
}

type ghReview struct {
	ID          int64     `json:"id"`
	User        ghUser    `json:"user"`
	State       string    `json:"state"` // APPROVED | CHANGES_REQUESTED | COMMENTED | DISMISSED
	Body        string    `json:"body"`
	CommitID    string    `json:"commit_id"`
	SubmittedAt time.Time `json:"submitted_at"`
	HTMLURL     string    `json:"html_url"`
}

type ghReviewComment struct {
	ID       int64     `json:"id"`
	ReviewID int64     `json:"pull_request_review_id"`
	User     ghUser    `json:"user"`
	Path     string    `json:"path"`
	Line     int       `json:"line"`
	Side     string    `json:"side"` // LEFT | RIGHT
	Body     string    `json:"body"`
	Created  time.Time `json:"created_at"`
	HTMLURL  string    `json:"html_url"`
}

type ghFile struct {
	Filename  string `json:"filename"`
	Status    string `json:"status"`
	Additions int    `json:"additions"`
	Deletions int    `json:"deletions"`
}

// ErrNoGH: the GitHub CLI is not installed on this machine (and no token env is set).
var ErrNoGH = errors.New("the GitHub CLI (gh) is not installed: install it (https://cli.github.com) and run gh auth login")

// ghLoginError: gh is not signed in to the host.
type ghLoginError struct{ host string }

func (e *ghLoginError) Error() string {
	return fmt.Sprintf("gh is not signed in to %s: run gh auth login --hostname %s", e.host, e.host)
}

func hasGHBinary() bool {
	if p := strings.TrimSpace(os.Getenv("GH_PATH")); p != "" {
		_, err := os.Stat(p)
		return err == nil
	}
	_, err := exec.LookPath("gh")
	return err == nil
}

func (c *ghClient) ensureREST() (*api.RESTClient, error) {
	c.restOnce.Do(func() {
		host := c.host
		if host == "" {
			host = "github.com"
		}
		headers := map[string]string{
			"Accept":               "application/vnd.github+json",
			"X-GitHub-Api-Version": "2022-11-28",
		}
		opts := api.ClientOptions{
			Host:         host,
			Timeout:      30 * time.Second,
			Headers:      headers,
			LogIgnoreEnv: true,
		}
		if c.restCfg != nil {
			c.baseURL = strings.TrimRight(c.restCfg.BaseURL, "/")
			opts.AuthToken = c.restCfg.AuthToken
			opts.Transport = c.restCfg.Transport
			for k, v := range c.restCfg.Headers {
				headers[k] = v
			}
			// When tests point BaseURL at an httptest server (127.0.0.1), set
			// Host to match so go-gh's domain guard attaches Authorization.
			if c.baseURL != "" {
				if u, err := url.Parse(c.baseURL); err == nil && u.Hostname() != "" {
					opts.Host = u.Hostname()
				}
			}
		} else {
			tok, _ := auth.TokenForHost(host)
			if tok == "" {
				if !hasGHBinary() {
					c.restErr = ErrNoGH
					return
				}
				c.restErr = &ghLoginError{host: host}
				return
			}
			opts.AuthToken = tok
		}
		c.rest, c.restErr = api.NewRESTClient(opts)
	})
	return c.rest, c.restErr
}

func (c *ghClient) doRaw(ctx context.Context, method, path string, body []byte) ([]byte, string, string, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()

	if c.call != nil {
		status, b, err := c.call(ctx, method, path, body)
		if err != nil {
			return nil, "", "", err
		}
		if status >= 300 {
			return nil, "", "", parseGHErrorBody(status, b)
		}
		return b, path, "", nil
	}

	rc, err := c.ensureREST()
	if err != nil {
		return nil, "", "", err
	}

	endpoint := path
	if !strings.HasPrefix(path, "http://") && !strings.HasPrefix(path, "https://") {
		trimmed := strings.TrimPrefix(path, "/")
		if c.baseURL != "" {
			endpoint = c.baseURL + "/" + trimmed
		} else {
			endpoint = trimmed
		}
	}

	var rd io.Reader
	if body != nil {
		rd = bytes.NewReader(body)
	}
	resp, err := rc.RequestWithContext(ctx, method, endpoint, rd)
	if err != nil {
		var he *api.HTTPError
		if errors.As(err, &he) {
			return nil, "", "", ghErrorFromAPI(he)
		}
		return nil, "", "", err
	}
	defer resp.Body.Close()

	b, err := io.ReadAll(io.LimitReader(resp.Body, ghMaxResponseBytes))
	if err != nil {
		return nil, "", "", err
	}
	reqURL := ""
	var reqBase *url.URL
	if resp.Request != nil && resp.Request.URL != nil {
		reqBase = resp.Request.URL
		reqURL = reqBase.String()
	}
	next := nextPageLink(resp.Header.Get("Link"), reqBase)
	return b, reqURL, next, nil
}

func (c *ghClient) do(ctx context.Context, method, path string, in, out any) error {
	var body []byte
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = b
	}
	b, _, _, err := c.doRaw(ctx, method, path, body)
	if err != nil {
		return err
	}
	if out != nil && len(b) > 0 {
		return json.Unmarshal(b, out)
	}
	return nil
}

func ghDoPaginated[T any](ctx context.Context, c *ghClient, path string) ([]T, error) {
	var all []T
	seen := map[string]bool{}
	cur := path
	for page := 0; page < ghMaxPages && cur != ""; page++ {
		if seen[cur] {
			break
		}
		seen[cur] = true
		b, resolvedURL, next, err := c.doRaw(ctx, http.MethodGet, cur, nil)
		if err != nil {
			return nil, err
		}
		if resolvedURL != "" {
			seen[resolvedURL] = true
		}
		if len(b) > 0 {
			var items []T
			if err := json.Unmarshal(b, &items); err != nil {
				return nil, err
			}
			all = append(all, items...)
		}
		cur = next
	}
	return all, nil
}

func ghErrorFromAPI(he *api.HTTPError) *GHError {
	msg := strings.TrimSpace(he.Message)
	if msg != "" {
		parts := strings.Split(msg, "\n")
		cleaned := make([]string, 0, len(parts))
		for _, p := range parts {
			if p = strings.TrimSpace(p); p != "" {
				cleaned = append(cleaned, p)
			}
		}
		msg = strings.Join(cleaned, "; ")
	}
	if msg == "" {
		msg = http.StatusText(he.StatusCode)
	}
	return &GHError{Status: he.StatusCode, Msg: msg}
}

func parseGHErrorBody(status int, b []byte) *GHError {
	var e struct {
		Message string `json:"message"`
		Errors  []struct {
			Message string `json:"message"`
			Field   string `json:"field"`
			Code    string `json:"code"`
		} `json:"errors"`
	}
	_ = json.Unmarshal(b, &e)
	msg := e.Message
	for _, x := range e.Errors {
		if x.Message != "" {
			msg += "; " + x.Message
		} else if x.Field != "" {
			msg += "; " + x.Field + " " + x.Code
		}
	}
	if msg == "" {
		msg = http.StatusText(status)
	}
	return &GHError{Status: status, Msg: msg}
}

// nextPageLink extracts the RFC 8288 rel="next" URL from a GitHub Link header,
// rejecting cross-origin links so tokens/requests stay on the same host.
func nextPageLink(header string, reqURL *url.URL) string {
	if header == "" || reqURL == nil {
		return ""
	}
	for _, part := range strings.Split(header, ",") {
		segs := strings.Split(strings.TrimSpace(part), ";")
		if len(segs) < 2 {
			continue
		}
		isNext := false
		for _, attr := range segs[1:] {
			a := strings.TrimSpace(attr)
			if a == `rel="next"` || a == "rel=next" {
				isNext = true
				break
			}
		}
		if !isNext {
			continue
		}
		raw := strings.TrimSpace(segs[0])
		if !strings.HasPrefix(raw, "<") || !strings.HasSuffix(raw, ">") {
			continue
		}
		raw = raw[1 : len(raw)-1]
		u, err := url.Parse(raw)
		if err != nil {
			continue
		}
		if !strings.EqualFold(u.Scheme, reqURL.Scheme) || !strings.EqualFold(u.Host, reqURL.Host) {
			continue
		}
		return u.String()
	}
	return ""
}

// ghReach reports whether local gh / go-gh auth can reach a host:
// "ok", "missing" (gh not installed and no token env), or "login" (not signed in).
func ghReach(_ context.Context, host string) string {
	ghStatusCache.Lock()
	if e, ok := ghStatusCache.m[host]; ok && time.Since(e.at) < time.Minute {
		ghStatusCache.Unlock()
		return e.st
	}
	ghStatusCache.Unlock()

	v, _, _ := ghReachFlight.Do(host, func() (any, error) {
		st := probeGHReach(host)
		ghStatusCache.Lock()
		if ghStatusCache.m == nil {
			ghStatusCache.m = map[string]ghStatusEntry{}
		}
		ghStatusCache.m[host] = ghStatusEntry{st: st, at: time.Now()}
		ghStatusCache.Unlock()
		return st, nil
	})
	return v.(string)
}

func probeGHReach(host string) string {
	if tok, _ := auth.TokenForHost(host); tok != "" {
		return "ok"
	}
	if !hasGHBinary() {
		return "missing"
	}
	return "login"
}

type ghStatusEntry struct {
	st string
	at time.Time
}

var ghStatusCache struct {
	sync.Mutex
	m map[string]ghStatusEntry
}

var ghReachFlight singleflight.Group

func (c *ghClient) repoPath() string {
	return "/repos/" + url.PathEscape(c.repo.Owner) + "/" + url.PathEscape(c.repo.Repo)
}

func (c *ghClient) me(ctx context.Context) (string, error) {
	var u ghUser
	err := c.do(ctx, "GET", "/user", nil, &u)
	return u.Login, err
}

func (c *ghClient) listPRs(ctx context.Context, state string, n int) ([]ghPR, error) {
	if state == "" {
		state = "open"
	}
	if n <= 0 || n > 100 {
		n = 30
	}
	var out []ghPR
	err := c.do(ctx, "GET", fmt.Sprintf("%s/pulls?state=%s&per_page=%d&sort=updated&direction=desc", c.repoPath(), url.QueryEscape(state), n), nil, &out)
	return out, err
}

func (c *ghClient) findPR(ctx context.Context, headBranch string) (*ghPR, error) {
	var out []ghPR
	err := c.do(ctx, "GET", fmt.Sprintf("%s/pulls?state=open&head=%s", c.repoPath(), url.QueryEscape(c.repo.Owner+":"+headBranch)), nil, &out)
	if err != nil || len(out) == 0 {
		return nil, err
	}
	return &out[0], nil
}

func (c *ghClient) getPR(ctx context.Context, n int) (ghPR, error) {
	var p ghPR
	err := c.do(ctx, "GET", fmt.Sprintf("%s/pulls/%d", c.repoPath(), n), nil, &p)
	return p, err
}

// mergeableRetryDelay overrides the delay between getPRMergeable retries when
// positive (tests set it in TestMain to avoid sleeping 700ms–1s per retry).
var mergeableRetryDelay time.Duration

// getPRMergeable reads a PR until GitHub has worked out whether it merges
// (mergeable is null at first), for at most a few seconds.
func (c *ghClient) getPRMergeable(ctx context.Context, n int, tries int, wait time.Duration) (ghPR, error) {
	if mergeableRetryDelay > 0 {
		wait = mergeableRetryDelay
	}
	var p ghPR
	var err error
	for i := 0; i < max(tries, 1); i++ {
		if p, err = c.getPR(ctx, n); err != nil || p.Mergeable != nil || p.State != "open" {
			return p, err
		}
		select {
		case <-ctx.Done():
			return p, ctx.Err()
		case <-time.After(wait):
		}
	}
	return p, nil
}

func (c *ghClient) prFiles(ctx context.Context, n int) ([]ghFile, error) {
	return ghDoPaginated[ghFile](ctx, c, fmt.Sprintf("%s/pulls/%d/files?per_page=100", c.repoPath(), n))
}

func (c *ghClient) createPR(ctx context.Context, title, head, base, body string, draft bool) (ghPR, error) {
	var p ghPR
	err := c.do(ctx, "POST", c.repoPath()+"/pulls", map[string]any{"title": title, "head": head, "base": base, "body": body, "draft": draft}, &p)
	return p, err
}

func (c *ghClient) updatePR(ctx context.Context, n int, title, body string) (ghPR, error) {
	var p ghPR
	in := map[string]any{"body": body}
	if title != "" {
		in["title"] = title
	}
	err := c.do(ctx, "PATCH", fmt.Sprintf("%s/pulls/%d", c.repoPath(), n), in, &p)
	return p, err
}

func (c *ghClient) reviews(ctx context.Context, n int) ([]ghReview, error) {
	return ghDoPaginated[ghReview](ctx, c, fmt.Sprintf("%s/pulls/%d/reviews?per_page=100", c.repoPath(), n))
}

func (c *ghClient) reviewComments(ctx context.Context, n int) ([]ghReviewComment, error) {
	return ghDoPaginated[ghReviewComment](ctx, c, fmt.Sprintf("%s/pulls/%d/comments?per_page=100", c.repoPath(), n))
}

type ghReviewIn struct {
	CommitID string              `json:"commit_id,omitempty"`
	Event    string              `json:"event"` // APPROVE | REQUEST_CHANGES | COMMENT
	Body     string              `json:"body,omitempty"`
	Comments []ghReviewCommentIn `json:"comments,omitempty"`
}

type ghReviewCommentIn struct {
	Path string `json:"path"`
	Line int    `json:"line"`
	Side string `json:"side"` // RIGHT (new) | LEFT (old)
	Body string `json:"body"`
}

func (c *ghClient) createReview(ctx context.Context, n int, in ghReviewIn) (ghReview, error) {
	var r ghReview
	err := c.do(ctx, "POST", fmt.Sprintf("%s/pulls/%d/reviews", c.repoPath(), n), in, &r)
	return r, err
}

func (c *ghClient) checkRuns(ctx context.Context, sha string) ([]ghCheckRun, error) {
	var out struct {
		CheckRuns []ghCheckRun `json:"check_runs"`
	}
	err := c.do(ctx, "GET", fmt.Sprintf("%s/commits/%s/check-runs?per_page=100", c.repoPath(), url.PathEscape(sha)), nil, &out)
	return out.CheckRuns, err
}

func (c *ghClient) annotations(ctx context.Context, id int64) ([]ghAnnotation, error) {
	return ghDoPaginated[ghAnnotation](ctx, c, c.repoPath()+"/check-runs/"+strconv.FormatInt(id, 10)+"/annotations?per_page=50")
}

func (c *ghClient) statuses(ctx context.Context, sha string) (string, []ghStatus, error) {
	var out struct {
		State    string     `json:"state"`
		Statuses []ghStatus `json:"statuses"`
	}
	err := c.do(ctx, "GET", fmt.Sprintf("%s/commits/%s/status", c.repoPath(), url.PathEscape(sha)), nil, &out)
	return out.State, out.Statuses, err
}

func (c *ghClient) merge(ctx context.Context, n int, method, sha, title, msg string) (string, error) {
	in := map[string]any{"merge_method": method, "sha": sha}
	if title != "" {
		in["commit_title"] = title
	}
	if msg != "" {
		in["commit_message"] = msg
	}
	var out struct {
		SHA    string `json:"sha"`
		Merged bool   `json:"merged"`
	}
	if err := c.do(ctx, "PUT", fmt.Sprintf("%s/pulls/%d/merge", c.repoPath(), n), in, &out); err != nil {
		return "", err
	}
	return out.SHA, nil
}

// Origin is a folder's origin remote, as much of it as the 代码 panel
// needs: a GitHub repository gets its pull requests followed, anything
// else only commits and pushes.
type Origin struct {
	Host   string `json:"host"`
	Repo   string `json:"repo,omitempty"` // owner/name
	GitHub bool   `json:"github"`
	// GH: whether the local GitHub CLI reaches the host: ok, missing (not
	// installed), login (not signed in to it). GitHub repositories only.
	GH string `json:"gh,omitempty"`
}

// originOf is dir's origin remote (nil when there is none).
func (s *Service) originOf(ctx context.Context, dir string) *Origin {
	g, err := s.vcs()
	if err != nil {
		return nil
	}
	u, err := g.RemoteURL(ctx, dir, "origin")
	if err != nil || strings.TrimSpace(u) == "" {
		return nil
	}
	o := &Origin{Host: gitcli.HostOf(u)}
	rm, ok := gitcli.ParseRemote(u)
	if !ok {
		return o
	}
	o.Host, o.Repo = rm.Host, rm.Slug()
	st := s.reach(ctx, rm.Host)
	// github.com, a host named like one, or a GitHub Enterprise Server gh
	// is signed in to
	o.GitHub = rm.Host == "github.com" || strings.Contains(rm.Host, "github") || st == "ok"
	if o.GitHub {
		o.GH = st
	}
	return o
}

// reach is whether the local gh reaches host (tests swap it).
func (s *Service) reach(ctx context.Context, host string) string {
	if s.ghReachFor != nil {
		return s.ghReachFor(host)
	}
	return ghReach(ctx, host)
}

// github is the GitHub client for the repository dir lies in (its origin),
// backed by GitHub's official go-gh/v2 REST client.
func (s *Service) github(ctx context.Context, dir string) (*ghClient, error) {
	g, err := s.vcs()
	if err != nil {
		return nil, err
	}
	u, err := g.RemoteURL(ctx, dir, "origin")
	if err != nil {
		return nil, fmt.Errorf("the repository has no origin remote: %w", err)
	}
	rm, ok := gitcli.ParseRemote(u)
	if !ok {
		return nil, fmt.Errorf("origin (%s) is not a GitHub repository address", u)
	}
	c := &ghClient{host: rm.Host, repo: rm}
	if s.ghCallFor != nil {
		c.call = s.ghCallFor(rm.Host)
	} else if s.ghRESTFor != nil {
		c.restCfg = s.ghRESTFor(rm.Host)
	}
	return c, nil
}

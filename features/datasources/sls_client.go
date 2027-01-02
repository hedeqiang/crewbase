package datasources

import (
	"bytes"
	"compress/gzip"
	"compress/zlib"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	sls "github.com/aliyun/aliyun-log-go-sdk"
	"github.com/hedeqiang/crewbase/internal/netproxy"
)

// One operation (a query, discovery or schema sync) shares a connection pool.
// Each SDK call gets its own client, so concurrent index lookups share neither
// SDK initialization nor response metadata.
type slsClient struct {
	ctx               context.Context
	endpoint, project string
	cname             bool
	provider          sls.CredentialsProvider
	transport         *http.Transport
	timeout           time.Duration
}

func newSLSClient(ctx context.Context, conn ResolvedConn) (*slsClient, error) {
	base, _, err := slsEndpoint(conn.Config)
	if err != nil {
		return nil, err
	}
	return newSLSClientAt(ctx, conn, base)
}

func newSLSClientAt(ctx context.Context, conn ResolvedConn, endpoint string) (*slsClient, error) {
	cfg := conn.Config
	project := strings.TrimSpace(cfg.Database)
	// The SDK prepends the project. Give it a bare HTTPS region even if
	// the saved URL already includes the original project.
	region := slsRegionHost(endpoint)
	if region != "" {
		endpoint = "https://" + region
	}
	ak := strings.TrimSpace(cfg.Username)
	if ak == "" || conn.Password == "" {
		return nil, errors.New("Aliyun SLS AccessKey ID and AccessKey Secret are required")
	}
	return &slsClient{
		ctx:      ctx,
		endpoint: endpoint,
		project:  project,
		cname:    region == "",
		provider: sls.NewStaticCredentialsProvider(ak, conn.Password, strings.TrimSpace(cfg.Schema)),
		transport: &http.Transport{
			Proxy:               netproxy.Func,
			TLSClientConfig:     makeHTTPClient(conn.Timeout, cfg.TLSMode),
			DisableCompression:  true,
			MaxIdleConnsPerHost: slsIndexConcurrency,
		},
		timeout: conn.Timeout,
	}, nil
}

func (c *slsClient) close() { c.transport.CloseIdleConnections() }

// The SDK does not take a context and drops ListLogStoreV2's total as well
// as the status of non-JSON errors. Keep these per invocation, never globally.
type slsRequest struct {
	client       *slsClient
	sdk          sls.ClientInterface
	status       int
	total        int
	transportErr error
	serverErr    sls.Error
}

func (c *slsClient) request() *slsRequest {
	r := &slsRequest{client: c, sdk: sls.CreateNormalInterfaceV2(c.endpoint, c.provider)}
	r.sdk.SetIsCname(c.cname)
	r.sdk.SetHTTPClient(&http.Client{
		Transport: r,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse // credentials are scoped to this host
		},
	})
	// This is the SDK backoff window (first retry after >=250 ms in
	// v0.1.134), independent of the HTTP deadline in RoundTrip.
	r.sdk.SetRetryTimeout(100 * time.Millisecond)
	return r
}

func (r *slsRequest) RoundTrip(req *http.Request) (*http.Response, error) {
	// One physical request per SDK call, even if a future SDK changes its
	// backoff. Only getLogs decides whether to repeat a billable query.
	if r.status != 0 || r.transportErr != nil {
		if req.Body != nil {
			req.Body.Close()
		}
		return nil, errors.New("SLS request already attempted")
	}
	ctx, cancel := context.WithTimeout(r.client.ctx, r.client.timeout)
	defer cancel()
	resp, err := r.client.transport.RoundTrip(req.WithContext(ctx))
	if err != nil {
		r.transportErr = err
		return nil, err
	}
	r.status = resp.StatusCode
	defer resp.Body.Close()
	body, err := slsResponseBody(resp)
	if err != nil {
		r.transportErr = err
		return nil, err
	}
	if resp.StatusCode >= 500 {
		// When its retry window expires the SDK wraps 5xx replies as
		// ClientError and drops the original service code.
		_ = json.Unmarshal(body, &r.serverErr)
	}
	if req.Method == http.MethodGet && req.URL.Path == "/logstores" && resp.StatusCode == http.StatusOK {
		var page struct {
			Total int `json:"total"`
		}
		if err := json.Unmarshal(body, &page); err != nil {
			r.transportErr = errors.New("invalid SLS ListLogStores response")
			return nil, r.transportErr
		}
		r.total = page.Total
	}
	resp.Body = io.NopCloser(bytes.NewReader(body))
	resp.ContentLength = int64(len(body))
	return resp, nil
}

func slsResponseBody(resp *http.Response) ([]byte, error) {
	// GetLogsV3 allocates the LZ4 output from this header before decoding.
	// Check both sizes, including negative, invalid and chunked lengths.
	h := resp.Header
	if raw := h.Get(sls.BodyRawSize); raw != "" {
		n, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || n < 0 || n > slsMaxResponse {
			return nil, errors.New("invalid or oversized SLS x-log-bodyrawsize")
		}
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, slsMaxResponse+1))
	if err != nil {
		return nil, err
	}
	if len(body) > slsMaxResponse {
		return nil, fmt.Errorf("SLS response larger than %d bytes", slsMaxResponse)
	}
	kind := strings.ToLower(h.Get("x-log-compresstype"))
	if kind == "lz4" {
		return body, nil // decoded by GetLogsV3
	}
	// GetIndex requests deflate. Older gateways also return zlib under
	// the gzip label. Only remove the headers after bounded decoding.
	body, err = slsDecompress(body, h)
	if err != nil {
		return nil, err
	}
	h.Del(sls.BodyRawSize)
	h.Del("x-log-compresstype")
	h.Del("Content-Encoding")
	return body, nil
}

type slsAPIError struct {
	op            string
	status        int
	code, message string
}

func (e *slsAPIError) Error() string {
	detail := e.code
	if e.message != "" {
		if detail != "" {
			detail += ": "
		}
		detail += e.message
	}
	if detail == "" {
		detail = "invalid response"
	}
	return fmt.Sprintf("SLS %s HTTP %d: %s", e.op, e.status, detail)
}

func (r *slsRequest) check(op string, err error) error {
	if err == nil {
		return nil
	}
	if ctxErr := r.client.ctx.Err(); ctxErr != nil {
		return ctxErr
	}
	if r.transportErr != nil {
		return fmt.Errorf("SLS %s: %w", op, r.transportErr)
	}
	// BadResponseError and SDK ClientError can contain entire HTTP bodies
	// and headers. Only expose structured service errors to query hints.
	out := &slsAPIError{op: op, status: r.status}
	var api *sls.Error
	if r.status >= 500 {
		out.code, out.message = r.serverErr.Code, r.serverErr.Message
	} else if errors.As(err, &api) && api.HTTPCode >= 0 && r.status != http.StatusOK {
		out.code, out.message = api.Code, api.Message
	}
	return out
}

func (c *slsClient) listProjects(offset, size int) ([]sls.LogProject, int, error) {
	r := c.request()
	projects, _, total, err := r.sdk.ListProjectV2(offset, size)
	return projects, total, r.check("ListProject", err)
}

func (c *slsClient) listStores(offset, size int) ([]string, int, error) {
	r := c.request()
	stores, err := r.sdk.ListLogStoreV2(c.project, offset, size, "")
	return stores, r.total, r.check("ListLogStores", err)
}

func (c *slsClient) index(logstore string) (*sls.Index, error) {
	r := c.request()
	idx, err := r.sdk.GetIndex(c.project, url.PathEscape(logstore))
	return idx, r.check("GetIndex", err)
}

// The SDK's GetLogsV3 exposes the REST GetLogsV2 meta fields directly.
// Keep Crewbase's bounded polling and partial results on deadline.
func (c *slsClient) getLogs(logstore string, req sls.GetLogRequest) (*sls.GetLogsV3Response, error) {
	for attempt := 1; ; attempt++ {
		r := c.request()
		page, err := r.sdk.GetLogsV3(c.project, url.PathEscape(logstore), &req)
		if err != nil {
			return nil, r.check("GetLogsV2", err)
		}
		if !slsIncomplete(page) || attempt >= slsIncompleteRetries {
			return page, nil
		}
		select {
		case <-c.ctx.Done():
			return page, nil
		case <-time.After(350 * time.Millisecond):
		}
	}
}

func slsIncomplete(page *sls.GetLogsV3Response) bool {
	return strings.EqualFold(page.Meta.Progress, "Incomplete")
}

// slsMaxResponse bounds a response body, compressed or not.
const slsMaxResponse = 8 << 20

// slsDecompress undoes the compression SLS names in x-log-compresstype (or
// Content-Encoding); x-log-bodyrawsize, when sent, is the expected size.
func slsDecompress(body []byte, h http.Header) ([]byte, error) {
	kind := strings.ToLower(strings.TrimSpace(h.Get("x-log-compresstype")))
	if kind == "" {
		kind = strings.ToLower(strings.TrimSpace(h.Get("Content-Encoding")))
	}
	var r io.Reader
	switch kind {
	case "", "identity", "none":
		return body, nil
	case "gzip", "deflate":
		// SLS sends a zlib stream (78 9c…) under both names, even "gzip";
		// a real gzip stream (1f 8b…) is accepted too.
		var zr io.ReadCloser
		var err error
		if len(body) >= 2 && body[0] == 0x1f && body[1] == 0x8b {
			zr, err = gzip.NewReader(bytes.NewReader(body))
		} else {
			zr, err = zlib.NewReader(bytes.NewReader(body))
		}
		if err != nil {
			return nil, fmt.Errorf("SLS %s response: %w", kind, err)
		}
		defer zr.Close()
		r = zr
	default:
		return nil, fmt.Errorf("SLS response compressed with unsupported %q", kind)
	}
	out, err := io.ReadAll(io.LimitReader(r, slsMaxResponse+1))
	if err != nil {
		return nil, fmt.Errorf("SLS %s response: %w", kind, err)
	}
	if len(out) > slsMaxResponse {
		return nil, fmt.Errorf("SLS response larger than %d bytes", slsMaxResponse)
	}
	if n, err := strconv.Atoi(h.Get("x-log-bodyrawsize")); err == nil && n != len(out) {
		return nil, fmt.Errorf("SLS %s response: %d bytes, x-log-bodyrawsize says %d", kind, len(out), n)
	}
	return out, nil
}

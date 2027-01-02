package datasources

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hedeqiang/crewbase/internal/netproxy"
	"github.com/pierrec/lz4/v4"
)

func TestSLSSDKLZ4(t *testing.T) {
	msg := strings.Repeat("an example log entry ", 100)
	body := []byte(fmt.Sprintf(`{"meta":{"progress":"Complete","count":2},"data":[{"msg":%q},{"other":""}]}`, msg))
	compressed := make([]byte, lz4.CompressBlockBound(len(body)))
	n, err := lz4.CompressBlock(body, compressed, nil)
	if err != nil || n == 0 {
		t.Fatal("could not compress test response", err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Accept-Encoding") != "lz4" {
			t.Error("expected SDK LZ4 request")
		}
		w.Header().Set("x-log-compresstype", "lz4")
		w.Header().Set("x-log-bodyrawsize", strconv.Itoa(len(body)))
		_, _ = w.Write(compressed[:n])
	}))
	defer srv.Close()
	res, err := queryAliyunSLS(t.Context(), slsTestConn(srv.URL), QueryRequest{Index: "app", Query: "*"})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Rows) != 2 || len(res.Columns) != 2 || res.Rows[0][0] != msg || res.Rows[0][1] != nil || res.Rows[1][1] != "" {
		t.Error("LZ4 fields, absent values and empty strings must survive SDK decoding")
	}
}

func TestSLSSDKResponseLimits(t *testing.T) {
	for _, size := range []string{"-1", "bogus", strconv.Itoa(slsMaxResponse + 1)} {
		h := http.Header{}
		h.Set("x-log-compresstype", "lz4")
		h.Set("x-log-bodyrawsize", size)
		resp := &http.Response{Header: h, Body: http.NoBody}
		if _, err := slsResponseBody(resp); err == nil || !strings.Contains(err.Error(), "x-log-bodyrawsize") {
			t.Errorf("accepted invalid LZ4 output size %s", size)
		}
	}
	// The extra byte must produce a size error, even if the first 8 MiB
	// would already be a complete JSON document.
	resp := &http.Response{Header: http.Header{}, Body: io.NopCloser(strings.NewReader("{}" + strings.Repeat(" ", slsMaxResponse-1)))}
	if _, err := slsResponseBody(resp); err == nil || !strings.Contains(err.Error(), "larger than") {
		t.Fatal("accepted oversized body", err)
	}
}

func TestSLSSDKCancelInFlight(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		w.WriteHeader(http.StatusOK)
		w.(http.Flusher).Flush()
		cancel()
		select {
		case <-r.Context().Done():
		case <-time.After(2 * time.Second):
			t.Error("query cancellation did not reach the server")
		}
	}))
	defer srv.Close()
	_, err := queryAliyunSLS(ctx, slsTestConn(srv.URL), QueryRequest{Index: "app", Query: "*"})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected cancellation, got %v", err)
	}
}

func TestSLSSDKNoRedirectOrReplay(t *testing.T) {
	for _, status := range []int{307, 503, 200} {
		t.Run(strconv.Itoa(status), func(t *testing.T) {
			var hits atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if hits.Add(1) > 1 {
					t.Error("unexpected redirect or automatic retry")
				}
				if status == 307 {
					w.Header().Set("Location", "/other")
				}
				w.Header().Set("X-Private", "secret header")
				w.WriteHeader(status)
				fmt.Fprint(w, "secret response")
			}))
			defer srv.Close()
			_, err := queryAliyunSLS(t.Context(), slsTestConn(srv.URL), QueryRequest{Index: "app", Query: "*"})
			if err == nil || strings.Contains(err.Error(), "secret") || hits.Load() != 1 {
				t.Fatalf("request count=%d, err=%v", hits.Load(), err)
			}
		})
	}
}

func TestSLSSDKListTotalAndPermissions(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"total":413,"count":1,"logstores":["app"]}`)
	}))
	defer srv.Close()
	if tr := testAliyunSLS(t.Context(), slsTestConn(srv.URL)); !tr.OK || tr.TableCount != 413 {
		t.Fatalf("lost total across SDK: %+v", tr)
	}
	for code, issue := range map[string]string{"SecurityTokenExpired": "credentials", "SignatureNotMatch": "credentials", "AccessDenied": "denied", "LogStoreUnauthorized": "denied"} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusForbidden)
			fmt.Fprintf(w, `{"errorCode":%q,"errorMessage":"private"}`, code)
		}))
		got := slsListNames(t.Context(), slsTestConn(srv.URL), srv.URL)
		srv.Close()
		if got.Issue != issue || len(got.Names) != 0 {
			t.Errorf("%s: %+v", code, got)
		}
	}
}

// B-48: SLS HTTP transport must route proxies through netproxy.Func.
func TestSLSClientUsesNetproxyFunc(t *testing.T) {
	c, err := newSLSClientAt(t.Context(), slsTestConn("https://cn-hangzhou.log.aliyuncs.com"), "https://cn-hangzhou.log.aliyuncs.com")
	if err != nil {
		t.Fatal(err)
	}
	defer c.close()
	if reflect.ValueOf(c.transport.Proxy).Pointer() != reflect.ValueOf(netproxy.Func).Pointer() {
		t.Fatal("slsClient transport.Proxy must use netproxy.Func")
	}
}

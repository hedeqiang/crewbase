package datasources

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// esAnswering serves _search with one status and body, and _mapping with a
// text field that has a keyword subfield (city) and one that has none (note).
func esAnswering(t *testing.T, status int, body string) ResolvedConn {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if strings.HasSuffix(r.URL.Path, "/_mapping") {
			_, _ = w.Write([]byte(`{"orders":{"mappings":{"properties":{"city":{"type":"text","fields":{"keyword":{"type":"keyword"}}},"note":{"type":"text"}}}}}`))
			return
		}
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	return ResolvedConn{Config: DataSourceConfig{ID: "es", Name: "ES", Driver: DriverElasticsearch, URL: srv.URL}, Timeout: 10 * time.Second}
}

// Elasticsearch stops counting at 10000 unless asked ("relation": "gte").
// The lower bound must not be passed on as the number of matches.
func TestESLowerBoundTotalIsNotACount(t *testing.T) {
	conn := esAnswering(t, 200, `{"hits":{"total":{"value":10000,"relation":"gte"},"hits":[]}}`)
	res, err := queryElasticsearch(context.Background(), nil, conn, QueryRequest{Index: "orders", Query: `{"query":{"match_all":{}},"size":0}`})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Warnings) != 1 || !strings.Contains(res.Warnings[0], "at least 10000") || !strings.Contains(res.Warnings[0], `"track_total_hits": true`) {
		t.Fatalf("totalHits %d warnings %v", res.TotalHits, res.Warnings)
	}
	// an exact total needs no remark
	conn = esAnswering(t, 200, `{"hits":{"total":{"value":42,"relation":"eq"},"hits":[]}}`)
	res, err = queryElasticsearch(context.Background(), nil, conn, QueryRequest{Index: "orders", Query: `{"query":{"match_all":{}},"size":0}`})
	if err != nil || res.TotalHits != 42 || len(res.Warnings) != 0 {
		t.Fatalf("exact total: %+v %v", res, err)
	}
}

// A terms aggregation returns its top buckets (10 by default). Documents
// in the buckets left out must be mentioned, or the rows read as the whole.
func TestESTermsBucketsLeftOutAreReported(t *testing.T) {
	conn := esAnswering(t, 200, `{"hits":{"total":{"value":900,"relation":"eq"},"hits":[]},"aggregations":{"by_city":{"doc_count_error_upper_bound":0,"sum_other_doc_count":350,"buckets":[{"key":"杭州","doc_count":300},{"key":"上海","doc_count":250}]}}}`)
	res, err := queryElasticsearch(context.Background(), nil, conn, QueryRequest{Index: "orders", Query: `{"size":0,"aggs":{"by_city":{"terms":{"field":"city.keyword","size":2}}}}`})
	if err != nil {
		t.Fatal(err)
	}
	if res.RowCount != 2 || !res.Truncated || len(res.Warnings) != 1 || !strings.Contains(res.Warnings[0], `"by_city"`) || !strings.Contains(res.Warnings[0], "350") {
		t.Fatalf("rows %d truncated %v warnings %v", res.RowCount, res.Truncated, res.Warnings)
	}
	conn = esAnswering(t, 200, `{"hits":{"total":{"value":550,"relation":"eq"},"hits":[]},"aggregations":{"by_city":{"sum_other_doc_count":0,"buckets":[{"key":"杭州","doc_count":300},{"key":"上海","doc_count":250}]}}}`)
	res, err = queryElasticsearch(context.Background(), nil, conn, QueryRequest{Index: "orders", Query: `{"size":0,"aggs":{"by_city":{"terms":{"field":"city.keyword"}}}}`})
	if err != nil || res.Truncated || len(res.Warnings) != 0 {
		t.Fatalf("all buckets returned: %+v %v", res, err)
	}
}

// Aggregating or sorting on a text field fails; the error names the keyword
// subfield to use when the mapping has one.
func TestESTextFieldAggregationPointsToKeyword(t *testing.T) {
	const fielddata = `{"error":{"root_cause":[{"type":"illegal_argument_exception","reason":"Text fields are not optimised for operations that require per-document field data like aggregations and sorting, so these operations are disabled by default. Please use a keyword field instead. Alternatively, set fielddata=true on [%s] in order to load field data by uninverting the inverted index. Note that this can use significant memory."}],"type":"search_phase_execution_exception","reason":"all shards failed"},"status":400}`
	conn := esAnswering(t, 400, strings.Replace(fielddata, "%s", "city", 1))
	_, err := queryElasticsearch(context.Background(), nil, conn, QueryRequest{Index: "orders", Query: `{"size":0,"aggs":{"c":{"terms":{"field":"city"}}}}`})
	if err == nil || !strings.Contains(err.Error(), "fielddata=true on [city]") || !strings.Contains(err.Error(), `use "city.keyword" instead of "city"`) {
		t.Fatalf("error: %v", err)
	}
	conn = esAnswering(t, 400, strings.Replace(fielddata, "%s", "note", 1))
	_, err = queryElasticsearch(context.Background(), nil, conn, QueryRequest{Index: "orders", Query: `{"size":0,"aggs":{"c":{"terms":{"field":"note"}}}}`})
	if err == nil || !strings.Contains(err.Error(), `"note" has no keyword subfield`) || strings.Contains(err.Error(), "note.keyword") {
		t.Fatalf("error: %v", err)
	}
}

func TestESMissingIndexPointsToTheCatalog(t *testing.T) {
	conn := esAnswering(t, 404, `{"error":{"root_cause":[{"type":"index_not_found_exception","reason":"no such index [order]"}],"type":"index_not_found_exception","reason":"no such index [order]"},"status":404}`)
	_, err := queryElasticsearch(context.Background(), nil, conn, QueryRequest{Index: "order", Query: `{"size":1}`})
	if err == nil || !strings.Contains(err.Error(), "no such index [order]") || !strings.Contains(err.Error(), "ds_list_targets") {
		t.Fatalf("error: %v", err)
	}
}

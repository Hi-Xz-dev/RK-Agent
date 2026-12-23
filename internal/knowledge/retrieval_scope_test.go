package knowledge

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
)

type scopeRoundTripper func(*http.Request) (*http.Response, error)

func (fn scopeRoundTripper) RoundTrip(r *http.Request) (*http.Response, error) {
	return fn(r)
}

func TestScopedChartFallbackKeepsDocumentFilter(t *testing.T) {
	var filters []map[string]any
	client := Client{
		embedURL: "http://example.test/embed", qdrantURL: "http://example.test", documentScope: 17,
		currentPDFIDs: &[]int64{17},
		httpClient: &http.Client{Transport: scopeRoundTripper(func(req *http.Request) (*http.Response, error) {
			if req.URL.Path == "/embed" {
				return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"embeddings":[[0.1,0.2]]}`))}, nil
			}
			var body struct{ Filter map[string]any }
			if err := json.NewDecoder(req.Body).Decode(&body); err != nil {
				t.Fatal(err)
			}
			filters = append(filters, body.Filter)
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"result":{"points":[]}}`))}, nil
		})},
	}
	if _, err := client.RetrieveTop(context.Background(), "查客流图", 3); err != nil {
		t.Fatal(err)
	}
	if len(filters) != 2 {
		t.Fatalf("检索次数 = %d", len(filters))
	}
	for i, filter := range filters {
		payload, _ := json.Marshal(filter)
		if !strings.Contains(string(payload), `"key":"documentId","match":{"value":17}`) ||
			strings.Contains(string(payload), "is_empty") || strings.Contains(string(payload), "should") ||
			(i == 0) != strings.Contains(string(payload), `"key":"chart"`) {
			t.Fatalf("请求 %d 检索范围错误: %s", i, payload)
		}
	}
}

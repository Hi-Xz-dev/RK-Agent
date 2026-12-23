package papers

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

func TestBravePublicSearch(t *testing.T) {
	client := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if r.URL.Host != "api.search.brave.com" || r.URL.Path != "/res/v1/web/search" ||
			r.URL.Query().Get("q") != "public test query" || r.Header.Get("X-Subscription-Token") != "test-key" {
			t.Fatalf("unexpected request: %v", r.URL)
		}
		body := `{"web":{"results":[{"title":"bad","url":"javascript:alert(1)"},{"title":"<b>Official</b> web result","url":"https://example.org/source","description":"Search &amp; evidence"}]}}`
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))}, nil
	})}
	got, err := Search(context.Background(), client, "public test query", "test-key")
	if err != nil || len(got) != 1 || got[0].Title != "Official web result" || got[0].Snippet != "Search & evidence" {
		t.Fatalf("Search = %#v, %v", got, err)
	}
}

func TestDOIRequiresMatchingSource(t *testing.T) {
	paper := Source{
		Title: "Example Paper", URL: "https://doi.org/10.1234/actual",
		Snippet: "DOI: 10.1234/actual", Provider: "Crossref",
	}
	sources := map[int]Source{1: paper}
	text, cited := GroundedAnswer("查 Example Paper 的 DOI", "DOI 为 10.1234/incorrect", nil, sources)
	if !strings.Contains(text, "10.1234/actual") || len(cited) != 1 {
		t.Fatalf("exact title response = %q, %#v", text, cited)
	}
	text, cited = GroundedAnswer("查一篇论文", "DOI 为 10.1234/incorrect", []int{1}, sources)
	if text != "" || len(cited) != 0 {
		t.Fatalf("unsupported DOI was accepted: %q, %#v", text, cited)
	}
}

func TestPublicSearchRetriesDroppedConnection(t *testing.T) {
	attempts := 0
	client := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		attempts++
		if attempts == 1 {
			return nil, io.EOF
		}
		body := `{"message":{"items":[{"title":["Example Paper"],"DOI":"10.1234/actual"}]}}`
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))}, nil
	})}
	results, err := Search(context.Background(), client, "Example Paper", "")
	if err != nil || attempts != 2 || len(results) != 1 || results[0].URL != "https://doi.org/10.1234/actual" {
		t.Fatalf("attempts=%d results=%#v err=%v", attempts, results, err)
	}
}

func TestPublicSearchDoesNotRetryInvalidCredentials(t *testing.T) {
	attempts := 0
	client := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		attempts++
		return &http.Response{StatusCode: 403, Body: io.NopCloser(strings.NewReader(""))}, nil
	})}
	if _, err := Search(context.Background(), client, "Example Paper", "invalid"); err == nil || attempts != 1 {
		t.Fatalf("attempts=%d err=%v", attempts, err)
	}
}

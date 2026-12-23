package agent

import (
	"io"
	"net/http"
	"strings"
	"testing"
)

type citationTransport func(*http.Request) (*http.Response, error)

func (rt citationTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	return rt(req)
}

func TestCitationTaskKeepsSuccessfulRecordsWhenOneDOIIsMissing(t *testing.T) {
	client := &http.Client{Transport: citationTransport(func(req *http.Request) (*http.Response, error) {
		doi := strings.TrimPrefix(req.URL.Path, "/works/")
		if doi == "10.1234/missing" {
			return &http.Response{StatusCode: 404, Body: io.NopCloser(strings.NewReader(""))}, nil
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(
			`{"message":{"DOI":"` + doi + `","title":["Verified Paper"]}}`,
		))}, nil
	})}
	statuses := map[string]string{}
	result, err := runCitationTask(t.Context(), client, "导出 10.1234/one、10.1234/missing、10.1234/two、10.1234/ONE 的 BibTeX", func(p Progress) error {
		statuses[p.Step] = p.Status
		return nil
	})
	if err != nil || result.Citation == nil || !strings.Contains(result.Text, "10.1234/missing") ||
		strings.Count(result.Citation.Content, "@misc{") != 2 || statuses["citation_lookup"] != "partial" ||
		statuses["citation_export"] != "finished" || strings.Contains(result.Citation.Content, "missing") {
		t.Fatalf("partial export = %#v, %v, %v", result, err, statuses)
	}
}

func TestCitationTaskDoesNotAutomaticallyExportAmbiguousTitle(t *testing.T) {
	client := &http.Client{Transport: citationTransport(func(req *http.Request) (*http.Response, error) {
		if req.URL.Query().Get("query.bibliographic") != "Demand Prediction" {
			t.Fatalf("unexpected request: %v", req.URL)
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(
			`{"message":{"items":[{"DOI":"10.1234/one","title":["Demand Prediction for Restaurants"]},{"DOI":"10.1234/two","title":["Weekly Demand Prediction"]},{"DOI":"10.1234/irrelevant","title":["Botany"]}]}}`,
		))}, nil
	})}
	result, err := runCitationTask(t.Context(), client, "导出《Demand Prediction》的 BibTeX", nil)
	if err != nil || result.Citation != nil || len(result.WebSources) != 2 {
		t.Fatalf("title selection = %#v, %v", result, err)
	}
}

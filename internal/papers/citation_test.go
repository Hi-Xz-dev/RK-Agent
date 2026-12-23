package papers

import (
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
)

func TestLookupCitationChecksExactDOI(t *testing.T) {
	status := http.StatusOK
	client := &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		if req.URL.Host != "api.crossref.org" || req.URL.Path != "/works/10.1234/example" {
			t.Fatalf("unexpected Crossref endpoint %s", req.URL)
		}
		body := `{"message":{"DOI":"10.1234/different","title":["Wrong paper"]}}`
		return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(body))}, nil
	})}
	if _, err := LookupCitation(t.Context(), client, "10.1234/example"); !errors.Is(err, ErrCitationNotFound) {
		t.Fatalf("mismatched DOI accepted: %v", err)
	}
	status = http.StatusNotFound
	if _, err := LookupCitation(t.Context(), client, "https://doi.org/10.1234/example"); !errors.Is(err, ErrCitationNotFound) {
		t.Fatalf("missing DOI response: %v", err)
	}
}

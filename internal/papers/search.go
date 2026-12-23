package papers

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
)

const ToolName = "search_web"

type Source struct {
	Title            string `json:"title"`
	URL              string `json:"url"`
	Snippet          string `json:"snippet"`
	Provider         string `json:"provider"`
	DOI              string `json:"doi,omitempty"`
	Abstract         string `json:"abstract,omitempty"`
	AbstractProvider string `json:"abstractProvider,omitempty"`
	OpenURL          string `json:"openUrl,omitempty"`
	FullTextExcerpt  string `json:"fullTextExcerpt,omitempty"`
}

var searchMarkup = regexp.MustCompile(`<[^>]+>`)

func plainSearchText(s string) string {
	s = strings.Join(strings.Fields(html.UnescapeString(searchMarkup.ReplaceAllString(s, " "))), " ")
	runes := []rune(s)
	return string(runes[:min(len(runes), 480)])
}

func Search(ctx context.Context, client *http.Client, query, braveKey string) ([]Source, error) {
	search := func(attempt context.Context) ([]Source, error) {
		if braveKey != "" {
			return braveSearch(attempt, client, query, braveKey)
		}
		return crossrefSearch(attempt, client, query)
	}
	for attempt := 0; ; attempt++ {
		requestCtx, cancel := context.WithTimeout(ctx, 12*time.Second)
		results, err := search(requestCtx)
		cancel()
		if attempt == 1 || !retryableSearchError(err) || ctx.Err() != nil {
			return results, err
		}
		select {
		case <-time.After(350 * time.Millisecond):
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
}

type searchHTTPError struct {
	host   string
	status int
}

func (err *searchHTTPError) Error() string {
	return fmt.Sprintf("%s 返回 HTTP %d", err.host, err.status)
}

func retryableSearchError(err error) bool {
	if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	var networkErr net.Error
	if errors.As(err, &networkErr) && networkErr.Timeout() {
		return true
	}
	var responseErr *searchHTTPError
	return errors.As(err, &responseErr) && responseErr.status >= 500
}

func braveSearch(ctx context.Context, client *http.Client, query, key string) ([]Source, error) {
	params := url.Values{"q": {query}, "count": {"3"}, "result_filter": {"web"}, "text_decorations": {"false"}}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet,
		"https://api.search.brave.com/res/v1/web/search?"+params.Encode(), nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("X-Subscription-Token", key)
	var response struct {
		Web struct {
			Results []struct {
				Title       string `json:"title"`
				URL         string `json:"url"`
				Description string `json:"description"`
			} `json:"results"`
		} `json:"web"`
	}
	// The custom token must not be forwarded if the endpoint redirects.
	singleHost := *client
	singleHost.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	if err := readSearchResponse(&singleHost, req, &response); err != nil {
		return nil, err
	}
	var results []Source
	for _, row := range response.Web.Results {
		target, err := url.Parse(row.URL)
		if err != nil || (target.Scheme != "http" && target.Scheme != "https") || target.Hostname() == "" || target.User != nil {
			continue
		}
		if title := plainSearchText(row.Title); title != "" {
			results = append(results, Source{Title: title, URL: target.String(), Snippet: plainSearchText(row.Description), Provider: "Brave Search"})
		}
		if len(results) == 3 {
			break
		}
	}
	return results, nil
}

func crossrefSearch(ctx context.Context, client *http.Client, query string) ([]Source, error) {
	params := url.Values{"query.bibliographic": {query}, "rows": {"3"}, "select": {"DOI,title,abstract,container-title"}}
	if doi := doiInText.FindString(query); doi != "" {
		params.Del("query.bibliographic")
		params.Set("filter", "doi:"+strings.TrimRight(doi, ".,;"))
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://api.crossref.org/works?"+params.Encode(), nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "RK-Agent/1.0 (bibliographic search)")
	var response struct {
		Message struct {
			Items []struct {
				DOI      string   `json:"DOI"`
				Title    []string `json:"title"`
				Venue    []string `json:"container-title"`
				Abstract string   `json:"abstract"`
			} `json:"items"`
		} `json:"message"`
	}
	if err := readSearchResponse(client, req, &response); err != nil {
		return nil, err
	}
	var results []Source
	for _, row := range response.Message.Items {
		title := plainSearchText(strings.Join(row.Title, " "))
		if title == "" || !strings.HasPrefix(row.DOI, "10.") || !strings.Contains(row.DOI, "/") {
			continue
		}
		target := url.URL{Scheme: "https", Host: "doi.org", Path: "/" + row.DOI}
		snippet := "DOI: " + row.DOI
		if len(row.Venue) > 0 {
			snippet += " · " + plainSearchText(row.Venue[0])
		}
		source := Source{Title: title, URL: target.String(), Snippet: snippet, Provider: "Crossref", DOI: row.DOI}
		if abstract := limitPaperText(html.UnescapeString(row.Abstract), 1600); abstract != "" {
			source.Abstract, source.AbstractProvider = abstract, "Crossref"
		}
		results = append(results, source)
	}
	return results, nil
}

func readSearchResponse(client *http.Client, req *http.Request, response any) error {
	req.Header.Set("Accept", "application/json")
	res, err := client.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return &searchHTTPError{host: req.URL.Hostname(), status: res.StatusCode}
	}
	return json.NewDecoder(io.LimitReader(res.Body, 2<<20)).Decode(response)
}

var doiInText = regexp.MustCompile(`(?i)10\.[0-9]{4,9}/[-._;()/:A-Z0-9]+`)

func RemoveUnverifiedDOI(text string) string {
	// A model sometimes includes a public claim in the internal-only section.
	var lines []string
	for _, sentence := range strings.FieldsFunc(text, func(r rune) bool { return r == '。' || r == '\n' }) {
		if !doiInText.MatchString(sentence) {
			lines = append(lines, strings.TrimSpace(sentence))
		}
	}
	return strings.Join(lines, "。")
}

func GroundedAnswer(question, text string, ids []int, sources map[int]Source) (string, []Source) {
	// An explicit title lookup can copy its DOI directly from Crossref metadata.
	// Require a unique DOI so repeated or ambiguous titles are not silently conflated.
	if strings.Contains(strings.ToLower(question), "doi") && !AsksForText(question) {
		var exact *Source
		unambiguous := true
		for _, source := range sources {
			if source.Provider != "Crossref" || !strings.Contains(strings.ToLower(question), strings.ToLower(source.Title)) {
				continue
			}
			if exact != nil && exact.URL != source.URL {
				unambiguous = false
				break
			}
			candidate := source
			exact = &candidate
		}
		if unambiguous && exact != nil {
			title := exact.Title
			doi := strings.TrimPrefix(exact.URL, "https://doi.org/")
			display, err := url.PathUnescape(doi)
			if err == nil {
				return title + " 的 DOI 为 " + display + "。", []Source{*exact}
			}
		}
	}

	seen := make(map[int]bool)
	var cited []Source
	for _, id := range ids {
		if source, ok := sources[id]; ok && !seen[id] {
			cited = append(cited, source)
			seen[id] = true
		}
	}
	if AsksForText(question) {
		var available []Source
		for id := 1; id <= 3; id++ {
			source, ok := sources[id]
			if ok && source.DOI != "" {
				available = append(available, source)
			}
		}
		for _, source := range cited {
			if source.FullTextExcerpt != "" || (!AsksForFullText(question) && source.Abstract != "") {
				if answer := strings.TrimSpace(text); answer != "" {
					return answer, cited
				}
			}
		}
		for _, source := range available {
			if source.FullTextExcerpt != "" {
				return "已取得公开正文摘录，见论文来源。", []Source{source}
			}
			if !AsksForFullText(question) && source.Abstract != "" {
				return "已取得论文摘要，见论文来源。", []Source{source}
			}
		}
		if len(available) > 0 {
			if AsksForFullText(question) {
				for _, source := range available {
					if source.Abstract != "" {
						return "已取得论文摘要，公开接口暂未返回正文摘录。可在论文来源中查看摘要和可用入口。", available
					}
				}
				return "已找到论文题录，公开接口暂未返回正文摘录。可在论文来源中查看可用入口。", available
			}
			return "已找到论文题录，公开接口暂未返回摘要。可在论文来源中查看可用入口。", available
		}
	}
	if text = strings.TrimSpace(text); text == "" || len(cited) == 0 {
		if len(sources) > 0 && (strings.Contains(question, "论文") || strings.Contains(question, "文献")) &&
			!strings.Contains(strings.ToLower(question), "doi") {
			var matches []Source
			for id := 1; id <= 3; id++ {
				if source, ok := sources[id]; ok && source.Provider == "Crossref" {
					matches = append(matches, source)
				}
			}
			if len(matches) > 0 {
				return "找到了以下公开论文题录供核对。目前的公开证据较少，无法据此验证具体的排班建议。", matches
			}
		}
		return "", nil
	}
	for _, match := range doiInText.FindAllString(text, -1) {
		doi := strings.TrimRight(strings.ToLower(match), ".,;")
		verified := false
		for _, source := range cited {
			metadata := strings.ToLower(source.URL + " " + source.Snippet)
			if strings.Contains(metadata, doi) {
				verified = true
				break
			}
		}
		if !verified {
			return "", nil
		}
	}
	return text, cited
}

// DOI returns the first DOI in a question or search query.
func DOI(text string) string {
	return doiInText.FindString(text)
}

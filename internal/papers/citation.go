package papers

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

var (
	ErrInvalidDOI       = errors.New("请输入完整的 DOI")
	ErrCitationNotFound = errors.New("Crossref 未找到该 DOI 的论文元数据")
)

// Citation holds fields taken from an exact Crossref DOI match.
type Citation struct {
	DOI      string   `json:"doi"`
	Abstract string   `json:"-"`
	Title    string   `json:"title"`
	Authors  []string `json:"authors,omitempty"`
	Year     int      `json:"year,omitempty"`
	Journal  string   `json:"journal,omitempty"`
	Volume   string   `json:"volume,omitempty"`
	Issue    string   `json:"issue,omitempty"`
	Pages    string   `json:"pages,omitempty"`
	Type     string   `json:"type,omitempty"`
}

func (record Citation) Source() Source {
	target := url.URL{Scheme: "https", Host: "doi.org", Path: "/" + record.DOI}
	parts := append([]string(nil), strings.Join(record.Authors, "、"))
	if record.Year > 0 {
		parts = append(parts, strconv.Itoa(record.Year))
	}
	parts = append(parts, record.Journal, record.DOI)
	var details []string
	for _, part := range parts {
		if part != "" {
			details = append(details, part)
		}
	}
	source := Source{Title: record.Title, URL: target.String(), Provider: "Crossref", DOI: record.DOI, Snippet: strings.Join(details, " · ")}
	if record.Abstract != "" {
		source.Abstract, source.AbstractProvider = record.Abstract, "Crossref"
	}
	return source
}

func NormalizeDOI(input string) string {
	input = strings.TrimSpace(input)
	if target, err := url.Parse(input); err == nil &&
		(target.Scheme == "https" || target.Scheme == "http") &&
		strings.EqualFold(target.Host, "doi.org") && target.User == nil {
		input = strings.TrimPrefix(target.Path, "/")
	}
	if len(input) > 255 || DOI(input) != input {
		return ""
	}
	return input
}

func LookupCitation(ctx context.Context, client *http.Client, doi string) (Citation, error) {
	doi = NormalizeDOI(doi)
	if doi == "" {
		return Citation{}, ErrInvalidDOI
	}
	target := url.URL{Scheme: "https", Host: "api.crossref.org", Path: "/works/" + doi}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target.String(), nil)
	if err != nil {
		return Citation{}, err
	}
	req.Header.Set("User-Agent", "RK-Agent/1.0 (citation export)")
	var response struct {
		Message struct {
			DOI      string   `json:"DOI"`
			Abstract string   `json:"abstract"`
			Title    []string `json:"title"`
			Journal  []string `json:"container-title"`
			Type     string   `json:"type"`
			Volume   string   `json:"volume"`
			Issue    string   `json:"issue"`
			Pages    string   `json:"page"`
			Author   []struct {
				Given  string `json:"given"`
				Family string `json:"family"`
				Name   string `json:"name"`
			} `json:"author"`
			Published struct {
				DateParts [][]int `json:"date-parts"`
			} `json:"published"`
		} `json:"message"`
	}
	if err := readSearchResponse(client, req, &response); err != nil {
		var status *searchHTTPError
		if errors.As(err, &status) && status.status == http.StatusNotFound {
			return Citation{}, ErrCitationNotFound
		}
		return Citation{}, err
	}
	row := response.Message
	title := plainSearchText(strings.Join(row.Title, " "))
	if !strings.EqualFold(row.DOI, doi) || title == "" {
		return Citation{}, ErrCitationNotFound
	}
	record := Citation{
		DOI: row.DOI, Title: title, Type: row.Type, Abstract: limitPaperText(row.Abstract, 1600), Journal: plainSearchText(strings.Join(row.Journal, " ")),
		Volume: plainSearchText(row.Volume), Issue: plainSearchText(row.Issue), Pages: plainSearchText(row.Pages),
	}
	for _, author := range row.Author {
		name := plainSearchText(author.Name)
		if name == "" {
			name = plainSearchText(author.Given + " " + author.Family)
		}
		if name != "" {
			record.Authors = append(record.Authors, name)
		}
	}
	if date := row.Published.DateParts; len(date) > 0 && len(date[0]) > 0 {
		record.Year = date[0][0]
	}
	return record, nil
}

// CitationDOIs returns distinct, normalized DOI mentions from an export request.
func CitationDOIs(question string) []string {
	var result []string
	seen := make(map[string]bool)
	for _, match := range doiInText.FindAllString(question, -1) {
		match = strings.TrimRight(match, ".;,")
		for strings.HasSuffix(match, ")") && strings.Count(match, ")") > strings.Count(match, "(") {
			match = strings.TrimSuffix(match, ")")
		}
		doi := NormalizeDOI(match)
		key := strings.ToLower(doi)
		if doi != "" && !seen[key] {
			result = append(result, doi)
			seen[key] = true
		}
	}
	return result
}

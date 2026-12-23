package papers

import (
	"context"
	"encoding/json"
	"encoding/xml"
	"html"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
)

var (
	pmcID    = regexp.MustCompile(`^PMC[0-9]+$`)
	pubmedID = regexp.MustCompile(`^[0-9]+$`)
)

func AsksForText(question string) bool {
	for _, term := range []string{"摘要", "全文", "正文", "开放获取", "研究结论", "研究发现", "主要发现", "abstract", "full text", "open access"} {
		if strings.Contains(strings.ToLower(question), term) {
			return true
		}
	}
	return false
}

func AsksForFullText(question string) bool {
	lower := strings.ToLower(question)
	return strings.Contains(lower, "全文") || strings.Contains(lower, "正文") || strings.Contains(lower, "full text")
}

func Enrich(ctx context.Context, client *http.Client, rows []Source, fullText bool) {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	var dois []string
	for i := 0; i < min(2, len(rows)); i++ {
		if rows[i].DOI != "" {
			dois = append(dois, rows[i].DOI)
		}
	}
	if len(dois) == 0 {
		return
	}
	params := url.Values{"ids": {strings.Join(dois, ",")}, "format": {"json"}, "tool": {"rkagent"}}
	lookupCtx, cancelLookup := context.WithTimeout(ctx, 6*time.Second)
	req, err := http.NewRequestWithContext(lookupCtx, http.MethodGet,
		"https://pmc.ncbi.nlm.nih.gov/tools/idconv/api/v1/articles/?"+params.Encode(), nil)
	var records struct {
		Records []struct {
			DOI   string          `json:"doi"`
			PMCID string          `json:"pmcid"`
			PMID  json.RawMessage `json:"pmid"`
			Live  *bool           `json:"live"`
		} `json:"records"`
	}
	if err == nil {
		err = readSearchResponse(client, req, &records)
	}
	cancelLookup()
	if err != nil {
		return
	}
	for i := 0; i < min(2, len(rows)); i++ {
		item := &rows[i]
		for _, record := range records.Records {
			if item.DOI == "" || !strings.EqualFold(item.DOI, record.DOI) {
				continue
			}
			if pmcID.MatchString(record.PMCID) && (record.Live == nil || *record.Live) {
				item.OpenURL = "https://pmc.ncbi.nlm.nih.gov/articles/" + record.PMCID + "/"
				if fullText {
					pmcCtx, cancelPMC := context.WithTimeout(ctx, 7*time.Second)
					abstract, excerpt := readPMCText(pmcCtx, client, record.PMCID, item.DOI, true)
					cancelPMC()
					if abstract != "" {
						item.Abstract, item.AbstractProvider = abstract, "PMC BioC"
					}
					item.FullTextExcerpt = excerpt
				}
			}
			pmid := strings.Trim(string(record.PMID), "\"")
			if item.Abstract == "" && pubmedID.MatchString(pmid) {
				abstractCtx, cancelAbstract := context.WithTimeout(ctx, 6*time.Second)
				abstract := readPubMedAbstract(abstractCtx, client, pmid, item.DOI)
				cancelAbstract()
				if abstract != "" {
					item.Abstract, item.AbstractProvider = abstract, "PubMed"
				}
			}
			break
		}
	}
}

func readPubMedAbstract(ctx context.Context, client *http.Client, pmid, doi string) string {
	params := url.Values{"db": {"pubmed"}, "id": {pmid}, "retmode": {"xml"}, "tool": {"rkagent"}}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet,
		"https://eutils.ncbi.nlm.nih.gov/entrez/eutils/efetch.fcgi?"+params.Encode(), nil)
	if err != nil {
		return ""
	}
	res, err := client.Do(req)
	if err != nil {
		return ""
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return ""
	}
	var data struct {
		Articles []struct {
			IDs []struct {
				Type  string `xml:"IdType,attr"`
				Value string `xml:",chardata"`
			} `xml:"PubmedData>ArticleIdList>ArticleId"`
			Abstract []struct {
				Text string `xml:",innerxml"`
			} `xml:"MedlineCitation>Article>Abstract>AbstractText"`
		} `xml:"PubmedArticle"`
	}
	if xml.NewDecoder(io.LimitReader(res.Body, 1<<20)).Decode(&data) != nil {
		return ""
	}
	for _, article := range data.Articles {
		for _, id := range article.IDs {
			if id.Type == "doi" && strings.EqualFold(id.Value, doi) {
				var parts []string
				for _, part := range article.Abstract {
					parts = append(parts, part.Text)
				}
				return limitPaperText(strings.Join(parts, " "), 1600)
			}
		}
	}
	return ""
}

type pmcPassage struct {
	Infons map[string]string `json:"infons"`
	Text   string            `json:"text"`
}

func readPMCText(ctx context.Context, client *http.Client, pmcid, doi string, fullText bool) (string, string) {
	// pmcid is matched from an announced PMC link, and only the fixed PMC API is fetched.
	endpoint := "https://www.ncbi.nlm.nih.gov/research/bionlp/RESTful/pmcoa.cgi/BioC_json/" + pmcid + "/unicode"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return "", ""
	}
	var collections []struct {
		Documents []struct {
			Passages []pmcPassage `json:"passages"`
		} `json:"documents"`
	}
	if readSearchResponse(client, req, &collections) != nil {
		return "", ""
	}
	for _, collection := range collections {
		for _, document := range collection.Documents {
			for _, passage := range document.Passages {
				if strings.EqualFold(passage.Infons["article-id_doi"], doi) && doi != "" {
					return pmcEvidence(document.Passages, fullText)
				}
			}
		}
	}
	return "", ""
}

func pmcEvidence(passages []pmcPassage, fullText bool) (string, string) {
	var abstract, findings []string
	for _, passage := range passages {
		text := strings.TrimSpace(passage.Text)
		if text == "" {
			continue
		}
		switch passage.Infons["section_type"] {
		case "ABSTRACT":
			abstract = append(abstract, text)
		case "RESULTS", "DISCUSS", "CONCL":
			if fullText && passage.Infons["type"] == "paragraph" {
				findings = append(findings, "["+passage.Infons["section_type"]+"] "+text)
			}
		}
	}
	return limitPaperText(strings.Join(abstract, " "), 1600), limitPaperText(strings.Join(findings, " "), 1800)
}

func limitPaperText(s string, limit int) string {
	// Provider abstracts may contain JATS wrappers.
	s = strings.Join(strings.Fields(html.UnescapeString(searchMarkup.ReplaceAllString(s, " "))), " ")
	runes := []rune(s)
	if len(runes) > limit {
		return string(runes[:limit]) + "…"
	}
	return s
}

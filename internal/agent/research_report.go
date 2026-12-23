package agent

import "strings"

type ReportSource struct {
	Label string `json:"label"`
	URL   string `json:"url,omitempty"`
}

// ResearchReport contains the same synthesis and citations as the answer in chat.
type PaperComparison struct {
	Title          string `json:"title"`
	Data           string `json:"data"`
	Method         string `json:"method"`
	DataEvidence   string `json:"dataEvidence,omitempty"`
	MethodEvidence string `json:"methodEvidence,omitempty"`
}

type RecommendationItem struct {
	Text    string         `json:"text"`
	Sources []ReportSource `json:"sources"`
}

type ResearchReport struct {
	Comparison          []PaperComparison    `json:"comparison,omitempty"`
	Question            string               `json:"question"`
	Findings            []string             `json:"findings,omitempty"`
	Analysis            string               `json:"analysis"`
	Recommendation      string               `json:"recommendation,omitempty"`
	RecommendationItems []RecommendationItem `json:"recommendationItems,omitempty"`
	Limitation          string               `json:"limitation"`
	Internal            []ReportSource       `json:"internal"`
	Public              []ReportSource       `json:"public"`
}

func (report ResearchReport) chatText() string {
	var labels []string
	for _, group := range [][]ReportSource{report.Internal, report.Public} {
		for _, source := range group {
			labels = append(labels, source.Label)
		}
	}
	lines := append([]string{"综合分析"}, report.Findings...)
	lines = append(lines, report.Analysis)
	for _, paper := range report.Comparison {
		lines = append(lines, paper.Title)
		for _, field := range []struct{ label, value, evidence string }{
			{"数据", paper.Data, paper.DataEvidence},
			{"方法", paper.Method, paper.MethodEvidence},
		} {
			if field.value != field.evidence || field.evidence == "" {
				lines = append(lines, field.label+" · "+field.value)
			}
			if field.evidence != "" {
				lines = append(lines, field.label+"原句 · "+field.evidence)
			}
		}
	}
	for _, item := range report.RecommendationItems {
		sources := make([]string, 0, len(item.Sources))
		for _, source := range item.Sources {
			sources = append(sources, source.Label)
		}
		lines = append(lines, "行动建议 · "+item.Text, "建议依据 · "+strings.Join(sources, "、"))
	}
	if len(report.RecommendationItems) == 0 && report.Recommendation != "" {
		lines = append(lines, "行动建议 · "+report.Recommendation)
	}
	lines = append(lines, "依据 · "+strings.Join(labels, "、"), "局限 · "+report.Limitation)
	return strings.Join(lines, "\n")
}

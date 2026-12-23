package agent

import (
	"errors"
	"rk-agent/internal/knowledge"
	"rk-agent/internal/papers"
	"strings"
	"testing"
)

func TestSynthesisRequiresCitationsToContentFromBothSources(t *testing.T) {
	evidence := collectSynthesisEvidence(
		[]knowledge.Chunk{{Paper: "运营手册", Page: 3, Text: "柜台订单 108 笔。"}},
		[]papers.Source{
			{Title: "题录", DOI: "10.1234/metadata", Snippet: "题录内容"},
			{Title: "餐厅预测", DOI: "10.1234/research", Abstract: "使用历史订单预测需求。"},
		},
	)
	if len(evidence.Public) != 1 {
		t.Fatalf("可用公开证据 = %#v", evidence.Public)
	}
	answer := synthesisAnswer{
		Analysis: "根据高峰时段调配人手。", Limitation: "尚缺少处理时长。",
		InternalRefs: citationIDs{1}, PublicRefs: citationIDs{1},
	}
	report, err := renderSynthesis(answer, evidence, false)
	text := report.chatText()
	if err != nil || !strings.Contains(text, "《运营手册》第 3 页") || !strings.Contains(text, "《餐厅预测》摘要") {
		t.Fatalf("综合分析 = %q, %v", text, err)
	}
	answer.PublicRefs = citationIDs{1, 2}
	if _, err := renderSynthesis(answer, evidence, false); err == nil {
		t.Fatal("接受了超出可用公开证据范围的引用")
	}
	answer.PublicRefs = nil
	if _, err := renderSynthesis(answer, evidence, false); err == nil {
		t.Fatal("接受了缺少公开引用的结论")
	}
}

func TestSynthesisNumbersNeedCitedEvidence(t *testing.T) {
	evidence := synthesisEvidence{
		Internal: []synthesisSource{
			{Label: "原图", Text: "柜台 17—20 时，108 笔。"},
			{Label: "另一张图", Text: "其他门店 180 笔。"},
		},
		Public: []synthesisSource{{Label: "论文摘要", Text: "使用历史数据。"}},
	}
	answer := synthesisAnswer{
		Limitation:   "缺少处理时长。",
		InternalRefs: citationIDs{1}, PublicRefs: citationIDs{1},
	}
	tests := []struct {
		analysis string
		valid    bool
	}{
		{"柜台 １７—２０ 时有 １０８ 笔。", true},
		{"柜台 17—20 时有 10 笔。", false},
		{"柜台 17—20 时有 180 笔。", false},
		{"柜台 17—20 时有 108 笔，建议安排 6 人。", false},
	}
	for _, test := range tests {
		answer.Analysis = test.analysis
		_, err := renderSynthesis(answer, evidence, false)
		if test.valid && err != nil || !test.valid && !errors.Is(err, errUnsupportedSynthesisNumbers) {
			t.Errorf("%q, valid=%t, err=%v", test.analysis, test.valid, err)
		}
	}
}

func TestSynthesisChecksChartSeriesWindowValueAndPeak(t *testing.T) {
	evidence := synthesisEvidence{
		Internal: []synthesisSource{{Label: "原图", Chart: true, Text: "柱状图读取记录（按图例、横轴和柱顶标注），单位：笔\n" +
			"柜台订单最多的时段：17-20 时；最大值：108\n取餐柜订单最多的时段：20-22 时；最大值：74\n" +
			"17-20 时 | 柜台订单：108\n20-22 时 | 柜台订单：46\n17-20 时 | 取餐柜订单：63\n20-22 时 | 取餐柜订单：74"}},
		Public: []synthesisSource{{Label: "论文摘要", Text: "使用历史数据。"}},
	}
	answer := synthesisAnswer{
		Analysis: "按两个岗位各自的高峰安排人力。", Limitation: "缺少处理时长。",
		InternalRefs: citationIDs{1}, PublicRefs: citationIDs{1},
	}
	tests := []struct {
		name  string
		cell  synthesisChartCell
		valid bool
	}{
		{"正确读数", synthesisChartCell{1, "柜台订单", "17—20 时", "108"}, true},
		{"正确数字配错时段", synthesisChartCell{1, "柜台订单", "20—22 时", "108"}, false},
		{"正确数字配错岗位", synthesisChartCell{1, "取餐柜订单", "17—20 时", "108"}, false},
		{"有效读数被误当高峰", synthesisChartCell{1, "柜台订单", "20—22 时", "46"}, false},
		{"引用其他图表", synthesisChartCell{2, "柜台订单", "17—20 时", "108"}, false},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			answer.ChartCells = []synthesisChartCell{test.cell}
			report, err := renderSynthesis(answer, evidence, true)
			text := report.chatText()
			if test.valid {
				if err != nil || !strings.Contains(text, "柜台订单 · 17—20 时 · 108笔") {
					t.Fatalf("有效图表读数未显示: %q, %v", text, err)
				}
			} else if !errors.Is(err, errUnsupportedChartClaim) {
				t.Fatalf("错误图表读数未拦截: %q, %v", text, err)
			}
		})
	}
	answer.ChartCells = nil
	answer.Analysis = "柜台 20—22 时有 108 笔。建议在高峰时段增人。"
	report, err := renderSynthesis(answer, evidence, true)
	text := report.chatText()
	if err != nil || !strings.Contains(text, "柜台订单 · 17—20 时 · 108笔") ||
		!strings.Contains(text, "取餐柜订单 · 20—22 时 · 74笔") ||
		strings.Contains(text, "柜台 20—22") || !strings.Contains(text, "建议在高峰时段增人") {
		t.Fatalf("服务器应采用图表原始高峰并保留建议: %q, %v", text, err)
	}
}

func TestResearchReportKeepsOnlyTheCitedLinks(t *testing.T) {
	evidence := collectSynthesisEvidence(
		[]knowledge.Chunk{
			{Paper: "运营手册", Page: 3, Version: 2, DocumentID: 17, Text: "原始记录"},
			{Paper: "未引用手册", Page: 2, DocumentID: 99, Text: "另一本记录"},
		},
		[]papers.Source{
			{Title: "参考论文", URL: "https://doi.org/10.1234/selected", Abstract: "用于预测需求"},
			{Title: "未引用论文", URL: "https://doi.org/10.1234/other", Abstract: "无关论文"},
		},
	)
	report, err := renderSynthesis(synthesisAnswer{
		Analysis: "根据资料调整排班。", Limitation: "缺少处理时长。",
		InternalRefs: citationIDs{1}, PublicRefs: citationIDs{1},
	}, evidence, false)
	if err != nil || len(report.Internal) != 1 || len(report.Public) != 1 ||
		report.Internal[0].URL != "/api/documents/17/pdf#page=3" || !strings.Contains(report.Internal[0].Label, "v2") ||
		report.Public[0].URL != "https://doi.org/10.1234/selected" || report.Limitation != "缺少处理时长。" {
		t.Fatalf("报告证据或局限性不正确: %#v, %v", report, err)
	}
}

func TestSynthesisRetainsRecommendationDraftForReview(t *testing.T) {
	evidence := synthesisEvidence{
		Internal: []synthesisSource{{Label: "客流表", Text: "柜台 108 笔"}},
		Public:   []synthesisSource{{Label: "公开论文", Text: "历史销售可用于预测"}},
	}
	answer := synthesisAnswer{
		Analysis: "销售预测可以辅助排班。", Limitation: "缺少平均处理时长。",
		Recommendation: "柜台高峰配置 6 人。", InternalRefs: citationIDs{1}, PublicRefs: citationIDs{1},
	}
	report, err := renderSynthesis(answer, evidence, false)
	if err != nil || !strings.Contains(report.chatText(), "行动建议 · "+answer.Recommendation) {
		t.Fatalf("行动建议未单独显示：%#v，%v", report, err)
	}
}

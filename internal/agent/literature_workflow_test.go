package agent

import (
	"context"
	"testing"

	"rk-agent/internal/knowledge"
	"rk-agent/internal/papers"
)

func TestLiteratureWorkflowDependencies(t *testing.T) {
	for _, test := range []struct {
		name          string
		internalReady bool
		papers        int
		wantPublic    bool
		wantReport    bool
	}{
		{"两篇都可用", true, 2, true, true},
		{"只有一篇摘要", true, 1, true, false},
		{"没有内部证据", false, 2, false, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			localPassed, searched, compared := false, false, false
			last := map[string]string{}
			question := "先查内部手册；再查两篇公开论文（公开主题：restaurant demand forecasting）；比较数据和方法"
			plan, ok := planLiteratureWorkflow(question)
			if !ok {
				t.Fatal("没有拆分显式依赖任务")
			}
			result, err := executeLiteratureWorkflow(t.Context(), question, plan, func(p Progress) error {
				last[p.Step] = p.Status
				return nil
			}, literatureDependencies{
				internal: func(_ context.Context, q string) (Answer, error) {
					if q != "先查内部手册" {
						t.Fatalf("内部问题错误: %q", q)
					}
					localPassed = test.internalReady
					if !localPassed {
						return Answer{}, nil
					}
					return Answer{Text: "内部原文", Sources: []knowledge.Chunk{{Paper: "手册", Text: "内部数据"}}}, nil
				},
				public: func(_ context.Context, queries []string) ([]papers.Source, error) {
					searched = true
					if !localPassed || len(queries) != 1 || queries[0] != "restaurant demand forecasting" {
						t.Fatalf("公开查询未正确隔离: %v", queries)
					}
					found := []papers.Source{{DOI: "10.1234/a", Abstract: "摘要一"}, {DOI: "10.1234/b"}}
					if test.papers == 2 {
						found[1].Abstract = "摘要二"
					}
					return found, nil
				},
				compare: func(_ context.Context, _ string, evidence synthesisEvidence) (ResearchReport, error) {
					compared = true
					if !evidence.ComparePapers || len(evidence.Public) != 2 {
						t.Fatalf("对照证据不足: %#v", evidence)
					}
					return ResearchReport{Analysis: "比较完成", Comparison: []PaperComparison{{Title: "一"}, {Title: "二"}}}, nil
				},
				paused: func() bool { return false },
				review: func(_ context.Context, _ ResearchReport) error { return nil },
			})
			if err != nil || searched != test.wantPublic || compared != test.wantReport || (result.Report != nil) != test.wantReport {
				t.Fatalf("状态 = %v, 报告 = %v, 错误 = %v", last, result.Report, err)
			}
			if !test.wantReport && last["comparison"] != "skipped" {
				t.Fatalf("应跳过对照: %v", last)
			}
		})
	}
}

func TestPaperComparisonRejectsDuplicateSource(t *testing.T) {
	sources := []synthesisSource{{Label: "论文一", Text: "样本 120 份"}, {Label: "论文二", Text: "样本 80 份"}}
	input := synthesisAnswer{PublicRefs: citationIDs{1, 2}, Comparison: []paperComparisonInput{
		{SourceID: 1, Data: "120 份样本", Method: "回归", DataExcerptID: 1, MethodExcerptID: 1},
		{SourceID: 1, Data: "120 份样本", Method: "回归", DataExcerptID: 1, MethodExcerptID: 1},
	}}
	if _, err := renderPaperComparison(input, sources, false); err == nil {
		t.Fatal("重复引用了一篇论文")
	}
	input.Comparison[1] = paperComparisonInput{SourceID: 2, Data: "120 份样本", Method: "回归", DataExcerptID: 1, MethodExcerptID: 1}
	if _, err := renderPaperComparison(input, sources, false); err == nil {
		t.Fatal("把第一篇的数据配给了第二篇")
	}
	input.Comparison[1].Data = "80 份样本"
	if comparison, err := renderPaperComparison(input, sources, false); err != nil || len(comparison) != 2 || comparison[1].DataEvidence != "样本 80 份" {
		t.Fatalf("合法对照未成功: %#v %v", comparison, err)
	}
}

func TestComparisonCannotBorrowExcerptNumberFromOtherPaper(t *testing.T) {
	sources := []synthesisSource{
		{Label: "论文一", Text: "Sales records were used. Correlation was 0.79. A regression model was fitted."},
		{Label: "论文二", Text: "Inventory logs were used."},
	}
	answer := synthesisAnswer{PublicRefs: citationIDs{1, 2}, Comparison: []paperComparisonInput{
		{SourceID: 1, Data: "销售记录", Method: "回归", DataExcerptID: 1, MethodExcerptID: 3},
		{SourceID: 2, Data: "库存记录", Method: "摘要未说明", DataExcerptID: 1, MethodExcerptID: 3},
	}}
	if _, err := renderPaperComparison(answer, sources, false); err == nil {
		t.Fatal("论文二借用了论文一的原句编号")
	}
	answer.Comparison[1].MethodExcerptID = 1
	got, err := renderPaperComparison(answer, sources, false)
	if err != nil || got[0].MethodEvidence != "A regression model was fitted." || got[1].DataEvidence != "Inventory logs were used." {
		t.Fatalf("原句解析不正确: %#v %v", got, err)
	}
}

func TestPaperComparisonRepairUsesOnlySelectedSourceSentences(t *testing.T) {
	sources := []synthesisSource{
		{Label: "论文一", Text: "Sales records were used. A regression model was fitted."},
		{Label: "论文二", Text: "Inventory logs were used. The authors used a neural network."},
	}
	answer := synthesisAnswer{PublicRefs: citationIDs{1, 2}, Comparison: []paperComparisonInput{
		{SourceID: 2, Data: "编造了 200 份记录", DataExcerptID: 1, MethodExcerptID: 2},
		{SourceID: 1, DataExcerptID: 1, MethodExcerptID: 2},
	}}
	got, err := renderPaperComparison(answer, sources, true)
	if err != nil {
		t.Fatal(err)
	}
	if got[0].Method != "A regression model was fitted." ||
		got[1].Data != "Inventory logs were used." || got[1].Data != got[1].DataEvidence {
		t.Fatalf("修订未按论文返回原句: %#v", got)
	}
	answer.Comparison[0].MethodExcerptID = 3
	if _, err := renderPaperComparison(answer, sources, true); err == nil {
		t.Fatal("修订接受了不存在的原句编号")
	}
}

type testLiteratureEvidence map[string]Answer

func (s testLiteratureEvidence) Load(_ context.Context, stage, binding string) (Answer, bool, error) {
	answer, found := s[stage+" "+binding]
	return answer, found, nil
}

func (s testLiteratureEvidence) Save(_ context.Context, stage, binding string, answer Answer) (Answer, error) {
	s[stage+" "+binding] = answer
	return answer, nil
}

func TestLiteratureResumeReusesOnlyCompletedEvidenceAndStillReviews(t *testing.T) {
	var internalCalls, publicCalls, drafts, reviews int
	plan := literaturePlan{internal: "查手册", queries: []string{"restaurant demand forecasting"}}
	binding, err := researchEvidenceBinding("对照两篇论文", plan.internal, plan.queries, []int64{17})
	if err != nil {
		t.Fatal(err)
	}
	deps := literatureDependencies{
		store:   testLiteratureEvidence{},
		binding: binding,
		internal: func(context.Context, string) (Answer, error) {
			internalCalls++
			return Answer{Text: "内部依据", Sources: []knowledge.Chunk{{Paper: "手册", Text: "原文"}}}, nil
		},
		public: func(context.Context, []string) ([]papers.Source, error) {
			publicCalls++
			rows := []papers.Source{{DOI: "10.1234/a", Abstract: "摘要一"}}
			if publicCalls > 1 {
				rows = append(rows, papers.Source{DOI: "10.1234/b", Abstract: "摘要二"})
			}
			return rows, nil
		},
		compare: func(context.Context, string, synthesisEvidence) (ResearchReport, error) {
			drafts++
			return ResearchReport{Comparison: []PaperComparison{{Title: "A"}, {Title: "B"}}}, nil
		},
		review: func(context.Context, ResearchReport) error { reviews++; return nil },
		paused: func() bool { return false },
	}
	for i := range 3 {
		answer, err := executeLiteratureWorkflow(t.Context(), "对照两篇论文", plan, nil, deps)
		if err != nil || (answer.Report != nil) != (i > 0) || answer.LiteratureRetry != (i == 0) {
			t.Fatalf("第 %d 次对照错误: %#v %v", i+1, answer, err)
		}
	}
	if internalCalls != 1 || publicCalls != 2 || drafts != 2 || reviews != 2 {
		t.Fatalf("续跑跳过了错误阶段: %d %d %d %d", internalCalls, publicCalls, drafts, reviews)
	}
	deps.binding, err = researchEvidenceBinding("对照两篇论文", plan.internal, plan.queries, []int64{18})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := executeLiteratureWorkflow(t.Context(), "对照两篇论文", plan, nil, deps); err != nil || internalCalls != 2 || publicCalls != 3 {
		t.Fatalf("PDF 版本变化后没有重新取证: %d %d %v", internalCalls, publicCalls, err)
	}
}

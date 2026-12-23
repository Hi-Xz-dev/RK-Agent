package agent

import (
	"context"
	"errors"
	"testing"

	"rk-agent/internal/knowledge"
	"rk-agent/internal/papers"
)

func TestPaperReviewRequiresExplicitVerdict(t *testing.T) {
	for _, input := range []string{`{}`, `{"supported":null}`, `{"supported":"true"}`} {
		if _, err := parsePaperReview(input); err == nil {
			t.Fatalf("接受无效判定 %s", input)
		}
	}
	if supported, err := parsePaperReview(`{"supported":false}`); err != nil || supported {
		t.Fatalf("未正确读取拒绝判定: %v, %v", supported, err)
	}
	if supported, err := parsePaperReview(`{"supported":true}`); err != nil || !supported {
		t.Fatalf("未正确读取通过判定: %v, %v", supported, err)
	}
}

func TestPaperReviewChecksNumbersAgainstSelectedExcerpt(t *testing.T) {
	claims := []paperClaim{{ID: 1, Claim: "使用 200 份样本", Evidence: "This study collected 100 records."}}
	if err := checkPaperClaimNumbers(claims); !errors.Is(err, errUnsupportedPaperClaim) {
		t.Fatalf("错误样本数未被拦截: %v", err)
	}
}

func TestRejectedReviewWithholdsReportKeepsEvidence(t *testing.T) {
	state := ""
	answer, err := executeLiteratureWorkflow(t.Context(), "对照两篇论文", literaturePlan{
		internal: "查手册", queries: []string{"restaurant demand forecasting"},
	}, func(progress Progress) error {
		if progress.Step == "paper_review" {
			state = progress.Status
		}
		return nil
	}, literatureDependencies{
		internal: func(context.Context, string) (Answer, error) {
			return Answer{Text: "内部结论", Sources: []knowledge.Chunk{{Paper: "手册", Text: "内部原文"}}}, nil
		},
		public: func(context.Context, []string) ([]papers.Source, error) {
			return []papers.Source{{DOI: "10.1234/a", Abstract: "摘要一"}, {DOI: "10.1234/b", Abstract: "摘要二"}}, nil
		},
		compare: func(context.Context, string, synthesisEvidence) (ResearchReport, error) {
			return ResearchReport{Comparison: []PaperComparison{{Title: "一"}, {Title: "二"}}}, nil
		},
		review: func(context.Context, ResearchReport) error { return errUnsupportedPaperClaim },
		paused: func() bool { return false },
	})
	if err != nil || answer.Report != nil || len(answer.Sources) != 1 || len(answer.WebSources) != 2 || state != "claim_unverified" {
		t.Fatalf("验收结果: %#v，复核状态 %s，错误 %v", answer, state, err)
	}
}

func TestRejectedPaperClaimIsRewrittenOnceAndReviewedAgain(t *testing.T) {
	var drafts, reviews int
	answer, err := executeLiteratureWorkflow(t.Context(), "对照两篇论文", literaturePlan{
		internal: "查手册", queries: []string{"restaurant demand forecasting"},
	}, nil, literatureDependencies{
		internal: func(context.Context, string) (Answer, error) {
			return Answer{Text: "内部结果", Sources: []knowledge.Chunk{{Paper: "手册", Text: "内部原文"}}}, nil
		},
		public: func(context.Context, []string) ([]papers.Source, error) {
			return []papers.Source{{DOI: "10.1234/a", Abstract: "摘要一"}, {DOI: "10.1234/b", Abstract: "摘要二"}}, nil
		},
		compare: func(_ context.Context, _ string, evidence synthesisEvidence) (ResearchReport, error) {
			drafts++
			if (evidence.ReviewFeedback != "") != (drafts > 1) {
				t.Fatal("没有正确传递重写要求")
			}
			candidate := ResearchReport{Analysis: "首次草稿", Comparison: []PaperComparison{{Title: "一"}, {Title: "二"}}}
			if drafts > 1 {
				candidate.Analysis = "修订草稿"
			}
			return candidate, nil
		},
		review: func(_ context.Context, report ResearchReport) error {
			reviews++
			if report.Analysis == "首次草稿" {
				return errUnsupportedPaperClaim
			}
			return nil
		},
		paused: func() bool { return false },
	})
	if err != nil || drafts != 2 || reviews != 2 || answer.Report == nil || answer.Report.Analysis != "修订草稿" {
		t.Fatalf("重写与复核结果: %#v，%v，%d/%d", answer.Report, err, drafts, reviews)
	}
}

func TestInvalidDraftAndReviewShareOneRepair(t *testing.T) {
	var drafts, reviews int
	answer, err := executeLiteratureWorkflow(t.Context(), "对照两篇论文", literaturePlan{
		internal: "查手册", queries: []string{"restaurant demand forecasting"},
	}, nil, literatureDependencies{
		internal: func(context.Context, string) (Answer, error) {
			return Answer{Text: "内部结果", Sources: []knowledge.Chunk{{Paper: "手册", Text: "内部原文"}}}, nil
		},
		public: func(context.Context, []string) ([]papers.Source, error) {
			return []papers.Source{{DOI: "10.1234/a", Abstract: "摘要一"}, {DOI: "10.1234/b", Abstract: "摘要二"}}, nil
		},
		compare: func(_ context.Context, _ string, evidence synthesisEvidence) (ResearchReport, error) {
			drafts++
			if drafts == 1 {
				return ResearchReport{}, errUnsupportedSynthesisNumbers
			}
			if evidence.ReviewFeedback == "" {
				t.Fatal("修订草稿没有收到修订要求")
			}
			return ResearchReport{Comparison: []PaperComparison{{Title: "一"}, {Title: "二"}}}, nil
		},
		review: func(context.Context, ResearchReport) error {
			reviews++
			return errUnsupportedPaperClaim
		},
		paused: func() bool { return false },
	})
	if err != nil || drafts != 2 || reviews != 1 || answer.Report != nil || len(answer.WebSources) != 2 {
		t.Fatalf("草稿与复核共享一次修订: %d/%d, %#v, %v", drafts, reviews, answer, err)
	}
}

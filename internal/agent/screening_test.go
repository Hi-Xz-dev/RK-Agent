package agent

import (
	"context"
	"slices"
	"testing"

	"rk-agent/internal/citations"
	"rk-agent/internal/papers"
)

func TestScreeningBindsPerPaperEvidenceAndExportsOnlyIncluded(t *testing.T) {
	records := []papers.Citation{
		{DOI: "10.1234/included", Title: "Historical sales", Abstract: "Historical sales were used to predict demand."},
		{DOI: "10.1234/excluded", Title: "Simulation only", Abstract: "Only simulated demand was used."},
		{DOI: "10.1234/missing", Title: "Metadata only"},
		{DOI: "10.1234/badref", Title: "Unsupported citation", Abstract: "This abstract has one sentence."},
	}
	statuses := []string{"included", "excluded", "pending", "pending"}
	var reviewed int
	var exported []string
	var steps []string
	answer, err := executeScreening(t.Context(), screeningRequest{topic: "demand", criteria: "historical sales"},
		func(p Progress) error {
			steps = append(steps, p.Step+"/"+p.Status)
			return nil
		}, screeningDependencies{
			lookup: func(context.Context, screeningRequest) ([]ScreeningCandidate, error) {
				var rows []ScreeningCandidate
				for _, r := range records {
					rows = append(rows, ScreeningCandidate{r, r.Source()})
				}
				return rows, nil
			},
			review: func(_ context.Context, _ string, excerpts []paperExcerpt) (screeningDecision, error) {
				reviewed++
				switch excerpts[0].Text {
				case records[0].Abstract:
					return screeningDecision{"included", "使用历史销量", 1}, nil
				case records[1].Abstract:
					return screeningDecision{"excluded", "仅使用模拟数据", 1}, nil
				default:
					return screeningDecision{"included", "编号越界", 2}, nil
				}
			},
			export: func(_ context.Context, records []papers.Citation) (citations.Artifact, error) {
				for _, r := range records {
					exported = append(exported, r.DOI)
				}
				return citations.Artifact{Content: "BibTeX"}, nil
			},
		})
	if err != nil || answer.Citation == nil || len(answer.Screening) != len(statuses) || reviewed != 3 ||
		!slices.Equal(exported, []string{records[0].DOI}) {
		t.Fatalf("交付不一致: %#v, %v, %v", answer, exported, err)
	}
	for i, row := range answer.Screening {
		if row.Status != statuses[i] || (i < 2 && row.Evidence != records[i].Abstract) || (i >= 2 && row.Evidence != "") {
			t.Fatalf("第 %d 篇判定或证据错误: %#v", i, row)
		}
	}
	if slices.Index(steps, "screen_lookup/completed") >= slices.Index(steps, "screen_review/running") ||
		slices.Index(steps, "screen_review/completed") >= slices.Index(steps, "screen_export/running") {
		t.Fatalf("依赖顺序错误: %v", steps)
	}
}

func TestScreeningWithoutAbstractSkipsExport(t *testing.T) {
	var exportStatus string
	answer, err := executeScreening(t.Context(), screeningRequest{topic: "demand", criteria: "sales"},
		func(p Progress) error {
			if p.Step == "screen_export" {
				exportStatus = p.Status
			}
			return nil
		}, screeningDependencies{
			lookup: func(context.Context, screeningRequest) ([]ScreeningCandidate, error) {
				return []ScreeningCandidate{{Source: papers.Source{DOI: "10.1234/only-metadata", Title: "Title"}}}, nil
			},
		})
	if err != nil || answer.Citation != nil || len(answer.Screening) != 1 ||
		answer.Screening[0].Status != "pending" || exportStatus != "skipped" {
		t.Fatalf("缺摘要时错误交付: %#v, %v, %s", answer, err, exportStatus)
	}
}

func TestScreeningRequestKeepsConditionsSeparateFromPublicTopic(t *testing.T) {
	request, found := parseScreeningRequest("筛选公开论文；主题：restaurant demand；纳入条件：使用历史销量；且使用气象数据")
	if !found || request.topic != "restaurant demand" || request.criteria != "使用历史销量；且使用气象数据" {
		t.Fatalf("筛选条件被遗漏或混入公开主题: %#v", request)
	}
}

func TestScreeningExportFailurePreservesCompletedRows(t *testing.T) {
	record := papers.Citation{DOI: "10.1234/screened", Title: "Sales", Abstract: "We used sales data."}
	ctx := WithScreeningCheckpoint(t.Context(), func(_ context.Context, rows []ScreeningRow, records []papers.Citation) (citations.Artifact, bool, error) {
		if len(rows) != 1 || rows[0].Evidence != record.Abstract || len(records) != 1 || records[0].DOI != record.DOI {
			t.Errorf("checkpoint input: %#v %#v", rows, records)
		}
		return citations.Artifact{}, true, context.DeadlineExceeded
	})
	result, err := executeScreening(ctx, screeningRequest{topic: "sales", criteria: "使用销售数据"}, nil, screeningDependencies{
		lookup: func(context.Context, screeningRequest) ([]ScreeningCandidate, error) {
			return []ScreeningCandidate{{record, record.Source()}}, nil
		},
		review: func(context.Context, string, []paperExcerpt) (screeningDecision, error) {
			return screeningDecision{"included", "使用了销售数据", 1}, nil
		},
	})
	if err != nil || result.Citation != nil || !result.ScreeningExportRetry || len(result.Screening) != 1 {
		t.Fatalf("初次导出失败后未保留结果或恢复入口: %#v %v", result, err)
	}
}

type testScreeningProgress struct {
	candidates []ScreeningCandidate
	rows       map[string]ScreeningRow
}

func (s *testScreeningProgress) Load(context.Context) ([]ScreeningCandidate, map[string]ScreeningRow, error) {
	return s.candidates, s.rows, nil
}
func (s *testScreeningProgress) SaveCandidates(_ context.Context, rows []ScreeningCandidate) ([]ScreeningCandidate, error) {
	s.candidates = rows
	return rows, nil
}
func (s *testScreeningProgress) SaveRow(_ context.Context, row ScreeningRow) (ScreeningRow, error) {
	s.rows[row.DOI] = row
	return row, nil
}

func TestScreeningResumeSkipsLookupAndCompletedDecisions(t *testing.T) {
	state := &testScreeningProgress{rows: map[string]ScreeningRow{}}
	request := screeningRequest{topic: "sales", criteria: "use sales"}
	var searches, exports int
	reviews := map[string]int{}
	deps := screeningDependencies{
		lookup: func(context.Context, screeningRequest) ([]ScreeningCandidate, error) {
			searches++
			first := papers.Citation{DOI: "10.1234/a", Title: "A", Abstract: "Used sales records."}
			second := papers.Citation{DOI: "10.1234/b", Title: "B", Abstract: "Used simulated records."}
			return []ScreeningCandidate{{first, first.Source()}, {second, second.Source()}}, nil
		},
		review: func(_ context.Context, _ string, excerpts []paperExcerpt) (screeningDecision, error) {
			text := excerpts[0].Text
			reviews[text]++
			if text == "Used sales records." {
				return screeningDecision{"included", "使用销售记录", 1}, nil
			}
			if reviews[text] == 1 {
				return screeningDecision{}, context.DeadlineExceeded
			}
			return screeningDecision{"excluded", "使用模拟数据", 1}, nil
		},
		export: func(_ context.Context, records []papers.Citation) (citations.Artifact, error) {
			exports++
			if len(records) != 1 || records[0].DOI != "10.1234/a" {
				t.Errorf("导出记录不匹配: %v", records)
			}
			return citations.Artifact{Content: "test"}, nil
		},
	}
	initial, err := executeScreening(WithScreeningProgress(t.Context(), state), request, nil, deps)
	if err != nil || !initial.ScreeningReviewRetry || initial.Citation != nil || len(state.rows) != 1 || len(initial.Screening) != 2 {
		t.Fatalf("首次筛选没有保留进度: %#v %v", initial, err)
	}
	final, err := executeScreening(WithScreeningProgress(t.Context(), state), request, nil, deps)
	if err != nil || final.Citation == nil || final.ScreeningReviewRetry || searches != 1 || exports != 1 ||
		reviews["Used sales records."] != 1 || reviews["Used simulated records."] != 2 ||
		len(final.Screening) != 2 || final.Screening[1].Status != "excluded" {
		t.Fatalf("续跑重做了已完成工作: %#v %v %v", final, reviews, err)
	}
}

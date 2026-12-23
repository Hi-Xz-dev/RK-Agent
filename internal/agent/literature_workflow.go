package agent

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"rk-agent/internal/knowledge"
	"rk-agent/internal/ops"
	"rk-agent/internal/papers"
)

type literaturePlan struct {
	queries  []string
	internal string
	public   string
}

func planLiteratureWorkflow(question string) (literaturePlan, bool) {
	if strings.Contains(question, "不要联网") || strings.Contains(question, "只查内部") ||
		(!strings.Contains(question, "两篇") && !strings.Contains(question, "2篇")) ||
		(!strings.Contains(question, "对比") && !strings.Contains(question, "比较")) {
		return literaturePlan{}, false
	}
	q := strings.NewReplacer(";", "；", "\n", "；", "，再查", "；再查", "，再找", "；再找").Replace(question)
	steps := strings.Split(q, "；")
	if len(steps) < 2 {
		return literaturePlan{}, false
	}
	first, second := strings.TrimSpace(steps[0]), strings.TrimSpace(steps[1])
	if !strings.HasPrefix(first, "先") || (!strings.Contains(first, "内部") &&
		!strings.Contains(first, "知识库") && !strings.Contains(first, "手册") && !strings.Contains(first, "已上传")) ||
		!strings.HasPrefix(second, "再") || !strings.Contains(second, "公开") {
		return literaturePlan{}, false
	}
	return literaturePlan{internal: first, public: second}, true
}

func (plan literaturePlan) publicQueries() []string {
	if len(plan.queries) > 0 {
		return plan.queries
	}
	if dois := papers.CitationDOIs(plan.public); len(dois) > 0 {
		return dois[:min(len(dois), 2)]
	}
	for _, marker := range []string{"公开主题：", "公开主题:", "主题：", "主题:"} {
		if _, topic, ok := strings.Cut(plan.public, marker); ok {
			topic = strings.Trim(strings.TrimSpace(topic), "）)》”\"")
			if topic != "" && len([]rune(topic)) <= 200 {
				return []string{topic}
			}
		}
	}
	return nil
}

func hasWorkflowEvidence(question string, answer Answer) bool {
	if answer.SourceOnly || len(answer.Sources) == 0 || strings.TrimSpace(answer.Text) == "" ||
		strings.HasPrefix(strings.TrimSpace(answer.Text), "已检索的资料不足") {
		return false
	}
	if !knowledge.IsChartQuestion(question) {
		return true
	}
	for _, source := range answer.Sources {
		if source.Chart {
			return true
		}
	}
	return false
}

type literatureDependencies struct {
	store    ResearchEvidenceStore
	binding  string
	internal func(context.Context, string) (Answer, error)
	public   func(context.Context, []string) ([]papers.Source, error)
	compare  func(context.Context, string, synthesisEvidence) (ResearchReport, error)
	review   func(context.Context, ResearchReport) error
	verify   recommendationVerifier
	paused   func() bool
}

func runLiteratureWorkflow(ctx context.Context, retrieval knowledge.Client, question string, plan literaturePlan, progress func(Progress) error) (Answer, error) {
	retrieval, store, binding := prepareResearchEvidence(ctx, retrieval, "literature", question, plan.internal, plan.publicQueries())
	return executeLiteratureWorkflow(ctx, question, plan, progress, literatureDependencies{
		store:   store,
		binding: binding,
		internal: func(ctx context.Context, question string) (Answer, error) {
			return runSourceAgent(ctx, retrieval, question, "", sourceInternal)
		},
		public: func(ctx context.Context, queries []string) ([]papers.Source, error) {
			return collectWorkflowPapers(ctx, retrieval.HTTPClient(), queries)
		},
		compare: synthesizeResearch,
		review:  reviewPaperComparison,
		verify:  verifyRecommendations,
		paused:  func() bool { return ops.SynthesisPaused(ops.SynthesisPauseFile) },
	})
}

func collectWorkflowPapers(ctx context.Context, client *http.Client, queries []string) ([]papers.Source, error) {
	type lookup struct {
		rows []papers.Source
		err  error
	}
	results := make([]lookup, len(queries))
	var pending sync.WaitGroup
	for index, query := range queries {
		pending.Go(func() {
			lookupCtx, cancel := context.WithTimeout(ctx, 14*time.Second)
			defer cancel()
			if doi := papers.NormalizeDOI(query); doi != "" {
				record, err := papers.LookupCitation(lookupCtx, client, doi)
				results[index].err = err
				if err == nil {
					results[index].rows = []papers.Source{record.Source()}
				}
				return
			}
			results[index].rows, results[index].err = papers.Search(lookupCtx, client, query, "")
		})
	}
	pending.Wait()
	var sources []papers.Source
	seen := make(map[string]bool)
	var searchErr error
	for _, result := range results {
		searchErr = errors.Join(searchErr, result.err)
		for _, row := range result.rows {
			key := strings.ToLower(row.DOI)
			if key != "" && !seen[key] {
				seen[key] = true
				sources = append(sources, row)
			}
		}
	}
	for attempt := 0; attempt < 2 && ctx.Err() == nil; attempt++ {
		var missing []papers.Source
		var indices []int
		for i, source := range sources {
			if source.Abstract == "" && source.FullTextExcerpt == "" && len(missing) < 2 {
				missing = append(missing, source)
				indices = append(indices, i)
			}
		}
		if len(missing) == 0 {
			break
		}
		papers.Enrich(ctx, client, missing, false)
		for i, index := range indices {
			sources[index] = missing[i]
		}
	}
	return sources, searchErr
}

func executeLiteratureWorkflow(ctx context.Context, question string, plan literaturePlan, progress func(Progress) error, deps literatureDependencies) (Answer, error) {
	queries := plan.publicQueries()
	if len(queries) == 0 {
		return Answer{Text: "请在公开查找步骤用「公开主题：」标出关键词，或提供论文 DOI。"}, nil
	}
	report := func(step, status string) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if progress != nil {
			return progress(Progress{Step: step, Status: status})
		}
		return nil
	}
	for _, step := range []string{"internal", "public", "comparison"} {
		if err := report(step, "pending"); err != nil {
			return Answer{}, err
		}
	}
	finish := func(stage, status string, start time.Time) error {
		ops.LogStage(ctx, stage, status, start)
		return report(stage, status)
	}

	var internalSaved, publicSaved bool
	internalValid := func(answer Answer) bool { return hasWorkflowEvidence(plan.internal, answer) }
	publicValid := func(answer Answer) bool { return len(collectSynthesisEvidence(nil, answer.WebSources).Public) >= 2 }
	runInternal := func(ctx context.Context) stepOutcome {
		answer, err := deps.internal(ctx, plan.internal)
		status := "completed"
		switch {
		case err != nil && !errors.Is(err, ErrDidNotSearch):
			status = ops.FailureStatus(err)
		case err != nil || !hasWorkflowEvidence(plan.internal, answer):
			status = "no_sources"
		}
		return stepOutcome{answer, status}
	}
	runPublic := func(ctx context.Context) stepOutcome {
		sources, err := deps.public(ctx, queries)
		status := "completed"
		switch len(collectSynthesisEvidence(nil, sources).Public) {
		case 0:
			status = "no_sources"
			if err != nil {
				status = ops.FailureStatus(err)
			}
		case 1:
			status = "partial"
		}
		return stepOutcome{Answer{WebSources: sources}, status}
	}
	results, err := executeResearchSteps(ctx, []researchStep{
		{PlanStep: PlanStep{ID: "internal"}, timeout: 60 * time.Second, run: func(ctx context.Context) stepOutcome {
			outcome, saved := checkpointEvidenceStage(ctx, deps.store, deps.binding, "literature", "internal", internalValid, runInternal)
			internalSaved = saved
			return outcome
		}},
		{PlanStep: PlanStep{ID: "public", After: []string{"internal"}}, timeout: 40 * time.Second, run: func(ctx context.Context) stepOutcome {
			outcome, saved := checkpointEvidenceStage(ctx, deps.store, deps.binding, "literature", "public", publicValid, runPublic)
			publicSaved = saved
			return outcome
		}},
	}, report)
	result := results["internal"].answer
	if err != nil {
		return result, err
	}
	result.LiteratureRetry = internalSaved || publicSaved
	if results["internal"].status != "completed" {
		result.Text = "内部步骤未取得可用依据，已跳过公开检索和两篇论文对照。"
		return result, report("comparison", "skipped")
	}
	result.Tools = append(result.Tools, papers.ToolName)
	result.WebSources = results["public"].answer.WebSources
	evidence := collectSynthesisEvidence(result.Sources, result.WebSources)
	if results["public"].status != "completed" {
		result.Text += fmt.Sprintf("\n\n取得 %d 篇可用公开论文内容，至少需要两篇才能对照。", len(evidence.Public))
		return result, report("comparison", "skipped")
	}
	if deps.paused() {
		result.Text += "\n\n综合功能已暂停，两路证据仍可查看。"
		return result, report("comparison", "disabled")
	}
	if err := report("comparison", "running"); err != nil {
		return result, err
	}
	started := time.Now()
	evidence.Public = evidence.Public[:2]
	evidence.ComparePapers = true
	evidence.ChartPeaks = knowledge.IsChartQuestion(plan.internal) && strings.Contains(plan.internal, "高峰")
	draft := func(ctx context.Context) (ResearchReport, error) {
		research, err := deps.compare(ctx, question, evidence)
		if err != nil {
			return ResearchReport{}, err
		}
		if len(research.Comparison) != 2 {
			return ResearchReport{}, errors.New("论文对照缺少两篇记录")
		}
		if asksForRecommendation(question) && strings.TrimSpace(research.Recommendation) == "" {
			return ResearchReport{}, errMissingRecommendation
		}
		return research, nil
	}
	compareCtx, cancel := context.WithTimeout(ctx, 35*time.Second)
	research, compareErr := draft(compareCtx)
	cancel()
	if compareErr != nil && ctx.Err() == nil && !deps.paused() {
		if err := report("comparison", "repairing"); err != nil {
			return result, err
		}
		evidence.ReviewFeedback = "初稿未通过报告结构或数字检查。请直接选择数据和方法原句，保留两篇各自的来源和任务要求。结论和建议遵守数字限制。"
		repairCtx, stopRepair := context.WithTimeout(ctx, 32*time.Second)
		research, compareErr = draft(repairCtx)
		stopRepair()
	}
	status := "finished"
	switch {
	case deps.paused():
		status = "disabled"
		result.Text += "\n\n综合功能已暂停，两路证据仍可查看。"
	case compareErr != nil:
		status = "incomplete"
		result.Text += "\n\n未能生成通过校验的论文对照报告，已保留内部答案和公开来源。"
	}
	if err := finish("comparison", status, started); err != nil || status != "finished" {
		return result, err
	}
	if err := report("paper_review", "running"); err != nil {
		return result, err
	}
	started = time.Now()
	reviewCtx, cancel := context.WithTimeout(ctx, 18*time.Second)
	reviewErr := deps.review(reviewCtx, research)
	cancel()
	if errors.Is(reviewErr, errUnsupportedPaperClaim) && evidence.ReviewFeedback == "" && !deps.paused() {
		if err := report("paper_review", "repairing"); err != nil {
			return result, err
		}
		repairCtx, stopRepair := context.WithTimeout(ctx, 32*time.Second)
		evidence.ReviewFeedback = paperRepairFeedback(reviewErr)
		repaired, repairErr := draft(repairCtx)
		if repairErr == nil {
			research, reviewErr = repaired, deps.review(repairCtx, repaired)
		}
		stopRepair()
	}
	switch {
	case deps.paused():
		status = "disabled"
		result.Text += "\n\n综合功能已暂停，两路证据仍可查看。"
	case errors.Is(reviewErr, errUnsupportedPaperClaim):
		status = "claim_unverified"
		result.Text += "\n\n论文对照中有归纳未通过原句复核，已保留内部答案与公开来源。"
	case reviewErr != nil:
		status = ops.FailureStatus(reviewErr)
		result.Text += "\n\n论文对照未完成证据复核，已保留内部答案与公开来源。"
	}
	if err := finish("paper_review", status, started); err != nil || status != "finished" {
		return result, err
	}
	recommendationErr, progressErr := finalizeRecommendations(ctx, question, &research, evidence, deps.verify, deps.paused, report)
	if progressErr != nil {
		return result, progressErr
	}
	switch {
	case errors.Is(recommendationErr, errRecommendationPaused):
		result.Text += "\n\n综合功能已暂停，两路证据仍可查看。"
	case recommendationErr != nil:
		result.Text += "\n\n行动建议未通过依据核对，已保留内部答案与公开来源。"
	default:
		result.Report = &research
		result.LiteratureRetry = false
		result.Text = research.chatText()
	}
	return result, nil
}

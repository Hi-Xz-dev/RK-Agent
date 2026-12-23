package agent

import (
	"context"
	"errors"
	"rk-agent/internal/knowledge"
	"rk-agent/internal/ops"
	"rk-agent/internal/papers"
	"strings"
	"time"
)

var errResearchUnavailable = errors.New("两路科研检索均未完成")

type Progress struct {
	Step   string `json:"step"`
	Status string `json:"status"`
	Detail string `json:"detail,omitempty"`
}

// runResearchTask executes the two independent questions identified by splitExplicitSources.
// Only the public question is passed to the agent that has an external search tool.
func runResearchTask(ctx context.Context, retrieval knowledge.Client, question, local, public string, progress func(Progress) error) (Answer, error) {
	retrieval, store, binding := prepareResearchEvidence(ctx, retrieval, "research", question, local, []string{public})
	return executeResearchTask(ctx, question, local, public, progress, researchTaskDependencies{
		store:   store,
		binding: binding,
		lookup: func(ctx context.Context, query string, scope sourceScope) (Answer, error) {
			return runSourceAgent(ctx, retrieval, query, "", scope)
		},
		synthesize: synthesizeResearch,
		verify:     verifyRecommendations,
		paused:     func() bool { return ops.SynthesisPaused(ops.SynthesisPauseFile) },
	})
}

type researchTaskDependencies struct {
	store      ResearchEvidenceStore
	binding    string
	lookup     func(context.Context, string, sourceScope) (Answer, error)
	synthesize func(context.Context, string, synthesisEvidence) (ResearchReport, error)
	verify     recommendationVerifier
	paused     func() bool
}

func executeResearchTask(ctx context.Context, question, local, public string, progress func(Progress) error, deps researchTaskDependencies) (Answer, error) {
	synthesize := asksForSynthesis(question)
	if synthesize && !papers.AsksForText(public) && (strings.Contains(public, "论文") || strings.Contains(public, "文献")) {
		public += "，提取可用的论文摘要"
	}
	report := func(id, status string) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if progress != nil {
			return progress(Progress{Step: id, Status: status})
		}
		return nil
	}
	for _, id := range []string{"public", "internal"} {
		if err := report(id, "pending"); err != nil {
			return Answer{}, err
		}
	}

	if synthesize {
		if err := report("synthesis", "pending"); err != nil {
			return Answer{}, err
		}
	}

	lookupTimeout := 80 * time.Second
	if synthesize {
		lookupTimeout = 70 * time.Second
	}
	lookup := func(ctx context.Context, query string, scope sourceScope) stepOutcome {
		answer, err := deps.lookup(ctx, query, scope)
		switch {
		case err != nil:
			return stepOutcome{Answer{Text: "这一步暂时未能完成。"}, ops.FailureStatus(err)}
		case len(answer.Sources) == 0 && len(answer.WebSources) == 0:
			return stepOutcome{answer, "no_sources"}
		default:
			return stepOutcome{answer, "completed"}
		}
	}
	var internalSaved, publicSaved bool
	internalValid := func(answer Answer) bool { return hasWorkflowEvidence(local, answer) }
	publicValid := func(answer Answer) bool {
		if papers.AsksForFullText(public) {
			for _, source := range answer.WebSources {
				if source.FullTextExcerpt != "" {
					return true
				}
			}
			return false
		}
		if synthesize || papers.AsksForText(public) {
			return len(collectSynthesisEvidence(nil, answer.WebSources).Public) > 0
		}
		return len(answer.WebSources) > 0
	}
	results, err := executeResearchSteps(ctx, []researchStep{
		{PlanStep: PlanStep{ID: "public"}, timeout: lookupTimeout, run: func(ctx context.Context) stepOutcome {
			outcome, saved := checkpointEvidenceStage(ctx, deps.store, deps.binding, "research", "public", publicValid, func(ctx context.Context) stepOutcome {
				return lookup(ctx, public, sourcePublic)
			})
			publicSaved = saved
			return outcome
		}},
		{PlanStep: PlanStep{ID: "internal"}, timeout: lookupTimeout, run: func(ctx context.Context) stepOutcome {
			outcome, saved := checkpointEvidenceStage(ctx, deps.store, deps.binding, "research", "internal", internalValid, func(ctx context.Context) stepOutcome {
				return lookup(ctx, local, sourceInternal)
			})
			internalSaved = saved
			return outcome
		}},
	}, report)
	if err != nil {
		return Answer{}, err
	}
	failed := func(status string) bool { return status != "completed" && status != "no_sources" }
	if failed(results["internal"].status) && failed(results["public"].status) {
		if synthesize {
			ops.LogStage(ctx, "synthesis", "skipped", time.Now())
			if err := report("synthesis", "skipped"); err != nil {
				return Answer{}, err
			}
		}
		return Answer{}, errResearchUnavailable
	}
	web, internal := results["public"].answer, results["internal"].answer
	internal.ResearchRetry = (publicSaved || internalSaved) && (synthesize || !publicValid(web) || !internalValid(internal))

	internal.Text = "知识库\n" + internal.Text + "\n\n公开资料\n" + web.Text
	internal.Tools = append(web.Tools, internal.Tools...)
	internal.WebSources = web.WebSources
	if !synthesize {
		return internal, nil
	}
	synthesisStarted := time.Now()
	finishSynthesis := func(status string) (Answer, error) {
		ops.LogStage(ctx, "synthesis", status, synthesisStarted)
		return internal, report("synthesis", status)
	}
	if deps.paused() {
		internal.Text += "\n\n综合分析\n综合功能已暂停。两路检索结果仍可查看。"
		return finishSynthesis("disabled")
	}
	evidence := collectSynthesisEvidence(internal.Sources, web.WebSources)
	if len(evidence.Internal) == 0 || len(evidence.Public) == 0 {
		internal.Text += "\n\n综合分析\n综合分析需要可引用的内部原文和公开内容。当前资料缺少其中一类。"
		return finishSynthesis("skipped")
	}
	if err := report("synthesis", "running"); err != nil {
		return internal, err
	}
	synthesisCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	researchReport, err := deps.synthesize(synthesisCtx, question, evidence)
	cancel()
	if err == nil && asksForRecommendation(question) && strings.TrimSpace(researchReport.Recommendation) == "" {
		err = errMissingRecommendation
	}
	if deps.paused() {
		internal.Text += "\n\n综合分析\n综合功能已暂停。两路检索结果仍可查看。"
		return finishSynthesis("disabled")
	}
	if err != nil {
		if errors.Is(err, errMissingRecommendation) {
			internal.Text += "\n\n综合分析\n本次未生成行动建议。两路检索结果仍可查看。"
			return finishSynthesis("incomplete")
		}
		if errors.Is(err, errUnsupportedChartClaim) {
			internal.Text += "\n\n综合分析\n综合草稿的图表读数未能与引用图表对应，已保留两路检索结果供核对。"
			return finishSynthesis("chart_unverified")
		}
		if errors.Is(err, errUnsupportedSynthesisNumbers) {
			internal.Text += "\n\n综合分析\n综合草稿含有无法从引用材料中找到的数字，已保留两路检索结果供核对。"
			return finishSynthesis("unverified")
		}
		internal.Text += "\n\n综合分析\n本次未能生成带双来源依据的综合分析。"
		return finishSynthesis(ops.FailureStatus(err))
	}
	reviewErr, progressErr := finalizeRecommendations(ctx, question, &researchReport, evidence, deps.verify, deps.paused, report)
	if progressErr != nil {
		return internal, progressErr
	}
	if errors.Is(reviewErr, errRecommendationPaused) {
		internal.Text += "\n\n综合功能已暂停。两路检索结果仍可查看。"
		return finishSynthesis("disabled")
	}
	if reviewErr != nil {
		internal.Text += "\n\n行动建议未通过依据核对，已保留两路检索结果。"
		return finishSynthesis("recommendation_unverified")
	}
	internal.ResearchRetry = false
	internal.Report = &researchReport
	internal.Text = researchReport.chatText() + "\n\n" + internal.Text
	return finishSynthesis("finished")
}

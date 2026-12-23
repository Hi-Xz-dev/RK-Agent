package agent

import (
	"context"
	"slices"
	"sync/atomic"
	"testing"
	"time"
)

func TestResearchStepsSkipDependentsAndKeepIndependentResults(t *testing.T) {
	var dependentRuns atomic.Int32
	dependent := func(context.Context) stepOutcome {
		dependentRuns.Add(1)
		return stepOutcome{status: "completed"}
	}
	steps := []researchStep{
		{PlanStep: PlanStep{ID: "internal"}, timeout: time.Second, run: func(context.Context) stepOutcome {
			return stepOutcome{status: "no_sources"}
		}},
		{PlanStep: PlanStep{ID: "public", After: []string{"internal"}}, timeout: time.Second, run: dependent},
		{PlanStep: PlanStep{ID: "report", After: []string{"public"}}, timeout: time.Second, run: dependent},
		{PlanStep: PlanStep{ID: "independent"}, timeout: time.Second, run: func(context.Context) stepOutcome {
			return stepOutcome{answer: Answer{Text: "可用资料"}, status: "completed"}
		}},
	}
	var skipped []string
	results, err := executeResearchSteps(t.Context(), steps, func(id, status string) error {
		if status == "skipped" {
			skipped = append(skipped, id)
		}
		return nil
	})
	if err != nil || dependentRuns.Load() != 0 || !slices.Equal(skipped, []string{"public", "report"}) ||
		results["independent"].answer.Text != "可用资料" {
		t.Fatalf("跳过或独立结果错误: %v, %v, %v", results, skipped, err)
	}
}

func TestResearchStepsRejectInvalidPlanBeforeStarting(t *testing.T) {
	run := func(context.Context) stepOutcome { return stepOutcome{} }
	for _, invalid := range []PlanStep{
		{ID: "first"},
		{ID: "second", After: []string{"unknown"}},
		{ID: "second", After: []string{"second"}},
	} {
		_, err := executeResearchSteps(t.Context(), []researchStep{
			{PlanStep: PlanStep{ID: "first"}, timeout: time.Second, run: run},
			{PlanStep: invalid, timeout: time.Second, run: run},
		}, func(string, string) error {
			t.Error("无效计划启动了任务")
			return nil
		})
		if err == nil {
			t.Fatalf("接受了无效计划: %v", invalid)
		}
	}
}

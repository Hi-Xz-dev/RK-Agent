package agent

import (
	"context"
	"fmt"
	"time"

	"rk-agent/internal/ops"
)

type researchStep struct {
	PlanStep
	timeout time.Duration
	run     func(context.Context) stepOutcome
}

type stepOutcome struct {
	answer Answer
	status string
}

// Steps are declared in dependency order. Only this goroutine reports
// progress, so parallel workers never write to the same response stream.
func executeResearchSteps(ctx context.Context, steps []researchStep, progress func(string, string) error) (map[string]stepOutcome, error) {
	declared := make(map[string]bool)
	for _, step := range steps {
		if step.ID == "" || declared[step.ID] || step.run == nil {
			return nil, fmt.Errorf("无效或重复的任务步骤 %q", step.ID)
		}
		for _, dependency := range step.After {
			if !declared[dependency] {
				return nil, fmt.Errorf("步骤 %q 的依赖 %q 尚未声明", step.ID, dependency)
			}
		}
		declared[step.ID] = true
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	type completion struct {
		id      string
		started time.Time
		outcome stepOutcome
	}
	done := make(chan completion, len(steps))
	started := make(map[string]bool)
	results := make(map[string]stepOutcome)
	for len(results) < len(steps) {
		for _, step := range steps {
			if started[step.ID] {
				continue
			}
			ready, supported := true, true
			for _, dependency := range step.After {
				result, exists := results[dependency]
				ready = ready && exists
				supported = supported && result.status == "completed"
			}
			if !ready {
				continue
			}
			started[step.ID] = true
			if !supported {
				results[step.ID] = stepOutcome{status: "skipped"}
				if err := progress(step.ID, "skipped"); err != nil {
					return results, err
				}
				continue
			}
			if err := progress(step.ID, "running"); err != nil {
				return results, err
			}
			go func() {
				started := time.Now()
				stepCtx, stop := context.WithTimeout(ctx, step.timeout)
				defer stop()
				done <- completion{step.ID, started, step.run(stepCtx)}
			}()
		}
		if len(results) == len(steps) {
			break
		}
		select {
		case <-ctx.Done():
			return results, ctx.Err()
		case result := <-done:
			results[result.id] = result.outcome
			ops.LogStage(ctx, result.id, result.outcome.status, result.started)
			if err := progress(result.id, result.outcome.status); err != nil {
				return results, err
			}
		}
	}
	return results, nil
}

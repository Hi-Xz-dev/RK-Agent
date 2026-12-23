package agent

import (
	"context"
	"encoding/json"
	"time"

	"rk-agent/internal/knowledge"
	"rk-agent/internal/ops"
)

type ResearchEvidenceStore interface {
	Load(context.Context, string, string) (Answer, bool, error)
	Save(context.Context, string, string, Answer) (Answer, error)
}

type researchEvidenceKey struct{}

func WithResearchEvidence(ctx context.Context, store ResearchEvidenceStore) context.Context {
	return context.WithValue(ctx, researchEvidenceKey{}, store)
}

func researchEvidenceBinding(question, internal string, queries []string, versions []int64) (string, error) {
	binding, err := json.Marshal(struct {
		Question string
		Internal string
		Queries  []string
		Versions []int64
	}{question, internal, queries, versions})
	return string(binding), err
}

// Prepare only when the request has recovery enabled. The same pinned
// retrieval client is used by the tasks that actually read the documents.
func prepareResearchEvidence(ctx context.Context, retrieval knowledge.Client, workflow, question, internal string, queries []string) (knowledge.Client, ResearchEvidenceStore, string) {
	store, _ := ctx.Value(researchEvidenceKey{}).(ResearchEvidenceStore)
	if store == nil {
		return retrieval, nil, ""
	}
	snapshotCtx, stop := context.WithTimeout(ctx, 3*time.Second)
	defer stop()
	snapshot, err := retrieval.Snapshot(snapshotCtx)
	if err != nil {
		return retrieval, nil, ""
	}
	binding, err := researchEvidenceBinding(question, internal, queries, snapshot.SnapshotVersions())
	if err != nil {
		return retrieval, nil, ""
	}
	if workflow != "literature" {
		// Preserve the existing keys already stored for dependent workflows.
		binding = workflow + "\n" + binding
	}
	return snapshot, store, binding
}

func checkpointEvidenceStage(ctx context.Context, store ResearchEvidenceStore, binding, workflow, stage string, valid func(Answer) bool, run func(context.Context) stepOutcome) (stepOutcome, bool) {
	if store == nil {
		return run(ctx), false
	}
	stamp := time.Now()
	answer, found, err := store.Load(ctx, stage, binding)
	if err != nil {
		ops.LogStage(ctx, workflow+"_"+stage+"_checkpoint", ops.FailureStatus(err), stamp)
	}
	if err == nil && found && valid(answer) {
		ops.LogStage(ctx, workflow+"_"+stage+"_checkpoint", "restored", stamp)
		return stepOutcome{answer, "completed"}, true
	}
	result := run(ctx)
	if result.status != "completed" || err != nil || !valid(result.answer) {
		return result, false
	}
	stamp = time.Now()
	saved, err := store.Save(ctx, stage, binding, result.answer)
	if err != nil {
		ops.LogStage(ctx, workflow+"_"+stage+"_checkpoint", ops.FailureStatus(err), stamp)
		return result, false
	}
	if !valid(saved) {
		return result, false
	}
	ops.LogStage(ctx, workflow+"_"+stage+"_checkpoint", "completed", stamp)
	return stepOutcome{saved, "completed"}, true
}

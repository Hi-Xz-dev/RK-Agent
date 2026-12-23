package agent

import (
	"context"
	"errors"
	"strings"
	"unicode/utf8"

	"rk-agent/internal/knowledge"
	"rk-agent/internal/papers"
)

// LiteratureRequest separates internal instructions from explicitly public search input.
type LiteratureRequest struct {
	InternalQuestion string   `json:"internalQuestion"`
	PublicTopic      string   `json:"publicTopic,omitempty"`
	DOIs             []string `json:"dois,omitempty"`
	Goal             string   `json:"goal,omitempty"`
}

func (request LiteratureRequest) Validate() error {
	if n := utf8.RuneCountInString(strings.TrimSpace(request.InternalQuestion)); n == 0 || n > 1000 {
		return errors.New("请输入 1000 字以内的内部问题")
	}
	if utf8.RuneCountInString(strings.TrimSpace(request.Goal)) > 700 {
		return errors.New("任务目标不能超过 700 字")
	}
	if internalOnly(request.Goal) {
		return errors.New("本工作流需要公开检索。仅查内部资料时请使用普通问答")
	}
	topic := strings.TrimSpace(request.PublicTopic)
	if len(request.DOIs) == 0 {
		if n := utf8.RuneCountInString(topic); n == 0 || n > 200 {
			return errors.New("请输入 200 字以内的公开主题，或填写一至两个 DOI")
		}
		return nil
	}
	if topic != "" || len(request.DOIs) > 2 {
		return errors.New("公开主题和 DOI 请二选一，每次最多填写两个 DOI")
	}
	seen := make(map[string]bool)
	for _, input := range request.DOIs {
		doi := strings.ToLower(papers.NormalizeDOI(input))
		if doi == "" || seen[doi] {
			return errors.New("请填写完整且不重复的 DOI")
		}
		seen[doi] = true
	}
	return nil
}

// RunLiteratureRequest bypasses open-ended task inference for an explicit workflow.
func RunLiteratureRequest(ctx context.Context, retrieval knowledge.Client, request LiteratureRequest, progress func(Progress) error) (Answer, error) {
	if err := request.Validate(); err != nil {
		return Answer{}, err
	}
	queries := make([]string, 0, 2)
	if topic := strings.TrimSpace(request.PublicTopic); topic != "" {
		queries = append(queries, topic)
	}
	for _, input := range request.DOIs {
		queries = append(queries, papers.NormalizeDOI(input))
	}
	plan := literaturePlan{internal: strings.TrimSpace(request.InternalQuestion), queries: queries}
	goal := strings.TrimSpace(request.Goal)
	if goal == "" {
		goal = "比较两篇论文使用的数据和方法，并给出有依据的行动建议"
	}
	question := plan.internal + "\n公开检索：" + strings.Join(queries, "、") + "\n任务目标：" + goal
	taskPlan := dependentTaskPlan(plan)
	if progress != nil {
		if err := progress(Progress{Step: "plan", Status: string(taskPlan.Route), Detail: taskPlan.Label}); err != nil {
			return Answer{}, err
		}
	}
	result, err := runLiteratureWorkflow(ctx, retrieval, question, plan, progress)
	if err == nil {
		result.Plan = &taskPlan
	}
	return result, err
}

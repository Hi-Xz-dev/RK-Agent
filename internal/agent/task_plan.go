package agent

import (
	"regexp"
	"strings"

	"rk-agent/internal/papers"
)

type planRoute string

const (
	planSingle    planRoute = "single"
	planParallel  planRoute = "parallel"
	planDependent planRoute = "dependent"
)

type PlanStep struct {
	ID    string   `json:"id"`
	After []string `json:"after,omitempty"`
}

type TaskPlan struct {
	Route         planRoute  `json:"route"`
	Label         string     `json:"label"`
	Steps         []PlanStep `json:"steps"`
	scope         sourceScope
	local, public string
}

func internalOnly(question string) bool {
	for _, term := range []string{"不要联网", "禁止联网", "不联网", "只查内部", "只用内部", "仅用内部", "仅查内部",
		"仅用知识库", "只用知识库", "只查知识库", "仅限内部", "仅依据内部", "只参考内部", "只根据内部", "仅参考内部", "只允许查内部", "不要查公开", "不要使用公开", "不用公开", "不查公开"} {
		if strings.Contains(question, term) {
			return true
		}
	}
	return false
}

func preserveSourceConstraint(question, rewritten string) string {
	if internalOnly(question) && !internalOnly(rewritten) {
		return rewritten + "。只查内部资料。"
	}
	return rewritten
}

func buildTaskPlan(question string, scoped bool) TaskPlan {
	if scoped || internalOnly(question) {
		return TaskPlan{Route: planSingle, Label: "单路问答 · 仅查内部资料", Steps: []PlanStep{{ID: "internal"}}, scope: sourceInternal}
	}
	if plan, ok := planLiteratureWorkflow(question); ok {
		return dependentTaskPlan(plan)
	}
	if plan, ok := inferLiteratureGoal(question); ok {
		return dependentTaskPlan(plan)
	}
	if local, public := splitExplicitSources(question); local != "" && public != "" {
		steps := []PlanStep{{ID: "internal"}, {ID: "public"}}
		if asksForSynthesis(question) {
			steps = append(steps, PlanStep{ID: "synthesis", After: []string{"internal", "public"}})
		}
		return TaskPlan{Route: planParallel, Label: "双路并行 · 内部与公开资料", Steps: steps, local: local, public: public}
	}
	return TaskPlan{Route: planSingle, Label: "单路问答", Steps: []PlanStep{{ID: "answer"}}, scope: sourceAny}
}

func dependentTaskPlan(plan literaturePlan) TaskPlan {
	return TaskPlan{Route: planDependent, Label: "先核对内部资料，再查询并对照论文", Steps: []PlanStep{
		{ID: "internal"}, {ID: "public", After: []string{"internal"}}, {ID: "comparison", After: []string{"public"}},
	}, local: plan.internal, public: plan.public}
}

var naturalPaperRequest = regexp.MustCompile(`(?:两|2)\s*篇\s*(?:公开的?)?([^，。；]{0,80}?)(?:公开)?(?:论文|文献)`)

// Infer the known literature workflow from a goal. Extract public terms only
// from the clause explicitly asking for papers, never from the internal clause.
func inferLiteratureGoal(question string) (literaturePlan, bool) {
	if !asksForRecommendation(question) && !strings.Contains(question, "比较") && !strings.Contains(question, "对比") {
		return literaturePlan{}, false
	}
	clauses := strings.FieldsFunc(question, func(r rune) bool {
		return strings.ContainsRune("，,；;。\n", r)
	})
	var local, paperClause, topic string
	for _, clause := range clauses {
		if match := naturalPaperRequest.FindStringSubmatch(clause); len(match) == 2 {
			paperClause, topic = strings.TrimSpace(clause), strings.TrimSpace(match[1])
			continue
		}
		if local == "" && (strings.Contains(clause, "内部") || strings.Contains(clause, "手册") ||
			strings.Contains(clause, "知识库") || strings.Contains(clause, "客流")) {
			local = strings.TrimSpace(clause)
		}
	}
	if local == "" || paperClause == "" {
		return literaturePlan{}, false
	}

	// Other clauses can supply explicit public DOIs, but only when labelled as such.
	if len(papers.CitationDOIs(paperClause)) == 0 {
		for _, clause := range clauses {
			if strings.HasPrefix(strings.TrimSpace(clause), "公开论文 DOI") && len(papers.CitationDOIs(clause)) > 0 {
				paperClause += " " + clause
			}
		}
	}
	if len(papers.CitationDOIs(paperClause)) == 0 && !(literaturePlan{public: paperClause}).hasPublicTopic() {
		// Translate known public research terms without including private names or data.
		if strings.Contains(topic, "餐厅需求预测") || strings.Contains(topic, "餐饮需求预测") {
			paperClause += " 公开主题：restaurant demand forecasting"
		}
	}
	if strings.Contains(local, "客流") {
		local += "。请查内部客流图，核对涉及岗位的高峰时段与订单量。"
	} else {
		local += "。请核对与此任务有关的内部原文和依据。"
	}
	return literaturePlan{internal: local, public: paperClause}, true
}

func (plan literaturePlan) hasPublicTopic() bool {
	return len(plan.publicQueries()) > 0
}

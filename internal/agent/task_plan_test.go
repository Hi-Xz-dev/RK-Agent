package agent

import (
	"slices"
	"strings"
	"testing"
)

func TestTaskPlanChoosesRouteAndKeepsSourceRestrictions(t *testing.T) {
	tests := []struct {
		question string
		scoped   bool
		route    planRoute
		scope    sourceScope
	}{
		{"经典蟹堡员工价是多少？", false, planSingle, sourceAny},
		{"给我员工餐规则，以及公开论文 DOI 10.1234/example 的摘要", false, planSingle, sourceAny},
		{"查内部手册里的员工餐规则，以及公开论文 DOI 10.1234/example 的摘要", false, planParallel, sourceAny},
		{"根据临港店周末客流，参考两篇餐厅需求预测论文，给我一份排班建议。", false, planDependent, sourceAny},
		{"只用内部资料，根据临港店周末客流，参考两篇餐厅需求预测论文，给我排班建议。", false, planSingle, sourceInternal},
		{"查内部手册；查公开论文 DOI 10.1234/example", true, planSingle, sourceInternal},
	}
	for _, test := range tests {
		plan := buildTaskPlan(test.question, test.scoped)
		if plan.Route != test.route || plan.scope != test.scope {
			t.Errorf("%q 得到 %#v", test.question, plan)
		}
	}
}

func TestNaturalPlanSeparatesPrivateContextAndPublicQuery(t *testing.T) {
	question := "根据临港店周末客流，参考两篇餐厅需求预测论文，给我一份排班建议。"
	plan := buildTaskPlan(question, false)
	if plan.Route != planDependent || !strings.Contains(plan.local, "临港店") ||
		strings.Contains(plan.public, "临港店") || !slices.Equal((literaturePlan{public: plan.public}).publicQueries(), []string{"restaurant demand forecasting"}) ||
		len(plan.Steps) != 3 || !slices.Equal(plan.Steps[1].After, []string{"internal"}) ||
		!slices.Equal(plan.Steps[2].After, []string{"public"}) {
		t.Fatalf("计划不正确: %#v", plan)
	}
	ambiguous := buildTaskPlan("根据临港店周末客流，参考两篇论文，给我建议。", false)
	if ambiguous.Route != planDependent || len((literaturePlan{public: ambiguous.public}).publicQueries()) != 0 {
		t.Fatalf("主题缺失时擅自生成了公开查询: %#v", ambiguous)
	}
}

func TestHistoryRewriteCannotRemoveInternalOnlyConstraint(t *testing.T) {
	rewritten := preserveSourceConstraint("只用内部资料，那新版本呢？", "查内部手册的新版本；查公开论文 DOI 10.1234/example")
	plan := buildTaskPlan(rewritten, false)
	if plan.Route != planSingle || plan.scope != sourceInternal {
		t.Fatalf("改写扩大了来源权限: %#v", plan)
	}
}

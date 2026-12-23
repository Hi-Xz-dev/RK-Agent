package agent

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"rk-agent/internal/knowledge"
	"rk-agent/internal/papers"
)

func TestRecommendationsHoldBackUnsupportedActions(t *testing.T) {
	local := ReportSource{Label: "客流图", URL: "/api/documents/17/pdf#page=3"}
	public := ReportSource{Label: "论文摘要", URL: "https://doi.org/10.1234/paper"}
	evidence := synthesisEvidence{
		Internal: []synthesisSource{
			{Label: local.Label, URL: local.URL, Text: "柜台 17—20 时 108 笔。第 3 页。"},
			{Label: "未引用材料", Text: "柜台增加 3 人"},
		},
		Public: []synthesisSource{{Label: public.Label, URL: public.URL, Text: "研究使用历史销售数据预测需求。"}},
	}
	report := ResearchReport{
		Internal: []ReportSource{local}, Public: []ReportSource{public},
	}
	var checked []string
	check := func(_ context.Context, action string, sources []recommendationSource) (recommendationVerdict, error) {
		checked = append(checked, action)
		if len(sources) != 2 || sources[0].ref != local || sources[1].ref != public {
			t.Fatalf("复核材料未限制为引用来源: %#v", sources)
		}
		switch action {
		case "柜台高峰试行增配柜台人手":
			yes := true
			return recommendationVerdict{Supported: &yes, Refs: []int{1}}, nil
		case "用历史销量试做预测":
			yes := true
			return recommendationVerdict{Supported: &yes, Refs: []int{2}}, nil
		default:
			no := false
			return recommendationVerdict{Supported: &no}, nil
		}
	}
	// The normal generator produces up to four separate actions. Check the
	// two independent groups as two reports.
	report.Recommendation = "柜台高峰试行增配柜台人手；用历史销量试做预测；柜台加 3 人；保证缩短等待时间"
	items, err := groundRecommendations(t.Context(), report, evidence, check, nil)
	if err != nil || len(items) != 2 || !slices.Equal(items[0].Sources, []ReportSource{local}) ||
		!slices.Equal(items[1].Sources, []ReportSource{public}) || len(checked) != 2 {
		t.Fatalf("通过的建议或来源错误: %#v, %v, %v", items, err, checked)
	}
	report.Recommendation = "这篇论文验证了增员能改善排班；给取餐柜安排三名员工"
	rewrites := 0
	items, err = groundRecommendations(t.Context(), report, evidence, check, func(context.Context, []recommendationSource) (string, error) {
		rewrites++
		return "柜台高峰试行增配柜台人手", nil
	})
	if err != nil || len(items) != 1 || rewrites != 1 || checked[2] != "这篇论文验证了增员能改善排班" {
		t.Fatalf("修订的候选行动或次数不正确: %#v, %v, %v", items, err, checked)
	}
}

func TestRecommendationNumbersMustComeFromTheirOwnSources(t *testing.T) {
	yes := true
	sources := []recommendationSource{{Text: "柜台 17—20 时"}, {Text: "预测方法使用历史销售"}}
	if _, err := bindRecommendation("17—20 时优先保障柜台人手", recommendationVerdict{&yes, []int{2}}, sources); !errors.Is(err, errUnverifiedRecommendation) {
		t.Fatalf("没有拦下数字错配: %v", err)
	}
	if _, err := bindRecommendation("试做预测", recommendationVerdict{&yes, []int{3}}, sources); err == nil {
		t.Fatal("接受不存在的证据编号")
	}
	if _, err := bindRecommendation("试做预测", recommendationVerdict{Refs: []int{2}}, sources); err == nil {
		t.Fatal("接受缺失判定")
	}
}

func TestResearchWorkflowNeverPublishesUnverifiedRecommendation(t *testing.T) {
	for _, verifierErr := range []error{errUnverifiedRecommendation, context.DeadlineExceeded} {
		t.Run(verifierErr.Error(), func(t *testing.T) {
			states := map[string]string{}
			answer, err := executeResearchTask(t.Context(), "综合证据并给排班建议", "内部", "公开", func(p Progress) error {
				states[p.Step] = p.Status
				return nil
			}, researchTaskDependencies{
				lookup: func(_ context.Context, _ string, scope sourceScope) (Answer, error) {
					if scope == sourceInternal {
						return Answer{Text: "柜台客流", Sources: []knowledge.Chunk{{Paper: "手册", Text: "柜台有高峰"}}}, nil
					}
					return Answer{Text: "论文资料", WebSources: []papers.Source{{Title: "论文", Abstract: "销售预测"}}}, nil
				},
				synthesize: func(context.Context, string, synthesisEvidence) (ResearchReport, error) {
					return ResearchReport{Recommendation: "柜台加三人"}, nil
				},
				verify: func(context.Context, string, ResearchReport, synthesisEvidence) ([]RecommendationItem, error) {
					return nil, verifierErr
				},
				paused: func() bool { return false },
			})
			if err != nil || answer.Report != nil || strings.Contains(answer.Text, "柜台加三人") ||
				len(answer.WebSources) != 1 || len(answer.Sources) != 1 ||
				states["synthesis"] != "recommendation_unverified" || states["recommendation_review"] == "finished" {
				t.Fatalf("失败降级漏出未复核建议: %#v, %v, %v", answer, states, err)
			}
		})
	}
}

package agent

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"rk-agent/internal/knowledge"
	"rk-agent/internal/ops"
	"rk-agent/internal/papers"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestResearchTaskFailureIsolation(t *testing.T) {
	internal := Answer{Text: "柜台高峰 108 笔", Sources: []knowledge.Chunk{{
		Paper: "手册", Page: 3, Chart: true,
		Text: "柱状图读取记录（按图例、横轴和柱顶标注），单位：笔\n17-20 时 | 柜台：108",
	}}}
	public := Answer{Text: "公开摘要", WebSources: []papers.Source{{Title: "论文", Abstract: "研究使用历史销售数据。"}}}
	cases := []struct {
		name          string
		publicError   error
		internalError error
		synthesisErr  bool
		missingAction bool
		pauseBefore   bool
		pauseDuring   bool
		publicStatus  string
		finalStatus   string
	}{
		{name: "公开超时", publicError: context.DeadlineExceeded, publicStatus: "timeout", finalStatus: "skipped"},
		{name: "缺少行动建议", missingAction: true, publicStatus: "completed", finalStatus: "incomplete"},
		{name: "错误图表", synthesisErr: true, publicStatus: "completed", finalStatus: "chart_unverified"},
		{name: "综合暂停", pauseBefore: true, publicStatus: "completed", finalStatus: "disabled"},
		{name: "运行中关闭综合", pauseDuring: true, publicStatus: "completed", finalStatus: "disabled"},
		{name: "模型整体不可用", publicError: errors.New("model unavailable"), internalError: errors.New("model unavailable"), publicStatus: "failed"},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			pauseFile := filepath.Join(t.TempDir(), ops.SynthesisPauseFile)
			setPause := func() {
				t.Helper()
				if err := os.WriteFile(pauseFile, nil, 0600); err != nil {
					t.Fatal(err)
				}
			}
			if test.pauseBefore {
				setPause()
			}
			calledSynthesis := false
			states := map[string]string{}
			question := "综合两路资料"
			if test.missingAction {
				question += "并给出排班建议"
			}
			result, err := executeResearchTask(t.Context(), question, "内部问题", "公开论文", func(step Progress) error {
				states[step.Step] = step.Status
				return nil
			}, researchTaskDependencies{
				lookup: func(_ context.Context, _ string, scope sourceScope) (Answer, error) {
					if scope == sourcePublic {
						return public, test.publicError
					}
					return internal, test.internalError
				},
				paused: func() bool { return ops.SynthesisPaused(pauseFile) },
				synthesize: func(_ context.Context, _ string, evidence synthesisEvidence) (ResearchReport, error) {
					calledSynthesis = true
					if test.pauseDuring {
						setPause()
					}
					if test.synthesisErr {
						return renderSynthesis(synthesisAnswer{
							Analysis: "按高峰配人。", Limitation: "缺少服务时长。",
							InternalRefs: citationIDs{1}, PublicRefs: citationIDs{1},
							ChartCells: []synthesisChartCell{{SourceID: 1, Series: "柜台", Window: "20—22 时", Value: "108"}},
						}, evidence, false)
					}
					return ResearchReport{Analysis: "本条综合草稿应被扣留"}, nil
				},
			})
			if states["public"] != test.publicStatus {
				t.Fatalf("公开检索状态 = %s", states["public"])
			}
			if test.internalError != nil {
				if !errors.Is(err, errResearchUnavailable) || states["internal"] != "failed" || states["synthesis"] != "skipped" {
					t.Fatalf("整体中断未报告: %v %v", err, states)
				}
				return
			}
			if err != nil || result.Report != nil || len(result.Sources) != 1 || !strings.Contains(result.Text, "柜台高峰 108 笔") ||
				strings.Contains(result.Text, "本条综合草稿应被扣留") || states["synthesis"] != test.finalStatus {
				t.Fatalf("降级结果: %#v, %v, %v", result, states, err)
			}
			if calledSynthesis != (test.synthesisErr || test.pauseDuring || test.missingAction) {
				t.Fatalf("是否运行综合 = %t", calledSynthesis)
			}
			if test.publicError == nil && len(result.WebSources) != 1 {
				t.Fatal("未保留可用公开来源")
			}
		})
	}
}

func TestResearchBranchesOverlapAndKeepSourcesInTheirRole(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	publicStarted, internalStarted := make(chan struct{}), make(chan struct{})
	internalReported := make(chan struct{})
	var progress []Progress
	result, err := executeResearchTask(ctx, "综合两路证据", "内部事项", "公开事项", func(step Progress) error {
		progress = append(progress, step)
		if step.Step == "internal" && step.Status == "completed" {
			close(internalReported)
		}
		return nil
	}, researchTaskDependencies{
		lookup: func(ctx context.Context, question string, scope sourceScope) (Answer, error) {
			switch {
			case scope == sourcePublic && question == "公开事项":
				close(publicStarted)
				select {
				case <-internalReported:
					return Answer{Text: "公开结果", WebSources: []papers.Source{{Title: "论文", Abstract: "论文摘要"}}}, nil
				case <-ctx.Done():
					return Answer{}, ctx.Err()
				}
			case scope == sourceInternal && question == "内部事项":
				close(internalStarted)
				select {
				case <-publicStarted:
					return Answer{Text: "内部结果", Sources: []knowledge.Chunk{{Paper: "手册", Text: "内部原文"}}}, nil
				case <-ctx.Done():
					return Answer{}, ctx.Err()
				}
			default:
				return Answer{}, errors.New("子任务传给了错误的 Agent")
			}
		},
		paused: func() bool { return false },
		synthesize: func(_ context.Context, _ string, evidence synthesisEvidence) (ResearchReport, error) {
			select {
			case <-internalStarted:
			default:
				t.Fatal("内部任务没有启动")
			}
			if len(evidence.Internal) != 1 || evidence.Internal[0].Text != "内部原文" ||
				len(evidence.Public) != 1 || evidence.Public[0].Text != "论文摘要" {
				t.Fatalf("两路证据不完整: %#v", evidence)
			}
			return ResearchReport{Analysis: "建议", Internal: []ReportSource{{Label: "手册"}}, Public: []ReportSource{{Label: "论文"}}}, nil
		},
	})
	if err != nil || result.Report == nil || !strings.HasSuffix(result.Text, "知识库\n内部结果\n\n公开资料\n公开结果") {
		t.Fatalf("并行结果: %#v, %v", result, err)
	}
	want := []Progress{
		{Step: "public", Status: "pending"}, {Step: "internal", Status: "pending"}, {Step: "synthesis", Status: "pending"},
		{Step: "public", Status: "running"}, {Step: "internal", Status: "running"},
		{Step: "internal", Status: "completed"}, {Step: "public", Status: "completed"},
		{Step: "synthesis", Status: "running"}, {Step: "synthesis", Status: "finished"},
	}
	if !slices.Equal(progress, want) {
		t.Fatalf("实际进度 = %v, 预期 = %v", progress, want)
	}
}

func TestResearchCancelsOtherLookupOnProgressWriteFailure(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	slowStarted, slowCanceled := make(chan struct{}), make(chan struct{})
	writeErr := errors.New("client connection closed")
	_, err := executeResearchTask(ctx, "查两路资料", "内部事项", "公开事项", func(step Progress) error {
		if step.Step == "internal" && step.Status == "completed" {
			return writeErr
		}
		return nil
	}, researchTaskDependencies{
		lookup: func(ctx context.Context, _ string, scope sourceScope) (Answer, error) {
			if scope == sourcePublic {
				close(slowStarted)
				<-ctx.Done()
				close(slowCanceled)
				return Answer{}, ctx.Err()
			}
			select {
			case <-slowStarted:
				return Answer{Sources: []knowledge.Chunk{{Paper: "手册"}}}, nil
			case <-ctx.Done():
				return Answer{}, ctx.Err()
			}
		},
	})
	if !errors.Is(err, writeErr) {
		t.Fatalf("写入失败未返回: %v", err)
	}
	select {
	case <-slowCanceled:
	case <-ctx.Done():
		t.Fatal("剩余检索未被取消")
	}
}

type parallelTestEvidence struct{ records sync.Map }

func (s *parallelTestEvidence) Load(_ context.Context, stage, binding string) (Answer, bool, error) {
	value, found := s.records.Load(stage + " " + binding)
	if !found {
		return Answer{}, false, nil
	}
	return value.(Answer), true, nil
}

func (s *parallelTestEvidence) Save(_ context.Context, stage, binding string, answer Answer) (Answer, error) {
	value, _ := s.records.LoadOrStore(stage+" "+binding, answer)
	return value.(Answer), nil
}

func TestParallelResearchRequeriesMissingPublicContentAndRevalidatesReport(t *testing.T) {
	var internalCalls, publicCalls, synthesisCalls, reviews atomic.Int32
	deps := researchTaskDependencies{
		store:   &parallelTestEvidence{},
		binding: "parallel-test",
		lookup: func(_ context.Context, _ string, scope sourceScope) (Answer, error) {
			if scope == sourceInternal {
				internalCalls.Add(1)
				return Answer{Text: "有效内部回答", Sources: []knowledge.Chunk{{Paper: "手册", Text: "柜台有高峰"}}}, nil
			}
			paper := papers.Source{Title: "论文", DOI: "10.1234/paper", Snippet: "只有题录"}
			if publicCalls.Add(1) > 1 {
				paper.Abstract = "使用历史销量预测需求。"
			}
			return Answer{Text: "公开来源", WebSources: []papers.Source{paper}}, nil
		},
		synthesize: func(_ context.Context, _ string, evidence synthesisEvidence) (ResearchReport, error) {
			synthesisCalls.Add(1)
			if len(evidence.Public) != 1 || evidence.Public[0].Text != "使用历史销量预测需求。" {
				t.Errorf("题录被误用为摘要: %#v", evidence)
			}
			return ResearchReport{Analysis: "柜台有高峰", Recommendation: "按柜台高峰试行值守"}, nil
		},
		verify: func(context.Context, string, ResearchReport, synthesisEvidence) ([]RecommendationItem, error) {
			reviews.Add(1)
			return []RecommendationItem{{Text: "按柜台高峰试行值守"}}, nil
		},
		paused: func() bool { return false },
	}
	for i := range 3 {
		answer, err := executeResearchTask(t.Context(), "综合资料并给行动建议", "查内部", "查公开论文", nil, deps)
		if err != nil || answer.ResearchRetry != (i == 0) || (answer.Report != nil) != (i > 0) {
			t.Fatalf("第 %d 次执行错误: %#v %v", i+1, answer, err)
		}
	}
	if internalCalls.Load() != 1 || publicCalls.Load() != 2 || synthesisCalls.Load() != 2 || reviews.Load() != 2 {
		t.Fatalf("续跑复用了错误步骤: %d %d %d %d", internalCalls.Load(), publicCalls.Load(), synthesisCalls.Load(), reviews.Load())
	}
}

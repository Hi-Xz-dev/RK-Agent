package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"rk-agent/internal/citations"
	"rk-agent/internal/knowledge"
	"rk-agent/internal/ops"
	"rk-agent/internal/papers"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/cloudwego/eino-ext/components/model/ollama"
	"github.com/cloudwego/eino/adk"
	"github.com/cloudwego/eino/components/tool"
	"github.com/cloudwego/eino/components/tool/utils"
	"github.com/cloudwego/eino/compose"
	"github.com/cloudwego/eino/schema"
)

var ErrDidNotSearch = errors.New("Agent 未调用检索工具")

type Answer struct {
	ResearchRetry        bool                `json:"researchRetry,omitempty"`
	LiteratureRetry      bool                `json:"literatureRetry,omitempty"`
	ScreeningReviewRetry bool                `json:"screeningReviewRetry,omitempty"`
	ScreeningExportRetry bool                `json:"screeningExportRetry,omitempty"`
	Screening            []ScreeningRow      `json:"screening,omitempty"`
	Plan                 *TaskPlan           `json:"plan,omitempty"`
	Report               *ResearchReport     `json:"report,omitempty"`
	Citation             *citations.Artifact `json:"citation,omitempty"`
	Text                 string              `json:"answer"`
	Source               *knowledge.Chunk    `json:"source,omitempty"`
	Sources              []knowledge.Chunk   `json:"sources,omitempty"`
	WebSources           []papers.Source     `json:"webSources,omitempty"`
	SourceOnly           bool                `json:"sourceOnly,omitempty"`
	Tools                []string            `json:"tools,omitempty"`
	ResolvedQuestion     string              `json:"resolvedQuestion,omitempty"`
}

// Ask 使用完整问题检索知识库，再生成带出处的答案。
func Ask(ctx context.Context, retrieval knowledge.Client, question string) (Answer, error) {
	return runAgentWithQuery(ctx, retrieval, question, "", nil)
}

func runAgentWithQuery(ctx context.Context, retrieval knowledge.Client, question, firstQuery string, progress func(Progress) error) (Answer, error) {
	if request, found := parseScreeningRequest(question); found && !retrieval.HasDocumentScope() && !internalOnly(question) {
		return runScreening(ctx, retrieval.HTTPClient(), request, progress)
	}
	if !retrieval.HasDocumentScope() && !internalOnly(question) && asksForCitationExport(question) {
		return runCitationTask(ctx, retrieval.HTTPClient(), question, progress)
	}
	plan := buildTaskPlan(question, retrieval.HasDocumentScope())
	if progress != nil {
		if err := progress(Progress{Step: "plan", Status: string(plan.Route), Detail: plan.Label}); err != nil {
			return Answer{}, err
		}
	}
	var result Answer
	var err error
	switch plan.Route {
	case planDependent:
		result, err = runLiteratureWorkflow(ctx, retrieval, question, literaturePlan{internal: plan.local, public: plan.public}, progress)
	case planParallel:
		result, err = runResearchTask(ctx, retrieval, question, plan.local, plan.public, progress)
	default:
		result, err = runSourceAgent(ctx, retrieval, question, firstQuery, plan.scope)
	}
	if err == nil {
		result.Plan = &plan
	}
	return result, err
}

type sourceScope int

const (
	sourceAny sourceScope = iota
	sourceInternal
	sourcePublic
)

func runSourceAgent(ctx context.Context, retrieval knowledge.Client, question, firstQuery string, scope sourceScope) (Answer, error) {
	// 同一轮问答中，两次检索使用相同的当前版本，避免更新时混用新旧证据。
	if scope != sourcePublic {
		snapshot, err := retrieval.Snapshot(ctx)
		if err != nil {
			return Answer{}, err
		}
		retrieval = snapshot
	}
	config, err := chatConfig()
	if err != nil {
		return Answer{}, err
	}
	chatModel, err := ollama.NewChatModel(ctx, config)
	if err != nil {
		return Answer{}, err
	}

	lowerQuestion := strings.ToLower(question)
	wantsBoth := scope == sourceAny && strings.Contains(question, "内部") &&
		(strings.Contains(question, "公开") || strings.Contains(lowerQuestion, "doi")) &&
		!strings.Contains(question, "不要联网") && !strings.Contains(question, "只查内部")
	localQuestion := question
	if wantsBoth {
		for _, sentence := range strings.FieldsFunc(question, func(r rune) bool { return r == '。' || r == '；' || r == ';' }) {
			if strings.Contains(sentence, "内部") && !strings.Contains(sentence, "公开") {
				localQuestion = strings.TrimSpace(sentence)
				break
			}
		}
	}
	// 每个请求最多查两次。串行检查额度，避免模型同时发出多次调用时超额。
	const searchToolName = "search_papers"
	const maxSearches = 2
	type searchInput struct {
		Query string `json:"query" jsonschema:"description=完整的知识库检索问题，保留人物、事项与限制条件"`
	}
	type candidate struct {
		ID int `json:"id"`
		knowledge.Chunk
	}
	type searchResult struct {
		Candidates []candidate `json:"candidates,omitempty"`
		Searched   bool        `json:"searched"`
		Notice     string      `json:"notice,omitempty"`
	}
	var searchMu sync.Mutex
	var queries []string
	searchLocal := func(ctx context.Context, input searchInput) (searchResult, error) {
		searchMu.Lock()
		defer searchMu.Unlock()
		query := strings.Join(strings.Fields(input.Query), " ")
		// 多轮入口已完成指代消解，首轮检索沿用它提取的主题与约束。
		if len(queries) == 0 {
			switch {
			case wantsBoth || knowledge.IsStaffMealQuestion(question) || knowledge.IsChartQuestion(question):
				query = strings.Join(strings.Fields(localQuestion), " ")
			case firstQuery != "":
				query = strings.Join(strings.Fields(firstQuery), " ")
			}
		}
		if len(queries) == maxSearches {
			return searchResult{Notice: "检索次数已用完。请根据已有证据回答，或说明资料不足。"}, nil
		}
		if query == "" || (len(queries) == 1 && query == queries[0]) {
			return searchResult{Notice: "请提供非空且与首次不同的查询。"}, nil
		}

		queries = append(queries, query)
		hits, err := retrieval.RetrieveTop(ctx, query, 3)
		if err != nil {
			return searchResult{}, err
		}
		result := searchResult{Searched: true}
		for _, hit := range hits {
			result.Candidates = append(result.Candidates, candidate{ID: hit.ID, Chunk: hit.Payload})
		}
		return result, nil
	}
	search, err := utils.InferTool(searchToolName, "检索知识库，返回最多三段原文及其编号和出处", searchLocal)
	if err != nil {
		return Answer{}, err
	}

	braveKey := strings.TrimSpace(os.Getenv("RK_WEB_SEARCH_API_KEY"))
	publicScope := "查询 Crossref 公开论文的题名、DOI、期刊和可用摘要。按主题找论文时优先用英文关键词"
	if braveKey != "" {
		publicScope = "搜索公开网页，返回标题、链接和摘要"
	}
	type webInput struct {
		Query string `json:"query" jsonschema:"description=只包含公开实体或主题的搜索关键词，不发送私有摘录"`
	}
	type webCandidate struct {
		ID int `json:"id"`
		papers.Source
	}
	type webSearchResult struct {
		Candidates []webCandidate `json:"candidates,omitempty"`
		Searched   bool           `json:"searched"`
		Notice     string         `json:"notice,omitempty"`
		TimedOut   bool           `json:"timed_out,omitempty"`
	}
	var webSearched atomic.Bool
	searchWeb, err := utils.InferTool(papers.ToolName, publicScope,
		func(ctx context.Context, input webInput) (webSearchResult, error) {
			query := strings.Join(strings.Fields(input.Query), " ")
			if query == "" || len([]rune(query)) > 450 {
				return webSearchResult{Notice: "请提供不超过 450 字的公开搜索关键词。"}, nil
			}
			if !webSearched.CompareAndSwap(false, true) {
				return webSearchResult{Notice: "本轮已执行一次外部搜索。"}, nil
			}
			providerKey := braveKey
			if papers.AsksForText(question) {
				providerKey = ""
				paperDOI := papers.DOI(question)
				if paperDOI != "" {
					query = paperDOI
				}
			}
			started := time.Now()
			rows, err := papers.Search(ctx, retrieval.HTTPClient(), query, providerKey)
			if err != nil {
				status := ops.FailureStatus(err)
				ops.LogStage(ctx, "public_search", status, started)
				return webSearchResult{Searched: true, Notice: "公开搜索服务暂时无法返回资料。", TimedOut: status == "timeout"}, nil
			}
			if papers.AsksForText(question) {
				papers.Enrich(ctx, retrieval.HTTPClient(), rows, papers.AsksForFullText(question))
			}
			result := webSearchResult{Searched: true}
			for i, row := range rows {
				result.Candidates = append(result.Candidates, webCandidate{ID: i + 1, Source: row})
			}
			return result, nil
		})
	if err != nil {
		return Answer{}, err
	}

	instruction := agentPrompt(publicScope)
	agentName := "research_knowledge_agent"
	tools := []tool.BaseTool{search, searchWeb}
	switch scope {
	case sourceInternal:
		agentName = "internal_evidence_agent"
		tools = []tool.BaseTool{search}
		instruction += "\n本步骤只查内部知识库，只输出 answer 和 source_ids。"
	case sourcePublic:
		agentName = "public_research_agent"
		tools = []tool.BaseTool{searchWeb}
		instruction += "\n本步骤只查公开资料，必须调用 search_web，只输出 web_answer 和 web_source_ids。"
	}
	if noThinkQwen(config) {
		// 本地 Qwen3 模板仍会生成思考起始标签，补充模型支持的关闭指令。
		instruction += "\n/no_think"
	}
	agent, err := adk.NewChatModelAgent(ctx, &adk.ChatModelAgentConfig{
		Name:          agentName,
		Description:   "根据论文摘录回答科研问题",
		Instruction:   instruction,
		Model:         chatModel,
		MaxIterations: 6,
		ToolsConfig: adk.ToolsConfig{
			ToolsNodeConfig: compose.ToolsNodeConfig{Tools: tools},
		},
	})
	if err != nil {
		return Answer{}, err
	}

	// Runner 产出工具和模型事件。这里只取需要显示的检索来源与最终文本。
	runner := adk.NewRunner(ctx, adk.RunnerConfig{Agent: agent})
	sourcesByID := make(map[int]knowledge.Chunk)
	webSourcesByID := make(map[int]papers.Source)
	webFailure := ""
	var toolsUsed []string
	var savedInternal Answer
	var localCandidates []candidate
	var savedWebText string
	var savedWebIDs []int
	prompt := question
	for {
		events := runner.Query(ctx, prompt)
		var answer string
		for {
			event, ok := events.Next()
			if !ok {
				break
			}
			if event.Err != nil {
				return Answer{}, event.Err
			}
			reply, _, err := adk.GetMessage(event)
			if err != nil {
				return Answer{}, err
			}
			if reply == nil {
				continue
			}
			switch {
			case reply.Role == schema.Tool && reply.ToolName == papers.ToolName:
				var result webSearchResult
				if err := json.Unmarshal([]byte(reply.Content), &result); err != nil {
					return Answer{}, fmt.Errorf("读取公开搜索结果: %w", err)
				}
				for _, item := range result.Candidates {
					webSourcesByID[item.ID] = item.Source
				}
				if result.Searched {
					webFailure = result.Notice
					if scope == sourcePublic && result.TimedOut {
						return Answer{}, context.DeadlineExceeded
					}
					toolsUsed = append(toolsUsed, papers.ToolName)
					fmt.Fprintln(os.Stderr, "[Eino 工具]", papers.ToolName)
				}
			case reply.Role == schema.Tool:
				var result searchResult
				if err := json.Unmarshal([]byte(reply.Content), &result); err != nil {
					return Answer{}, fmt.Errorf("读取检索工具结果: %w", err)
				}
				if len(result.Candidates) > 0 {
					localCandidates = result.Candidates
				}
				for _, item := range result.Candidates {
					sourcesByID[item.ID] = item.Chunk
				}
				if result.Searched {
					toolsUsed = append(toolsUsed, searchToolName)
					fmt.Fprintln(os.Stderr, "[Eino 工具]", searchToolName)
				}
			case reply.Role == schema.Assistant && len(reply.ToolCalls) == 0:
				if reply.ResponseMeta != nil && reply.ResponseMeta.FinishReason == "length" {
					return Answer{}, fmt.Errorf("模型在输出上限内未完成答案")
				}
				content := reply.Content
				if _, final, found := strings.Cut(content, "</think>"); found {
					content = final
				}
				answer = strings.TrimSpace(content)
			}
		}
		if strings.HasPrefix(answer, "```") {
			if _, fenced, ok := strings.Cut(answer, "\n"); ok {
				answer = strings.TrimSuffix(strings.TrimSpace(fenced), "```")
			}
		}
		var output struct {
			Answer        string      `json:"answer"`
			SourceIDs     citationIDs `json:"source_ids"`
			WebAnswer     string      `json:"web_answer"`
			WebSourceIDs  citationIDs `json:"web_source_ids"`
			Clarification string      `json:"clarification"`
		}
		if scope == sourcePublic && len(toolsUsed) > 0 && len(webSourcesByID) == 0 {
			if webFailure != "" {
				return Answer{}, errors.New(webFailure)
			}
			return Answer{Text: "公开检索未找到可引用的资料。", Tools: toolsUsed}, nil
		}
		parseErr := json.Unmarshal([]byte(answer), &output)
		if len(toolsUsed) == 0 {
			if prompt := strings.TrimSpace(output.Clarification); parseErr == nil && prompt != "" {
				return Answer{Text: prompt}, nil
			}
			return Answer{}, ErrDidNotSearch
		}
		if err := parseErr; err != nil {
			if len(queries) == 0 && webSearched.Load() {
				if text, cited := papers.GroundedAnswer(question, "", nil, webSourcesByID); text != "" {
					return Answer{Text: text, Tools: toolsUsed, WebSources: cited}, nil
				}
				if webFailure != "" {
					return Answer{Text: webFailure, Tools: toolsUsed}, nil
				}
			}
			if !wantsBoth && !webSearched.Load() && len(localCandidates) > 0 {
				// The search succeeded. Recover using the existing excerpt answer path.
				source := localCandidates[0].Chunk
				if text, fallbackErr := answerFromExcerpt(ctx, question, source); fallbackErr == nil {
					return Answer{Text: text, Source: &source, Sources: []knowledge.Chunk{source}, Tools: toolsUsed}, nil
				}
			}
			return Answer{}, fmt.Errorf("读取 Agent 答案: %w", err)
		}

		result := Answer{Text: strings.TrimSpace(output.Answer), Tools: toolsUsed}
		seen := make(map[int]bool)
		for _, id := range output.SourceIDs {
			if seen[id] {
				continue
			}
			seen[id] = true
			if source, ok := sourcesByID[id]; ok {
				result.Sources = append(result.Sources, source)
			}
		}
		if len(result.Sources) > 0 {
			result.Source = &result.Sources[0]
		}
		if output.WebAnswer != "" || len(output.WebSourceIDs) > 0 {
			savedWebText, savedWebIDs = output.WebAnswer, output.WebSourceIDs
		}
		if len(result.Sources) == 0 && len(savedInternal.Sources) > 0 {
			result.Text, result.Sources, result.Source = savedInternal.Text, savedInternal.Sources, savedInternal.Source
		}
		if wantsBoth && prompt == question {
			switch {
			case !webSearched.Load():
				savedInternal = result
				prompt = "原任务：" + question + "\n本次只完成公开资料部分，必须先调用 search_web。只输出 web_answer 和 web_source_ids。"
				continue
			}
		}
		if webSearched.Load() {
			if wantsBoth && len(result.Sources) == 0 {
				// 如果模型提前结束，补做内部检索，复用 search_papers 的工具实现和来源。
				local, err := searchLocal(ctx, searchInput{Query: localQuestion})
				if err != nil {
					return Answer{}, err
				}
				if local.Searched {
					result.Tools = append(result.Tools, searchToolName)
				}
				if len(local.Candidates) == 0 {
					local.Candidates = localCandidates
				}
				if len(local.Candidates) > 0 {
					source := local.Candidates[0].Chunk
					answer, err := answerFromExcerpt(ctx, localQuestion, source)
					if err == nil {
						result.Text, result.Source, result.Sources = answer, &source, []knowledge.Chunk{source}
					}
				}
			}
			text, cited := papers.GroundedAnswer(question, savedWebText, savedWebIDs, webSourcesByID)
			if text == "" {
				text = webFailure
				if text == "" {
					text = "公开检索结果缺少足以支持该部分回答的依据。"
				}
			}
			if len(result.Sources) == 0 {
				result.Text = text
			} else {
				result.Text = "知识库\n" + papers.RemoveUnverifiedDOI(result.Text) + "\n\n公开资料\n" + text
			}
			result.WebSources = cited
			return result, nil
		}
		if result.Text != "" && len(result.Sources) > 0 {
			return result, nil
		}
		if len(queries) == 0 || len(queries) >= maxSearches || prompt != question {
			message := webFailure
			if message == "" {
				message = "已检索的资料不足，无法给出有依据的回答。"
			}
			return Answer{Text: message, Tools: toolsUsed}, nil
		}

		// 模型有时尚未重查就报告资料不足，给它一次明确的改写机会。
		prompt = fmt.Sprintf("原问题：%s\n上次用查询「%s」没找到足以回答的资料。现在必须调用 search_papers，把 query 改写成不同的关键词，保留原问题的条件。根据这次结果回答原问题。", question, queries[0])
	}
}

package web

import (
	"context"
	"crypto/rand"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"mime"
	"net/http"
	"os"
	"regexp"
	"rk-agent/internal/agent"
	"rk-agent/internal/citations"
	"rk-agent/internal/knowledge"
	"rk-agent/internal/ops"
	"rk-agent/internal/papers"
	"strings"
	"time"
)

//go:embed web.html
var webPage string

//go:embed conversations.js
var conversationsScript string

//go:embed report.js
var reportScript string

//go:embed workflow-templates.js
var workflowTemplatesScript string

// 只有时间的独立输入缺少所问事项，不能靠检索猜测。
var timeOnlyQuestion = regexp.MustCompile(`^(?:(?:那|那么|如果是)\s*)?(?:[01]?[0-9]|2[0-3])[:：][0-5][0-9]\s*(?:呢|吗)?[？?。]*$`)

const taskStreamType = "application/x-ndjson"

type taskEvent struct {
	Progress *agent.Progress `json:"progress,omitempty"`
	Result   *agent.Answer   `json:"result,omitempty"`
	Error    string          `json:"error,omitempty"`
}

func requestMediaType(r *http.Request) string {
	mediaType, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	return mediaType
}

func boundedHistory(turns []agent.Turn) []agent.Turn {
	var history []agent.Turn
	for _, turn := range turns[max(0, len(turns)-memoryTurns):] {
		question, answer := trimMemoryField(turn.Question), trimMemoryField(turn.Answer)
		if question != "" && answer != "" {
			history = append(history, agent.Turn{Question: question, Answer: answer})
		}
	}
	return history
}

func trimMemoryField(value string) string {
	runes := []rune(strings.TrimSpace(value))
	return string(runes[:min(len(runes), 2000)])
}

func Serve(retrieval knowledge.Client) error {
	startup, cancelStartup := context.WithTimeout(context.Background(), 5*time.Second)
	memory, err := openMemory(startup, retrieval.MetadataDB())
	cancelStartup()
	if err != nil {
		log.Printf("会话记忆初始化失败: %v", err)
	}
	var checkpoints *screeningCheckpoints
	var screeningProgressReady, researchEvidenceReady bool
	if memory != nil {
		initCtx, stop := context.WithTimeout(context.Background(), 5*time.Second)
		checkpoints, err = openScreeningCheckpoints(initCtx, retrieval.MetadataDB())
		stop()
		if err != nil {
			log.Printf("筛选任务恢复初始化失败: %v", err)
		}
		progressCtx, stopProgress := context.WithTimeout(context.Background(), 5*time.Second)
		err = initScreeningProgress(progressCtx, retrieval.MetadataDB())
		stopProgress()
		screeningProgressReady = err == nil
		if err != nil {
			log.Printf("筛选进度初始化失败: %v", err)
		}
		evidenceCtx, stopEvidence := context.WithTimeout(context.Background(), 5*time.Second)
		err = initResearchEvidence(evidenceCtx, retrieval.MetadataDB())
		stopEvidence()
		researchEvidenceReady = err == nil
		if err != nil {
			log.Printf("科研取证恢复初始化失败: %v", err)
		}
	}
	mux := http.NewServeMux()
	ready := readinessConfig{
		qdrant:     os.Getenv("RK_QDRANT_URL"),
		ollama:     os.Getenv("RK_OLLAMA_URL"),
		model:      os.Getenv("RK_MODEL"),
		embed:      os.Getenv("RK_EMBED_URL"),
		embedModel: knowledge.EmbeddingModel,
	}
	if db := retrieval.MetadataDB(); db != nil {
		ready.pingMySQL = db.PingContext
	}
	registerHealth(mux, retrieval.HTTPClient(), ready)
	memory.register(mux)
	checkpoints.register(mux)
	retrieval.RegisterDocuments(mux)
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		fmt.Fprint(w, webPage)
	})
	mux.HandleFunc("GET /conversations.js", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		fmt.Fprint(w, conversationsScript)
	})
	mux.HandleFunc("GET /report.js", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		fmt.Fprint(w, reportScript)
	})
	mux.HandleFunc("GET /workflow-templates.js", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		fmt.Fprint(w, workflowTemplatesScript)
	})
	mux.HandleFunc("POST /api/ask", func(w http.ResponseWriter, r *http.Request) {
		id := rand.Text()
		w.Header().Set("X-Request-ID", id)
		if requestMediaType(r) != "application/json" {
			http.Error(w, "请提交 JSON 格式的问题。", http.StatusUnsupportedMediaType)
			return
		}
		body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 64<<10))
		if err != nil {
			http.Error(w, "无法读取请求，或问题过长。", http.StatusBadRequest)
			return
		}
		var input struct {
			Question   string                   `json:"question"`
			DocumentID int64                    `json:"documentId"`
			Mode       string                   `json:"mode"`
			History    []agent.Turn             `json:"history"`
			Literature *agent.LiteratureRequest `json:"literature,omitempty"`
			Memory     *memoryRequest           `json:"memory,omitempty"`
		}
		if err := json.Unmarshal(body, &input); err != nil || (strings.TrimSpace(input.Question) == "" && input.Literature == nil) {
			http.Error(w, "请输入问题。", http.StatusBadRequest)
			return
		}

		if input.Literature != nil {
			if input.Mode != "agent" {
				http.Error(w, "论文对照需要 Agent 模式。", http.StatusBadRequest)
				return
			}
			if err := input.Literature.Validate(); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
		}
		if input.Memory != nil && !input.Memory.valid() {
			http.Error(w, "对话记忆参数无效。", http.StatusBadRequest)
			return
		}
		history := boundedHistory(input.History)
		var progress func(agent.Progress) error
		ask := agent.AskFast
		switch input.Mode {
		case "", "fast":
		case "agent":
			ask = func(ctx context.Context, retrieval knowledge.Client, question string) (agent.Answer, error) {
				if input.Literature != nil {
					return agent.RunLiteratureRequest(ctx, retrieval, *input.Literature, progress)
				}
				if len(history) == 0 && timeOnlyQuestion.MatchString(question) {
					return agent.Answer{Text: "你想问这个时间能否点单、取餐，还是其他事项？请补充一下。"}, nil
				}
				return agent.AskWithHistory(ctx, retrieval, question, history, progress)
			}
		default:
			http.Error(w, "请选择快速问答或 Agent 模式。", http.StatusBadRequest)
			return
		}

		ctx, cancel := context.WithTimeout(ops.WithRequestID(r.Context(), id), 180*time.Second)
		defer cancel()
		requestRetrieval := retrieval
		if input.DocumentID != 0 {
			if input.DocumentID < 0 {
				http.Error(w, "文档编号无效。", http.StatusBadRequest)
				return
			}
			requestRetrieval, err = retrieval.ScopeToDocument(ctx, input.DocumentID)
			if errors.Is(err, knowledge.ErrDocumentUnavailable) {
				http.Error(w, err.Error(), http.StatusConflict)
				return
			}
			if err != nil {
				http.Error(w, "暂时无法读取所选文档。", http.StatusServiceUnavailable)
				return
			}
		}
		useMemory := false
		if input.Memory != nil {
			w.Header().Set("X-Conversation-Memory", "unavailable")
			if memory != nil {
				memoryCtx, stop := context.WithTimeout(ctx, 2*time.Second)
				stored, memoryErr := memory.recent(memoryCtx, *input.Memory, input.DocumentID)
				stop()
				if errors.Is(memoryErr, errMemoryGone) {
					http.Error(w, memoryErr.Error(), http.StatusGone)
					return
				}
				if memoryErr == nil {
					history = stored
					useMemory = true
					w.Header().Set("X-Conversation-Memory", "server")
				}
			}
		}
		encoder := json.NewEncoder(w)
		w.Header().Set("Cache-Control", "no-store")
		var sendEvent func(taskEvent) error
		if input.Mode == "agent" && r.Header.Get("Accept") == taskStreamType {
			w.Header().Set("Content-Type", taskStreamType+"; charset=utf-8")
			controller := http.NewResponseController(w)
			sendEvent = func(event taskEvent) error {
				if err := encoder.Encode(event); err != nil {
					return err
				}
				return controller.Flush()
			}
			progress = func(step agent.Progress) error {
				return sendEvent(taskEvent{Progress: &step})
			}
		}
		if useMemory && researchEvidenceReady {
			ctx = agent.WithResearchEvidence(ctx, researchEvidence{retrieval.MetadataDB(), *input.Memory})
		}
		if useMemory && screeningProgressReady {
			ctx = agent.WithScreeningProgress(ctx, screeningProgress{retrieval.MetadataDB(), *input.Memory, strings.TrimSpace(input.Question)})
		}
		if useMemory && checkpoints != nil {
			ctx = agent.WithScreeningCheckpoint(ctx, func(ctx context.Context, rows []agent.ScreeningRow, records []papers.Citation) (citations.Artifact, bool, error) {
				return checkpoints.exportScreening(ctx, *input.Memory, rows, records)
			})
		}
		started := time.Now()
		result, err := ask(ctx, requestRetrieval, strings.TrimSpace(input.Question))
		status := "completed"
		defer func() { ops.LogStage(ctx, "ask", status, started) }()
		if errors.Is(err, agent.ErrDidNotSearch) {
			status = "no_search"
			result = agent.Answer{Text: "Agent 这次没有查询知识库。可以试着问一个具体的资料问题，例如「员工餐打几折？」，或切换到快速问答。"}
			err = nil
		}
		if err != nil {
			status = ops.FailureStatus(err)
			message := "暂时无法完成问答。请稍后重试，或查看服务日志。"
			if sendEvent != nil {
				_ = sendEvent(taskEvent{Error: message})
				return
			}
			http.Error(w, message, http.StatusBadGateway)
			return
		}
		if useMemory && (result.Source != nil || len(result.Sources) > 0 || len(result.WebSources) > 0) {
			question := result.ResolvedQuestion
			if question == "" {
				question = input.Question
				if question == "" && input.Literature != nil {
					question = input.Literature.InternalQuestion
				}
			}
			turn := agent.Turn{Question: trimMemoryField(question), Answer: trimMemoryField(result.Text)}
			if turn.Question != "" && turn.Answer != "" {
				memoryCtx, stop := context.WithTimeout(ctx, 2*time.Second)
				memoryErr := memory.save(memoryCtx, *input.Memory, input.DocumentID, turn)
				stop()
				if memoryErr != nil {
					ops.LogStage(ctx, "conversation_memory", "write_failed", started)
					if progress != nil {
						if err := progress(agent.Progress{Step: "conversation_memory", Status: "write_failed"}); err != nil {
							return
						}
					} else {
						w.Header().Set("X-Conversation-Memory", "write_failed")
					}
				}
			}
		}
		if sendEvent != nil {
			_ = sendEvent(taskEvent{Result: &result})
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = encoder.Encode(result)
	})

	server := &http.Server{
		Addr:              ":8080",
		Handler:           mux,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       10 * time.Second,
		WriteTimeout:      190 * time.Second,
		IdleTimeout:       60 * time.Second,
	}
	log.Print("RK-Agent 网页服务监听 :8080")
	return server.ListenAndServe()
}

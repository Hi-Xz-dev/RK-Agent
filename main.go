package main

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"rk-agent/internal/agent"
	"rk-agent/internal/citations"
	"rk-agent/internal/knowledge"
	"rk-agent/internal/web"
	"strings"
	"time"
)

func run() error {
	args := os.Args[1:]
	if len(args) == 1 && args[0] == "--serve-citations-mcp" {
		return citations.Serve(context.Background())
	}
	command := "--ask"
	if len(args) > 0 {
		switch args[0] {
		case "--ask", "--ask-fast", "--index", "--retrieve", "--serve":
			command, args = args[0], args[1:]
		}
	}
	question := strings.TrimSpace(strings.Join(args, " "))
	noQuestion := command == "--index" || command == "--serve"
	if (noQuestion && len(args) > 0) || (!noQuestion && question == "") {
		return fmt.Errorf("用法: --serve、--index，或使用 --retrieve、--ask-fast、--ask 加上完整问题")
	}

	startup, cancelStartup := context.WithTimeout(context.Background(), 10*time.Second)
	retrieval, err := knowledge.Open(startup, &http.Client{Timeout: 90 * time.Second}, os.Getenv("RK_EMBED_URL"), os.Getenv("RK_QDRANT_URL"))
	cancelStartup()
	if err != nil {
		return err
	}
	defer retrieval.Close()
	if command == "--serve" {
		return web.Serve(retrieval)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 180*time.Second)
	defer cancel()

	switch command {
	case "--index":
		return retrieval.IndexSamples(ctx)
	case "--retrieve":
		hit, err := retrieval.Retrieve(ctx, question)
		if err != nil {
			return err
		}
		if hit == nil {
			fmt.Println("向量库没有返回摘录。")
			return nil
		}
		fmt.Printf("相似度 %.3f｜%s\n", hit.Score, hit.Payload.Excerpt())
		return nil
	}

	ask := agent.Ask
	if command == "--ask-fast" {
		ask = agent.AskFast
	}
	result, err := ask(ctx, retrieval, question)
	if err != nil {
		return err
	}
	fmt.Println(result.Text)
	for _, row := range result.Screening {
		status := map[string]string{"included": "纳入", "excluded": "排除", "pending": "待核实"}[row.Status]
		fmt.Printf("%s｜%s｜%s\n%s\n", status, row.DOI, row.Title, row.Reason)
		if row.Evidence != "" {
			fmt.Printf("摘要原句：%s\n", row.Evidence)
		}
	}
	if result.Citation != nil {
		fmt.Print(result.Citation.Content)
	}
	sources := result.Sources
	if len(sources) == 0 && result.Source != nil {
		sources = []knowledge.Chunk{*result.Source}
	}
	for _, source := range sources {
		fmt.Printf("检索来源：%s，第 %d 页\n", source.Paper, source.Page)
	}
	for _, source := range result.WebSources {
		fmt.Printf("公开来源：%s｜%s\n", source.Title, source.URL)
	}
	return nil
}

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

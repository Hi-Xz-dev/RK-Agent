package agent

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"time"
	"unicode"

	"rk-agent/internal/citations"
	"rk-agent/internal/ops"
	"rk-agent/internal/papers"
)

func asksForCitationExport(question string) bool {
	lower := strings.ToLower(question)
	if strings.Contains(question, "不要联网") || strings.Contains(question, "只查内部") {
		return false
	}
	action := strings.Contains(question, "导出") || strings.Contains(question, "生成") ||
		strings.Contains(question, "下载") || strings.Contains(lower, "export")
	format := strings.Contains(lower, "bibtex") || strings.Contains(question, "参考文献")
	return action && format
}

var citationTitlePattern = regexp.MustCompile(`《([^》]+)》|“([^”]+)”|"([^"]+)"`)

func citationTitle(question string) string {
	matches := citationTitlePattern.FindAllStringSubmatch(question, 2)
	if len(matches) != 1 {
		return ""
	}
	for _, value := range matches[0][1:] {
		if title := strings.TrimSpace(value); title != "" && len([]rune(title)) <= 480 {
			return title
		}
	}
	return ""
}

func sameCitationTitle(a, b string) bool {
	normalize := func(title string) string {
		return strings.ToLower(strings.TrimRight(strings.Join(strings.Fields(title), " "), ".。"))
	}
	return normalize(a) == normalize(b)
}

func relatedCitationTitle(query, title string) bool {
	words := func(value string) []string {
		return strings.FieldsFunc(strings.ToLower(value), func(r rune) bool {
			return !unicode.IsLetter(r) && !unicode.IsDigit(r)
		})
	}
	queryWords, titleWords := words(query), words(title)
	if len(queryWords) == 0 || len(titleWords) == 0 {
		return false
	}
	if len(queryWords) == 1 {
		return strings.Contains(strings.Join(titleWords, " "), queryWords[0])
	}
	available := make(map[string]bool)
	for _, word := range titleWords {
		available[word] = true
	}
	var shared int
	for _, word := range queryWords {
		if available[word] {
			delete(available, word)
			shared++
		}
	}
	return shared >= 2 && shared*2 >= len(queryWords)
}

func findCitationTitle(ctx context.Context, client *http.Client, title string) ([]string, []papers.Source, error) {
	ctx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	rows, err := papers.Search(ctx, client, title, "")
	if err != nil {
		return nil, nil, err
	}
	var exact []string
	var related []papers.Source
	for _, row := range rows {
		if sameCitationTitle(title, row.Title) {
			exact = append(exact, row.DOI)
		}
		if relatedCitationTitle(title, row.Title) {
			related = append(related, row)
		}
	}
	if len(exact) == 1 {
		return exact, nil, nil
	}
	return nil, related, nil
}

type citationLookup struct {
	record papers.Citation
	err    error
}

func lookupCitationBatch(ctx context.Context, client *http.Client, dois []string) []citationLookup {
	ctx, cancel := context.WithTimeout(ctx, 24*time.Second)
	defer cancel()
	results := make([]citationLookup, len(dois))
	slots := make(chan struct{}, 3)
	var pending sync.WaitGroup
	for i, doi := range dois {
		pending.Go(func() {
			select {
			case slots <- struct{}{}:
				defer func() { <-slots }()
			case <-ctx.Done():
				results[i].err = ctx.Err()
				return
			}
			lookupCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
			defer cancel()
			results[i].record, results[i].err = papers.LookupCitation(lookupCtx, client, doi)
		})
	}
	pending.Wait()
	return results
}

func runCitationTask(ctx context.Context, client *http.Client, question string, progress func(Progress) error) (Answer, error) {
	dois := papers.CitationDOIs(question)
	title := ""
	if len(dois) == 0 {
		title = citationTitle(question)
		if title == "" {
			return Answer{Text: "请提供论文 DOI、用《》括起论文题名，或从公开来源选择论文后导出。"}, nil
		}
	}
	if len(dois) > citations.BatchLimit {
		return Answer{Text: fmt.Sprintf("每次最多导出 %d 篇论文，请分批提交。", citations.BatchLimit)}, nil
	}
	report := func(step, status string) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if progress != nil {
			return progress(Progress{Step: step, Status: status})
		}
		return nil
	}
	if err := report("citation_lookup", "running"); err != nil {
		return Answer{}, err
	}
	started := time.Now()
	finishLookup := func(status string) error {
		ops.LogStage(ctx, "citation_lookup", status, started)
		return report("citation_lookup", status)
	}
	answer := Answer{}
	if title != "" {
		answer.Tools = append(answer.Tools, papers.ToolName)
		var err error
		dois, answer.WebSources, err = findCitationTitle(ctx, client, title)
		if err != nil {
			answer.Text = "暂时无法按题名检索 Crossref，请稍后重试。"
			return answer, finishLookup(ops.FailureStatus(err))
		}
		if len(dois) == 0 {
			if len(answer.WebSources) > 0 {
				answer.Text = "找到可能相关的论文。请核对题名和 DOI，勾选后导出。"
				return answer, finishLookup("selection_needed")
			}
			answer.Text = "Crossref 未找到相关论文。请核对完整题名或提供 DOI。"
			return answer, finishLookup("no_sources")
		}
	}
	answer.Tools = append(answer.Tools, "lookup_citation")
	var records []papers.Citation
	var failures []string
	status := "no_sources"
	for i, result := range lookupCitationBatch(ctx, client, dois) {
		if result.err == nil {
			records = append(records, result.record)
			answer.WebSources = append(answer.WebSources, result.record.Source())
			continue
		}
		reason := "查询暂不可用"
		if errors.Is(result.err, papers.ErrCitationNotFound) {
			reason = "未找到元数据"
		} else {
			status = ops.FailureStatus(result.err)
			if status == "timeout" {
				reason = "查询超时"
			}
		}
		failures = append(failures, dois[i]+"（"+reason+"）")
	}
	if len(records) == 0 {
		answer.Text = "没有可导出的论文。\n" + strings.Join(failures, "\n")
		return answer, finishLookup(status)
	}
	status = "completed"
	if len(failures) > 0 {
		status = "partial"
	}
	if err := finishLookup(status); err != nil {
		return Answer{}, err
	}
	if err := report("citation_export", "running"); err != nil {
		return Answer{}, err
	}
	toolName := citations.ToolName
	if len(records) > 1 {
		toolName = citations.BatchToolName
	}
	answer.Tools = append(answer.Tools, toolName)
	started = time.Now()
	exportCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	artifact, err := citations.GenerateBatch(exportCtx, records)
	cancel()
	status = "finished"
	if err != nil {
		status = ops.FailureStatus(err)
		answer.Text = "已核对论文元数据，暂时无法生成 BibTeX。"
	} else {
		answer.Citation = &artifact
		answer.Text = fmt.Sprintf("已生成 %d 篇论文的 BibTeX。", len(records))
	}
	if len(failures) > 0 {
		answer.Text += "\n未导出 " + fmt.Sprint(len(failures)) + " 篇：\n" + strings.Join(failures, "\n")
	}
	ops.LogStage(ctx, "citation_export", status, started)
	return answer, report("citation_export", status)
}

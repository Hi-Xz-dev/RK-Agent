package knowledge

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os/exec"
	"rk-agent/internal/pdf"
	"strconv"
	"strings"
)

func (retrieval Client) pdfChunks(ctx context.Context, path string, doc pdfDocument) ([]Chunk, error) {
	out, err := exec.CommandContext(ctx, "pdftotext", "-enc", "UTF-8", "-f", "1",
		"-l", strconv.Itoa(maxPDFPages+1), path, "-").Output()
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			return nil, errInvalidPDF
		}
		return nil, fmt.Errorf("启动 PDF 解析器: %w", err)
	}
	// Poppler 用换页符结束每一页，包括空白页。只去掉最后的分隔符。
	pages := strings.Split(strings.TrimSuffix(string(out), "\f"), "\f")
	if len(pages) > maxPDFPages {
		return nil, fmt.Errorf("%w（最多 %d 页）", errInvalidPDF, maxPDFPages)
	}

	layout, err := exec.CommandContext(ctx, "pdftotext", "-bbox", "-enc", "UTF-8", "-f", "1",
		"-l", strconv.Itoa(maxPDFPages), path, "-").Output()
	var tables [][][]string
	if err == nil {
		tables, err = pdf.TablePages(layout)
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if err != nil {
		log.Printf("PDF 表格坐标提取失败，使用正文: %v", err)
	}

	const size, overlap = 800, 100
	var chunks []Chunk
	for i, page := range pages {
		scanned := strings.TrimSpace(page) == ""
		if scanned {
			page, err = pdf.RecognizePage(ctx, path, i+1)
			if err != nil {
				return nil, err
			}
		}
		if !scanned && i < len(tables) && len(tables[i]) > 0 {
			var formatted []string
			for _, rows := range tables[i] {
				formatted = append(formatted, strings.Join(rows, "\n"))
			}
			combined := strings.Join(formatted, "\n\n") + "\n\n" + strings.TrimSpace(page)
			if len([]rune(combined)) <= size {
				page = combined
			} else {
				for _, rows := range tables[i] {
					// 每组都保留表头，避免长表切片后丢失列名和单位。
					for start := 1; start < len(rows); start += 6 {
						group := strings.Join(rows[start:min(start+6, len(rows))], "\n")
						chunks = append(chunks, Chunk{
							Paper: doc.Title, Page: i + 1, Text: rows[0] + "\n" + group, DocumentID: doc.ID, Version: doc.Version,
						})
						if len(chunks) > maxPDFChunks {
							return nil, fmt.Errorf("%w（正文超出可索引长度）", errInvalidPDF)
						}
					}
				}
			}
		}
		chart := false
		if !scanned && pdf.ChartCaption.MatchString(page) {
			values, chartErr := pdf.ExtractChartPage(ctx, path, i+1)
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			if chartErr != nil {
				log.Printf("PDF 图表第 %d 页提取失败: %v", i+1, chartErr)
			}
			if values == "" {
				values, chartErr = retrieval.describePDFChart(ctx, path, i+1)
				if ctx.Err() != nil {
					return nil, ctx.Err()
				}
				if chartErr != nil {
					log.Printf("PDF 图像模型无法读取第 %d 页: %v", i+1, chartErr)
				}
			}
			if values != "" {
				page = values + "\n\n" + strings.TrimSpace(page)
				chart = true
			}
		}
		text := []rune(strings.TrimSpace(page))
		for start := 0; start < len(text); start += size - overlap {
			end := min(start+size, len(text))
			chunks = append(chunks, Chunk{
				Paper: doc.Title, Page: i + 1, Text: string(text[start:end]), DocumentID: doc.ID, Version: doc.Version, OCR: scanned, Chart: chart,
			})
			if len(chunks) > maxPDFChunks {
				return nil, fmt.Errorf("%w（正文超出可索引长度）", errInvalidPDF)
			}
			if end == len(text) {
				break
			}
		}
	}
	if len(chunks) == 0 {
		return nil, errInvalidPDF
	}
	return chunks, nil
}

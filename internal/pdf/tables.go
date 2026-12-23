package pdf

import (
	"encoding/xml"
	"regexp"
	"sort"
	"strings"
)

type pdfWord struct {
	XMin float64 `xml:"xMin,attr"`
	XMax float64 `xml:"xMax,attr"`
	YMin float64 `xml:"yMin,attr"`
	YMax float64 `xml:"yMax,attr"`
	Text string  `xml:",chardata"`
}

type pdfTableRow struct {
	words   []pdfWord
	numbers []int
}

var Number = regexp.MustCompile(`^[−+\-]?[0-9０-９]+(?:[,.][0-9０-９]+)*%?$`)

func TablePages(data []byte) ([][][]string, error) {
	var doc struct {
		Pages []struct {
			Words []pdfWord `xml:"word"`
		} `xml:"body>doc>page"`
	}
	if err := xml.Unmarshal(data, &doc); err != nil {
		return nil, err
	}
	pages := make([][][]string, len(doc.Pages))
	for i, page := range doc.Pages {
		pages[i] = tableRows(page.Words)
	}
	return pages, nil
}

func tableRows(words []pdfWord) [][]string {
	// Poppler 的 XML 按阅读顺序输出，按视觉坐标重新组成表格行。
	center := func(word pdfWord) float64 { return (word.YMin + word.YMax) / 2 }
	sort.SliceStable(words, func(i, j int) bool { return center(words[i]) < center(words[j]) })
	var rows []pdfTableRow
	for _, word := range words {
		if len(rows) == 0 || center(word)-center(rows[len(rows)-1].words[0]) > 3 {
			rows = append(rows, pdfTableRow{})
		}
		row := &rows[len(rows)-1]
		row.words = append(row.words, word)
	}
	for i := range rows {
		row := &rows[i]
		sort.SliceStable(row.words, func(a, b int) bool { return row.words[a].XMin < row.words[b].XMin })
		for j := 1; j < len(row.words); j++ {
			if Number.MatchString(row.words[j].Text) {
				row.numbers = append(row.numbers, j)
			}
		}
		// 紧跟在句子里的数字通常不是独立表格列。
		if len(row.numbers) > 0 {
			first := row.numbers[0]
			if row.words[first].XMin-row.words[first-1].XMax < 10 {
				row.numbers = nil
			}
		}
	}
	var result [][]string
	for start := 1; start < len(rows); {
		end := start + 1
		for end < len(rows) && alignedPDFRows(rows[start], rows[end]) {
			end++
		}
		if end-start >= 2 {
			if table := labeledPDFRows(rows, start, end); len(table) > 1 {
				result = append(result, table)
			}
		}
		start = end
	}
	return result
}

func alignedPDFRows(a, b pdfTableRow) bool {
	if len(a.numbers) == 0 || len(a.numbers) != len(b.numbers) {
		return false
	}
	for i, index := range a.numbers {
		left, right := a.words[index], b.words[b.numbers[i]]
		delta := left.XMax - right.XMax
		if delta < -12 || delta > 12 {
			return false
		}
	}
	return true
}

func labeledPDFRows(rows []pdfTableRow, start, end int) []string {
	first := rows[start]
	labels := make([]string, len(first.numbers))
	for column, index := range first.numbers {
		left := first.words[first.numbers[0]-1].XMax
		if column > 0 {
			left = first.words[first.numbers[column-1]].XMax
		}
		right := first.words[index].XMax
		for h := start - 1; h >= max(0, start-3) && labels[column] == ""; h-- {
			var parts []string
			for _, word := range rows[h].words {
				if word.XMin > left && word.XMin < right && !Number.MatchString(word.Text) {
					parts = append(parts, word.Text)
				}
			}
			labels[column] = strings.Join(parts, " ")
		}
		if labels[column] == "" || strings.ContainsAny(labels[column], "。！？") {
			return nil
		}
	}
	// 合并表头常把单位放在单独一行。保留原表头，方便核对单位与适用范围。
	var header []string
	for _, row := range rows[max(0, start-3):start] {
		var parts []string
		for _, word := range row.words {
			parts = append(parts, word.Text)
		}
		header = append(header, strings.Join(parts, " "))
	}
	result := []string{"表头：" + strings.Join(header, " / ")}
	for _, row := range rows[start:end] {
		var parts []string
		firstNumber := row.numbers[0]
		for _, word := range row.words[:firstNumber] {
			parts = append(parts, word.Text)
		}
		for column, index := range row.numbers {
			parts = append(parts, labels[column]+"："+row.words[index].Text)
		}
		for _, word := range row.words[row.numbers[len(row.numbers)-1]+1:] {
			parts = append(parts, word.Text)
		}
		result = append(result, strings.Join(parts, " | "))
	}
	return result
}

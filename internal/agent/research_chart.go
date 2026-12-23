package agent

import (
	"errors"
	"fmt"
	"regexp"
	"rk-agent/internal/pdf"
	"strings"
)

var (
	errUnsupportedChartClaim = errors.New("图表陈述与引用的图表记录不一致")
	chartWindowPattern       = regexp.MustCompile(`^([0-9]{1,2})\s*[-—–－~～至到]+\s*([0-9]{1,2})\s*时?$`)
)

type synthesisChartCell struct {
	SourceID int    `json:"source_id"`
	Series   string `json:"series"`
	Window   string `json:"window"`
	Value    string `json:"value"`
}

type chartObservation struct {
	series, window, value, unit string
	peak                        bool
}

func normalizedChartWindow(value string) string {
	parts := chartWindowPattern.FindStringSubmatch(strings.TrimSpace(value))
	if len(parts) == 0 {
		return ""
	}
	return parts[1] + "—" + parts[2] + " 时"
}

// readChartObservations uses the rows written by the deterministic PDF chart extractor.
func readChartObservations(source synthesisSource) []chartObservation {
	if !source.Chart {
		return nil
	}
	header, body, ok := strings.Cut(source.Text, "\n")
	if !ok || !strings.HasPrefix(header, "柱状图读取记录（按图例、横轴和柱顶标注）") {
		return nil
	}
	_, unit, _ := strings.Cut(header, "单位：")
	var rows []chartObservation
	type peakKey struct{ series, window, value string }
	peaks := make(map[peakKey]bool)
	for _, line := range strings.Split(body, "\n") {
		if series, peak, found := strings.Cut(line, "最多的时段："); found {
			windows, value, valid := strings.Cut(peak, "；最大值：")
			if valid {
				for _, window := range strings.Split(windows, "、") {
					peaks[peakKey{series, normalizedChartWindow(window), strings.TrimSpace(value)}] = true
				}
			}
			continue
		}
		window, point, ok := strings.Cut(line, " | ")
		if !ok {
			continue
		}
		series, value, ok := strings.Cut(point, "：")
		window, series, value = normalizedChartWindow(window), strings.TrimSpace(series), strings.TrimSpace(value)
		if !ok || window == "" || series == "" || !pdf.Number.MatchString(value) {
			continue
		}
		rows = append(rows, chartObservation{series: series, window: window, value: value, unit: strings.TrimSpace(unit), peak: peaks[peakKey{series, window, value}]})
	}
	return rows
}

func renderChartClaims(answer synthesisAnswer, evidence synthesisEvidence, peakOnly bool) ([]string, error) {
	charts := make(map[int][]chartObservation)
	for _, id := range answer.InternalRefs {
		if rows := readChartObservations(evidence.Internal[id-1]); len(rows) > 0 {
			charts[id] = rows
		}
	}
	if len(charts) == 0 && len(answer.ChartCells) == 0 {
		return nil, nil
	}
	if peakOnly && len(answer.ChartCells) == 0 {
		for _, id := range answer.InternalRefs {
			for _, row := range charts[id] {
				if row.peak {
					answer.ChartCells = append(answer.ChartCells, synthesisChartCell{id, row.series, row.window, row.value})
				}
			}
		}
	}
	if len(answer.ChartCells) == 0 || (!peakOnly && len(synthesisNumbers(answer.Analysis)) > 0) {
		return nil, fmt.Errorf("%w：图表读数需要单独列出", errUnsupportedChartClaim)
	}
	var lines []string
	seen := make(map[string]bool)
	for _, cell := range answer.ChartCells {
		window := normalizedChartWindow(cell.Window)
		series, value := strings.TrimSpace(cell.Series), strings.TrimSpace(cell.Value)
		var match chartObservation
		for _, row := range charts[cell.SourceID] {
			if row.series == series && row.window == window && row.value == value {
				match = row
				break
			}
		}
		if match.series == "" {
			return nil, fmt.Errorf("%w：%s %s %s", errUnsupportedChartClaim, series, window, value)
		}
		if peakOnly && !match.peak {
			return nil, fmt.Errorf("%w：%s %s 未标记为最高值", errUnsupportedChartClaim, series, window)
		}
		line := fmt.Sprintf("%s · %s · %s%s", match.series, match.window, match.value, match.unit)
		if !seen[line] {
			seen[line] = true
			lines = append(lines, line)
		}
	}
	return lines, nil
}

// Chart values are supplied by the verified rows. Keep only narrative sentences
// that do not introduce a second, independently generated set of numeric claims.
func chartNarrative(text string) string {
	lines := strings.FieldsFunc(text, func(r rune) bool {
		return strings.ContainsRune("。；！？\n", r)
	})
	var useful []string
	for _, line := range lines {
		if line = strings.TrimSpace(line); line != "" && len(synthesisNumbers(line)) == 0 {
			useful = append(useful, line)
		}
	}
	if len(useful) == 0 {
		return ""
	}
	return strings.Join(useful, "。") + "。"
}

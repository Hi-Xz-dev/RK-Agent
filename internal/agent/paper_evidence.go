package agent

import (
	"regexp"
	"strings"
)

type paperExcerpt struct {
	ID   int    `json:"id"`
	Text string `json:"text"`
}

var excerptBreaks = regexp.MustCompile(`[.!?。！？](?:[\p{Zs}\t]+|\n|$)|[。！？]|\n`)

// Retain the original text of the excerpts. A decimal point is not a boundary.
func paperExcerpts(text string) []paperExcerpt {
	var excerpts []paperExcerpt
	start := 0
	add := func(end int) {
		if value := strings.TrimSpace(text[start:end]); value != "" {
			excerpts = append(excerpts, paperExcerpt{ID: len(excerpts) + 1, Text: value})
		}
		start = end
	}
	for _, match := range excerptBreaks.FindAllStringIndex(text, -1) {
		add(match[1])
	}
	add(len(text))
	return excerpts
}

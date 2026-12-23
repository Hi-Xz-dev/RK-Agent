package citations

import (
	"strings"
	"testing"

	"rk-agent/internal/papers"
)

func TestMCPBibTeXExport(t *testing.T) {
	record := papers.Citation{
		DOI: "10.1234/example", Title: "Food & demand {forecasting}",
		Authors: []string{"Li Wang", "Jia Chen"}, Year: 2025, Journal: "Test Journal", Type: "journal-article",
	}
	file, err := Generate(t.Context(), record)
	if err != nil {
		t.Fatal(err)
	}
	for _, field := range []string{`@article{`, `Food \& demand \{forecasting\}`, "Li Wang and Jia Chen", "2025", record.DOI} {
		if !strings.Contains(file.Content, field) || file.Filename != "reference.bib" {
			t.Fatalf("invalid file: %#v", file)
		}
	}
	record.DOI = ""
	if _, err := Generate(t.Context(), record); err == nil {
		t.Fatal("MCP exported a record with no DOI")
	}
}

func TestMCPBatchExportDeduplicatesAndKeepsKeysDistinct(t *testing.T) {
	records := []papers.Citation{
		{DOI: "10.1234/example.1", Title: "First paper", Volume: "4", Issue: "2", Pages: "1-5"},
		{DOI: "10.1234/example-1", Title: "Second paper"},
		{DOI: "10.1234/EXAMPLE.1", Title: "Duplicate"},
	}
	file, err := GenerateBatch(t.Context(), records)
	if err != nil {
		t.Fatal(err)
	}
	if file.Filename != "references.bib" || strings.Count(file.Content, "@misc{") != 2 ||
		!strings.Contains(file.Content, "First paper") || !strings.Contains(file.Content, "Second paper") ||
		strings.Contains(file.Content, "Duplicate") || !strings.Contains(file.Content, "pages = {1-5}") {
		t.Fatalf("invalid batch: %#v", file)
	}
	lines := strings.Split(file.Content, "\n")
	keys := map[string]bool{}
	for _, line := range lines {
		if strings.HasPrefix(line, "@") {
			if keys[line] {
				t.Fatal("duplicate BibTeX key")
			}
			keys[line] = true
		}
	}
}

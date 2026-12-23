package agent

import "testing"

func TestLiteratureRequestValidatesSeparatePublicInput(t *testing.T) {
	tests := []struct {
		name  string
		input LiteratureRequest
		valid bool
	}{
		{"公开主题", LiteratureRequest{InternalQuestion: "查内部客流图", PublicTopic: "restaurant forecasting"}, true},
		{"两个 DOI", LiteratureRequest{InternalQuestion: "查内部客流图", DOIs: []string{"10.1234/a", "https://doi.org/10.1234/b"}}, true},
		{"同时填主题和 DOI", LiteratureRequest{InternalQuestion: "查客流图", PublicTopic: "topic", DOIs: []string{"10.1234/a"}}, false},
		{"重复 DOI", LiteratureRequest{InternalQuestion: "查客流图", DOIs: []string{"10.1234/A", "https://doi.org/10.1234/a"}}, false},
		{"缺内部问题", LiteratureRequest{DOIs: []string{"10.1234/a"}}, false},
		{"目标禁止联网", LiteratureRequest{InternalQuestion: "查客流图", PublicTopic: "topic", Goal: "只用内部资料"}, false},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if err := test.input.Validate(); (err == nil) != test.valid {
				t.Fatalf("要求 valid=%t，实际错误 %v", test.valid, err)
			}
		})
	}
}

package agent

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestCitationIDsAcceptNumbersAndNumericStrings(t *testing.T) {
	var ids citationIDs
	if err := json.Unmarshal([]byte(`[4, "5", "unexpected", -1]`), &ids); err != nil || len(ids) != 2 || ids[0] != 4 || ids[1] != 5 {
		t.Fatalf("citation IDs = %v, %v", ids, err)
	}
}

func TestSplitHandbookAndPublicResearch(t *testing.T) {
	question := "根据临港店手册的周末客流图，再查一篇关于餐厅需求预测的公开论文，给出周末排班建议，并标明依据。"
	local, public := splitExplicitSources(question)
	if !strings.Contains(local, "客流图") || !strings.Contains(local, "排班建议") ||
		!strings.Contains(public, "餐厅需求预测") || strings.Contains(public, "临港店") {
		t.Fatalf("local=%q public=%q", local, public)
	}
}

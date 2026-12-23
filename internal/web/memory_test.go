package web

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"rk-agent/internal/agent"
)

func TestMemoryInputAndUnavailableStore(t *testing.T) {
	mux := http.NewServeMux()
	(*conversationMemory)(nil).register(mux)
	for _, test := range []struct {
		path, media, body string
		status            int
	}{
		{"/api/memory/session", "text/plain", "{}", http.StatusUnsupportedMediaType},
		{"/api/memory/session", "application/json", "{}{}", http.StatusBadRequest},
		{"/api/memory/session", "application/json", "{}", http.StatusServiceUnavailable},
		{"/api/memory/delete", "application/json", `{"token":"invalid"}`, http.StatusBadRequest},
	} {
		request := httptest.NewRequest(http.MethodPost, test.path, strings.NewReader(test.body))
		request.Header.Set("Content-Type", test.media)
		response := httptest.NewRecorder()
		mux.ServeHTTP(response, request)
		if response.Code != test.status {
			t.Errorf("%s: got %d, want %d", test.path, response.Code, test.status)
		}
	}
}

func TestConversationHistoryBound(t *testing.T) {
	history := boundedHistory([]agent.Turn{
		{Question: "旧主题", Answer: "旧答案"},
		{Question: strings.Repeat("中", 2001), Answer: "正文"},
		{Question: "没有答案", Answer: " "},
		{Question: "最新", Answer: "最新答案"},
	})
	if len(history) != 2 || history[0].Question != strings.Repeat("中", 2000) || history[1].Question != "最新" {
		t.Fatal("上下文没有正确限制轮次、长度或空回答")
	}
}

package web

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func TestHealthDoesNotProbeDependencies(t *testing.T) {
	mux := http.NewServeMux()
	registerHealth(mux, http.DefaultClient, readinessConfig{pingMySQL: func(context.Context) error {
		t.Fatal("liveness should not reach MySQL")
		return nil
	}})
	response := httptest.NewRecorder()
	mux.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/healthz", nil))
	if response.Code != http.StatusOK || response.Body.String() != "{\"status\":\"ok\"}\n" {
		t.Fatalf("unexpected liveness response: %d %s", response.Code, response.Body)
	}
}

func TestReadinessReportsMissingModelAndUnavailableServices(t *testing.T) {
	var inventoryCalls atomic.Int32
	qdrantAvailable := atomic.Bool{}
	qdrantAvailable.Store(true)
	service := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/qdrant/readyz":
			if !qdrantAvailable.Load() {
				w.WriteHeader(http.StatusServiceUnavailable)
			}
		case "/ollama/api/tags":
			inventoryCalls.Add(1)
			w.Write([]byte(`{"models":[{"name":"chat:latest"},{"model":"embedding:v1"}]}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer service.Close()

	config := readinessConfig{
		qdrant:     service.URL + "/qdrant",
		ollama:     service.URL + "/ollama",
		model:      "chat",
		embed:      service.URL + "/ollama/api/embed",
		embedModel: "embedding:v1",
		pingMySQL:  func(context.Context) error { return nil },
	}
	probe := func(config readinessConfig, wantCode int) healthResponse {
		t.Helper()
		mux := http.NewServeMux()
		registerHealth(mux, service.Client(), config)
		response := httptest.NewRecorder()
		mux.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/readyz", nil))
		var result healthResponse
		if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil || response.Code != wantCode {
			t.Fatalf("unexpected readiness: %d %s (%v)", response.Code, response.Body, err)
		}
		return result
	}
	result := probe(config, http.StatusOK)
	if result.Status != "ready" || result.Checks["embedding_model"] != "ok" || inventoryCalls.Load() != 1 {
		t.Fatalf("healthy backend check: %#v, inventory requests: %d", result, inventoryCalls.Load())
	}
	config.model = "absent"
	config.pingMySQL = func(context.Context) error { return errors.New("do not expose DSN") }
	qdrantAvailable.Store(false)
	result = probe(config, http.StatusServiceUnavailable)
	if result.Checks["chat_model"] != "missing_model" || result.Checks["embedding_model"] != "ok" ||
		result.Checks["mysql"] != "unavailable" || result.Checks["qdrant"] != "unavailable" {
		t.Fatalf("degraded backend check: %#v", result)
	}
}

func TestReadinessDoesNotExposeUpstreamPayloadOrWaitPastCancellation(t *testing.T) {
	service := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte("private upstream details"))
	}))
	defer service.Close()
	mux := http.NewServeMux()
	registerHealth(mux, service.Client(), readinessConfig{
		ollama: service.URL, embed: service.URL + "/api/embed", model: "chat",
	})
	response := httptest.NewRecorder()
	mux.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/readyz", nil))
	if response.Code != http.StatusServiceUnavailable || strings.Contains(response.Body.String(), "private upstream") {
		t.Fatalf("upstream leak or wrong status: %d %s", response.Code, response.Body)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	results := readyChecks(ctx, service.Client(), readinessConfig{pingMySQL: func(ctx context.Context) error {
		<-ctx.Done()
		return ctx.Err()
	}})
	if results["mysql"] != "unavailable" || results["chat_model"] != "unavailable" {
		t.Fatalf("canceled readiness returned healthy: %#v", results)
	}
}

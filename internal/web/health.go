package web

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

type readinessConfig struct {
	qdrant, ollama, model, embed, embedModel string
	pingMySQL                                func(context.Context) error
}

type healthResponse struct {
	Status string            `json:"status"`
	Checks map[string]string `json:"checks,omitempty"`
}

func registerHealth(mux *http.ServeMux, client *http.Client, config readinessConfig) {
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		writeHealth(w, http.StatusOK, healthResponse{Status: "ok"})
	})
	mux.HandleFunc("GET /readyz", func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
		defer cancel()
		checks := readyChecks(ctx, client, config)
		for _, state := range checks {
			if state != "ok" && state != "disabled" {
				writeHealth(w, http.StatusServiceUnavailable, healthResponse{Status: "unavailable", Checks: checks})
				return
			}
		}
		writeHealth(w, http.StatusOK, healthResponse{Status: "ready", Checks: checks})
	})
}

func writeHealth(w http.ResponseWriter, code int, response healthResponse) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(response)
}

func readyChecks(ctx context.Context, client *http.Client, config readinessConfig) map[string]string {
	type checkResult struct{ name, state string }
	results := make(chan checkResult, 4)
	go func() {
		state := "disabled"
		if config.pingMySQL != nil {
			state = "ok"
			if config.pingMySQL(ctx) != nil {
				state = "unavailable"
			}
		}
		results <- checkResult{"mysql", state}
	}()
	go func() {
		resp := getProbe(ctx, client, probeEndpoint(config.qdrant, "", "/readyz"))
		state := "unavailable"
		if resp != nil {
			resp.Body.Close()
			state = "ok"
		}
		results <- checkResult{"qdrant", state}
	}()
	chatURL := probeEndpoint(config.ollama, "", "/api/tags")
	embedURL := probeEndpoint(config.embed, "/api/embed", "/api/tags")
	checkModels := func(endpoint string, requested map[string]string) {
		models := installedModels(ctx, client, endpoint)
		for check, model := range requested {
			state := "unavailable"
			if models != nil {
				state = "missing_model"
				if model != "" && models[modelNameWithTag(model)] {
					state = "ok"
				}
			}
			results <- checkResult{check, state}
		}
	}
	if chatURL == embedURL {
		go checkModels(chatURL, map[string]string{"chat_model": config.model, "embedding_model": config.embedModel})
	} else {
		go checkModels(chatURL, map[string]string{"chat_model": config.model})
		go checkModels(embedURL, map[string]string{"embedding_model": config.embedModel})
	}
	checks := map[string]string{
		"mysql": "unavailable", "qdrant": "unavailable", "chat_model": "unavailable", "embedding_model": "unavailable",
	}
	for range len(checks) {
		select {
		case result := <-results:
			checks[result.name] = result.state
		case <-ctx.Done():
			return checks
		}
	}
	return checks
}

func probeEndpoint(raw, drop, appendPath string) string {
	target, err := url.Parse(raw)
	if err != nil || (target.Scheme != "http" && target.Scheme != "https") || target.Host == "" {
		return ""
	}
	prefix, ok := strings.CutSuffix(strings.TrimRight(target.Path, "/"), drop)
	if !ok {
		return ""
	}
	target.Path, target.RawPath, target.Fragment = prefix+appendPath, "", ""
	return target.String()
}

func getProbe(ctx context.Context, client *http.Client, endpoint string) *http.Response {
	if endpoint == "" {
		return nil
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil
	}
	if resp.StatusCode != http.StatusOK {
		resp.Body.Close()
		return nil
	}
	return resp
}

func installedModels(ctx context.Context, client *http.Client, endpoint string) map[string]bool {
	resp := getProbe(ctx, client, endpoint)
	if resp == nil {
		return nil
	}
	defer resp.Body.Close()
	var listing struct {
		Models []struct {
			Name  string `json:"name"`
			Model string `json:"model"`
		} `json:"models"`
	}
	if json.NewDecoder(io.LimitReader(resp.Body, 2<<20)).Decode(&listing) != nil || listing.Models == nil {
		return nil
	}
	models := make(map[string]bool, len(listing.Models))
	for _, row := range listing.Models {
		name := row.Name
		if name == "" {
			name = row.Model
		}
		if name != "" {
			models[modelNameWithTag(name)] = true
		}
	}
	return models
}

func modelNameWithTag(name string) string {
	last := name[strings.LastIndexByte(name, '/')+1:]
	if !strings.Contains(last, ":") {
		return name + ":latest"
	}
	return name
}

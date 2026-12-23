package knowledge

import (
	"bytes"
	"context"
	"database/sql"
	_ "embed"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
)

const (
	// EmbeddingModel is the Ollama model used for retrieval and indexing.
	EmbeddingModel = "qwen3-embedding:0.6b"
	collectionPath = "/collections/paper_chunks"
)

type Chunk struct {
	Paper      string `json:"paper"`
	Page       int    `json:"page"`
	Text       string `json:"text"`
	DocumentID int64  `json:"documentId,omitempty"`
	Version    int    `json:"version,omitempty"`
	OCR        bool   `json:"ocr,omitempty"`
	Chart      bool   `json:"chart,omitempty"`
}

var paperChunks = []Chunk{
	{Paper: "练习论文 A", Page: 3, Text: "实验样本为 120 份。"},
	{Paper: "练习论文 B", Page: 2, Text: "实验采用问卷调查方法。"},
}

//go:embed krusty-krab-staff-guide.md
var krustyKrabStaffGuide string

//go:embed krusty-krab-customer-guide.md
var krustyKrabCustomerGuide string

func (chunk Chunk) Excerpt() string {
	return fmt.Sprintf("%s，第 %d 页。%s", chunk.Paper, chunk.Page, chunk.Text)
}

type Client struct {
	httpClient    *http.Client
	embedURL      string
	qdrantURL     string
	documents     *documentStore
	currentPDFIDs *[]int64
	documentScope int64
}

// Open initializes the retrieval client and the optional document store.
func Open(ctx context.Context, httpClient *http.Client, embedURL, qdrantURL string) (Client, error) {
	client := Client{httpClient: httpClient, embedURL: embedURL, qdrantURL: strings.TrimRight(qdrantURL, "/")}
	if client.embedURL == "" || client.qdrantURL == "" {
		return Client{}, fmt.Errorf("请设置 RK_EMBED_URL 和 RK_QDRANT_URL")
	}
	documents, err := openDocuments(ctx)
	client.documents = documents
	return client, err
}

// MetadataDB exposes the configured MySQL pool shared by web metadata stores.
func (client Client) MetadataDB() *sql.DB {
	if client.documents == nil {
		return nil
	}
	return client.documents.db
}

func (client Client) Close() error {
	if client.documents != nil {
		return client.documents.db.Close()
	}
	return nil
}

func (client Client) HTTPClient() *http.Client {
	return client.httpClient
}

// Snapshot reuses the same active PDF versions for repeated retrieval in a request.
func (client Client) Snapshot(ctx context.Context) (Client, error) {
	if client.documents != nil && client.currentPDFIDs == nil {
		ids, err := client.documents.readyIDs(ctx)
		if err != nil {
			return Client{}, fmt.Errorf("读取可检索文档: %w", err)
		}
		client.currentPDFIDs = &ids
	}
	return client, nil
}

// SnapshotVersions returns the PDF versions pinned for this request.
func (client Client) SnapshotVersions() []int64 {
	if client.currentPDFIDs == nil {
		return nil
	}
	versions := slices.Clone(*client.currentPDFIDs)
	slices.Sort(versions)
	return versions
}

// ScopeToDocument resolves the submitted version to the document's latest active version.
func (client Client) ScopeToDocument(ctx context.Context, id int64) (Client, error) {
	if client.documents == nil {
		return Client{}, ErrDocumentUnavailable
	}
	currentID, err := client.documents.activeVersion(ctx, id)
	if err != nil {
		return Client{}, err
	}
	client.documentScope = currentID
	client.currentPDFIDs = &[]int64{currentID}
	return client, nil
}

func (client Client) HasDocumentScope() bool {
	return client.documentScope > 0
}

func (client Client) RegisterDocuments(mux *http.ServeMux) {
	if client.documents != nil {
		client.documents.register(mux, client)
	}
}

// embed 让 Ollama 把每条文本变成一个向量。建立索引和检索使用同一个模型。
func (client Client) embed(ctx context.Context, texts []string) ([][]float32, error) {
	var response struct {
		Embeddings [][]float32 `json:"embeddings"`
	}
	body := map[string]any{"model": EmbeddingModel, "input": texts, "truncate": false}
	if err := client.request(ctx, http.MethodPost, client.embedURL, body, &response); err != nil {
		return nil, fmt.Errorf("生成向量: %w", err)
	}
	if len(response.Embeddings) != len(texts) {
		return nil, fmt.Errorf("Ollama 返回了 %d 个向量，预期 %d 个", len(response.Embeddings), len(texts))
	}
	for _, vector := range response.Embeddings {
		if len(vector) == 0 || len(vector) != len(response.Embeddings[0]) {
			return nil, fmt.Errorf("Ollama 返回的向量维度不一致")
		}
	}
	return response.Embeddings, nil
}

// IndexSamples 将练习摘录和两份指南转成向量，再将向量和出处一起存入 Qdrant。
func (client Client) IndexSamples(ctx context.Context) error {
	chunks := append([]Chunk(nil), paperChunks...)
	// 每份指南独立编号。一个二级标题及其正文对应一个检索片段。
	for _, guide := range []string{krustyKrabStaffGuide, krustyKrabCustomerGuide} {
		sections := strings.Split(strings.TrimSpace(guide), "\n## ")
		title := strings.TrimSpace(strings.TrimPrefix(sections[0], "# "))
		for i, section := range sections[1:] {
			chunks = append(chunks, Chunk{Paper: title, Page: i + 1, Text: strings.TrimSpace(section)})
		}
	}

	if err := client.indexChunks(ctx, chunks, 0); err != nil {
		return err
	}
	fmt.Printf("已索引 %d 段摘录\n", len(chunks))
	return nil
}

func (client Client) indexChunks(ctx context.Context, chunks []Chunk, offset int64) error {
	var vectors [][]float32
	for start := 0; start < len(chunks); start += 16 {
		var texts []string
		for _, chunk := range chunks[start:min(start+16, len(chunks))] {
			texts = append(texts, chunk.Text)
		}
		batch, err := client.embed(ctx, texts)
		if err != nil {
			return err
		}
		vectors = append(vectors, batch...)
	}

	collectionURL := client.qdrantURL + collectionPath
	var collection struct {
		Result struct {
			Exists bool `json:"exists"`
		} `json:"result"`
	}
	if err := client.request(ctx, http.MethodGet, collectionURL+"/exists", nil, &collection); err != nil {
		return fmt.Errorf("检查 Qdrant 集合: %w", err)
	}
	if !collection.Result.Exists {
		body := map[string]any{"vectors": map[string]any{"size": len(vectors[0]), "distance": "Cosine"}}
		if err := client.request(ctx, http.MethodPut, collectionURL, body, nil); err != nil {
			// 另一条导入命令也可能在此时建好了集合。
			checkErr := client.request(ctx, http.MethodGet, collectionURL+"/exists", nil, &collection)
			if checkErr != nil || !collection.Result.Exists {
				return fmt.Errorf("创建 Qdrant 集合: %w", err)
			}
		}
	}

	type point struct {
		ID      int64     `json:"id"`
		Vector  []float32 `json:"vector"`
		Payload Chunk     `json:"payload"`
	}
	var points []point
	for i, chunk := range chunks {
		points = append(points, point{ID: offset + int64(i+1), Vector: vectors[i], Payload: chunk})
	}
	if err := client.request(ctx, http.MethodPut, collectionURL+"/points?wait=true", map[string]any{"points": points}, nil); err != nil {
		return fmt.Errorf("写入 Qdrant: %w", err)
	}
	return nil
}

type Hit struct {
	ID      int     `json:"id"`
	Score   float64 `json:"score"`
	Payload Chunk   `json:"payload"`
}

// Retrieve 使用完整问题生成查询向量，取回最接近的原文和出处。
func (client Client) Retrieve(ctx context.Context, question string) (*Hit, error) {
	hits, err := client.RetrieveTop(ctx, question, 1)
	if err != nil || len(hits) == 0 {
		return nil, err
	}
	return &hits[0], nil
}

// IsStaffMealQuestion 识别员工视角的点餐或价格问题，包括口语里的「员工买」。
func IsStaffMealQuestion(question string) bool {
	if strings.Contains(question, "员工餐") || strings.Contains(question, "员工价") {
		return true
	}
	if !strings.Contains(question, "员工") {
		return false
	}
	for _, term := range []string{"买", "点单", "点餐", "下单", "用餐", "价格", "多少钱", "折扣"} {
		if strings.Contains(question, term) {
			return true
		}
	}
	return false
}

func IsChartQuestion(question string) bool {
	for _, term := range []string{"客流图", "柱状图", "折线图", "图例", "横轴", "纵轴"} {
		if strings.Contains(question, term) {
			return true
		}
	}
	return false
}

func (client Client) RetrieveTop(ctx context.Context, question string, limit int) ([]Hit, error) {
	query := question
	if IsStaffMealQuestion(question) {
		query = "员工用餐、折扣与休息 员工餐优惠 员工价 " + question
	}
	vectors, err := client.embed(ctx, []string{query})
	if err != nil {
		return nil, err
	}
	// 一次检索只看已完成入库的 PDF。原有样例没有 documentId 字段。
	visible := []any{map[string]any{"is_empty": map[string]any{"key": "documentId"}}}
	var ids []int64
	if client.currentPDFIDs != nil {
		ids = *client.currentPDFIDs
	} else if client.documents != nil {
		ids, err = client.documents.readyIDs(ctx)
		if err != nil {
			return nil, fmt.Errorf("读取可检索文档: %w", err)
		}
	}
	if len(ids) > 0 {
		visible = append(visible, map[string]any{"key": "documentId", "match": map[string]any{"any": ids}})
	}
	filter := map[string]any{"should": visible}
	if client.HasDocumentScope() {
		filter = map[string]any{"must": []any{map[string]any{
			"key": "documentId", "match": map[string]any{"value": client.documentScope},
		}}}
	}
	if IsChartQuestion(question) {
		chartFilter := make(map[string]any, len(filter)+1)
		for key, value := range filter {
			chartFilter[key] = value
		}
		must, _ := filter["must"].([]any)
		chartFilter["must"] = append(append([]any(nil), must...), map[string]any{"key": "chart", "match": map[string]any{"value": true}})
		hits, err := client.queryChunks(ctx, vectors[0], limit, chartFilter)
		if err != nil || len(hits) > 0 {
			return hits, err
		}
	}
	return client.queryChunks(ctx, vectors[0], limit, filter)
}

func (client Client) queryChunks(ctx context.Context, vector []float32, limit int, filter map[string]any) ([]Hit, error) {
	body := map[string]any{"query": vector, "limit": limit, "with_payload": true, "filter": filter}
	var response struct {
		Result struct {
			Points []Hit `json:"points"`
		} `json:"result"`
	}
	if err := client.request(ctx, http.MethodPost, client.qdrantURL+collectionPath+"/points/query", body, &response); err != nil {
		return nil, fmt.Errorf("查询 Qdrant，请确认已执行 --index: %w", err)
	}
	return response.Result.Points, nil
}

func (client Client) request(ctx context.Context, method, url string, body, response any) error {
	var reader io.Reader
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			return err
		}
		reader = bytes.NewReader(data)
	}
	req, err := http.NewRequestWithContext(ctx, method, url, reader)
	if err != nil {
		return err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := client.httpClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		detail, _ := io.ReadAll(io.LimitReader(resp.Body, 1024))
		return fmt.Errorf("HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(detail)))
	}
	if response != nil {
		return json.NewDecoder(resp.Body).Decode(response)
	}
	return nil
}

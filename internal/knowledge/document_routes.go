package knowledge

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log"
	"mime"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

func (s *documentStore) register(mux *http.ServeMux, retrieval Client) {
	mux.HandleFunc("GET /api/documents", func(w http.ResponseWriter, r *http.Request) {
		rows, err := s.db.QueryContext(r.Context(), `WITH latest_pdfs AS (`+latestPDFs+`)
			SELECT d.id, COALESCE(v.root_id, d.id), d.title, d.status, d.chunks, COALESCE(v.version, 1), l.id IS NOT NULL AND a.root_id IS NULL, l.id IS NOT NULL, a.root_id IS NOT NULL
			FROM pdf_documents d
			LEFT JOIN pdf_document_versions v ON v.file_id = d.id
			LEFT JOIN latest_pdfs l ON l.id = d.id
			LEFT JOIN pdf_document_archives a ON a.root_id = COALESCE(v.root_id, d.id)
			ORDER BY COALESCE(v.root_id, d.id) DESC, d.id DESC`)
		if err != nil {
			log.Print(err)
			http.Error(w, "无法读取文档列表。", http.StatusServiceUnavailable)
			return
		}
		defer rows.Close()
		docs := []pdfDocument{}
		for rows.Next() {
			var doc pdfDocument
			if err = rows.Scan(&doc.ID, &doc.RootID, &doc.Title, &doc.Status, &doc.Chunks, &doc.Version, &doc.Current, &doc.Latest, &doc.Archived); err != nil {
				break
			}
			docs = append(docs, doc)
		}
		if err != nil || rows.Err() != nil {
			http.Error(w, "无法读取文档列表。", http.StatusServiceUnavailable)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		json.NewEncoder(w).Encode(docs)
	})

	upload := func(w http.ResponseWriter, r *http.Request) {
		var baseID int64
		if id := r.PathValue("id"); id != "" {
			var err error
			baseID, err = strconv.ParseInt(id, 10, 64)
			if err != nil || baseID < 1 {
				http.NotFound(w, r)
				return
			}
		}
		r.Body = http.MaxBytesReader(w, r.Body, maxPDFBytes+(64<<10))
		if err := r.ParseMultipartForm(1 << 20); err != nil {
			http.Error(w, "无法读取上传内容。请选择 20 MB 以内的 PDF。", http.StatusBadRequest)
			return
		}
		defer r.MultipartForm.RemoveAll()
		file, header, err := r.FormFile("pdf")
		if err != nil {
			http.Error(w, "请选择 PDF 文件。", http.StatusBadRequest)
			return
		}
		defer file.Close()
		title := filepath.Base(header.Filename)
		if !strings.EqualFold(filepath.Ext(title), ".pdf") || header.Size > maxPDFBytes || len([]rune(title)) > 255 {
			http.Error(w, "请选择 20 MB 以内的 PDF 文件。", http.StatusBadRequest)
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 175*time.Second)
		defer cancel()
		doc, err := s.upload(ctx, retrieval, title, file, baseID)
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				http.NotFound(w, r)
			} else if errors.Is(err, errArchivedPDF) {
				http.Error(w, err.Error(), http.StatusConflict)
			} else if errors.Is(err, errInvalidPDF) {
				http.Error(w, err.Error(), http.StatusUnprocessableEntity)
			} else {
				log.Printf("PDF 入库失败: %v", err)
				http.Error(w, "PDF 入库失败，请重试。", http.StatusBadGateway)
			}
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		json.NewEncoder(w).Encode(doc)
	}
	mux.HandleFunc("POST /api/documents", upload)
	mux.HandleFunc("POST /api/documents/{id}/versions", upload)

	changeArchive := func(archived bool) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			mediaType, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
			if mediaType != "application/json" {
				http.Error(w, "请提交 JSON 请求。", http.StatusUnsupportedMediaType)
				return
			}
			id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
			if err != nil || id <= 0 {
				http.NotFound(w, r)
				return
			}
			err = s.setArchived(r.Context(), id, archived)
			if errors.Is(err, sql.ErrNoRows) {
				http.NotFound(w, r)
				return
			}
			if err != nil {
				log.Printf("更新 PDF 归档状态失败: %v", err)
				http.Error(w, "无法更新归档状态，请重试。", http.StatusServiceUnavailable)
				return
			}
			w.WriteHeader(http.StatusNoContent)
		}
	}
	mux.HandleFunc("POST /api/documents/{id}/archive", changeArchive(true))
	mux.HandleFunc("POST /api/documents/{id}/restore", changeArchive(false))

	mux.HandleFunc("GET /api/documents/{id}/pdf", func(w http.ResponseWriter, r *http.Request) {
		id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
		if err != nil || id <= 0 {
			http.NotFound(w, r)
			return
		}
		var title string
		err = s.db.QueryRowContext(r.Context(), "SELECT title FROM pdf_documents WHERE id = ? AND status = 'ready'", id).Scan(&title)
		if errors.Is(err, sql.ErrNoRows) {
			http.NotFound(w, r)
			return
		}
		if err != nil {
			log.Print(err)
			http.Error(w, "无法读取 PDF。", http.StatusServiceUnavailable)
			return
		}
		w.Header().Set("Content-Type", "application/pdf")
		w.Header().Set("Content-Disposition", mime.FormatMediaType("inline", map[string]string{"filename": title}))
		w.Header().Set("X-Content-Type-Options", "nosniff")
		http.ServeFile(w, r, s.file(id))
	})
}

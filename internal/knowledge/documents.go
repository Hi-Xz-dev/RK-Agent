package knowledge

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"github.com/go-sql-driver/mysql"
)

const (
	maxPDFBytes  = 20 << 20
	maxPDFPages  = 100
	maxPDFChunks = 240
)

var (
	errInvalidPDF  = errors.New("无法读取 PDF，或文件没有可识别的正文")
	errArchivedPDF = errors.New("该文档已归档，请先恢复再上传新版")
)

type documentStore struct {
	db  *sql.DB
	dir string
}

func openDocuments(ctx context.Context) (*documentStore, error) {
	addr := os.Getenv("RK_MYSQL_ADDR")
	if addr == "" {
		return nil, nil
	}
	cfg := mysql.NewConfig()
	cfg.User, cfg.Passwd = os.Getenv("RK_MYSQL_USER"), os.Getenv("RK_MYSQL_PASSWORD")
	cfg.Net, cfg.Addr, cfg.DBName = "tcp", addr, os.Getenv("RK_MYSQL_DATABASE")
	cfg.Timeout = 5 * time.Second
	db, err := sql.Open("mysql", cfg.FormatDSN())
	if err != nil {
		return nil, err
	}
	dir := os.Getenv("RK_PDF_DIR")
	_, err = db.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS pdf_documents (
		id BIGINT NOT NULL AUTO_INCREMENT PRIMARY KEY,
		title VARCHAR(255) NOT NULL,
		status VARCHAR(16) NOT NULL,
		chunks INT NOT NULL DEFAULT 0
	) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4`)
	if err == nil {
		_, err = db.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS pdf_document_versions (
			file_id BIGINT NOT NULL PRIMARY KEY,
			root_id BIGINT NOT NULL,
			version INT NOT NULL,
			UNIQUE KEY document_version (root_id, version)
		) ENGINE=InnoDB`)
	}
	if err == nil {
		_, err = db.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS pdf_document_archives (
			root_id BIGINT NOT NULL PRIMARY KEY
		) ENGINE=InnoDB`)
	}
	if err == nil && dir == "" {
		err = errors.New("请设置 RK_PDF_DIR")
	}
	if err == nil {
		err = os.MkdirAll(dir, 0700)
	}
	if err != nil {
		db.Close()
		return nil, fmt.Errorf("初始化 PDF 存储: %w", err)
	}
	return &documentStore{db: db, dir: dir}, nil
}

// 每份文档取版本号最高的成功版本。旧数据没有版本记录，视为第 1 版。
const latestPDFs = `SELECT MAX(d.id) AS id, COALESCE(v.root_id, d.id) AS root_id
	FROM pdf_documents d LEFT JOIN pdf_document_versions v ON v.file_id = d.id
	WHERE d.status = 'ready'
	GROUP BY COALESCE(v.root_id, d.id)`

const currentPDFs = `SELECT l.id FROM (` + latestPDFs + `) l
	LEFT JOIN pdf_document_archives a ON a.root_id = l.root_id
	WHERE a.root_id IS NULL`

var ErrDocumentUnavailable = errors.New("所选文档已归档或不可用，请重新选择")

func (s *documentStore) activeVersion(ctx context.Context, fileID int64) (int64, error) {
	var id int64
	err := s.db.QueryRowContext(ctx, `WITH latest_pdfs AS (`+latestPDFs+`)
		SELECT l.id FROM pdf_documents d
		LEFT JOIN pdf_document_versions v ON v.file_id = d.id
		JOIN latest_pdfs l ON l.root_id = COALESCE(v.root_id, d.id)
		LEFT JOIN pdf_document_archives a ON a.root_id = l.root_id
		WHERE d.id = ? AND d.status = 'ready' AND a.root_id IS NULL`, fileID).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, ErrDocumentUnavailable
	}
	return id, err
}

func (s *documentStore) readyIDs(ctx context.Context) ([]int64, error) {
	rows, err := s.db.QueryContext(ctx, currentPDFs)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

type pdfDocument struct {
	ID       int64  `json:"id"`
	RootID   int64  `json:"rootId,omitempty"`
	Title    string `json:"title"`
	Status   string `json:"status"`
	Chunks   int    `json:"chunks"`
	Version  int    `json:"version"`
	Current  bool   `json:"current"`
	Latest   bool   `json:"latest"`
	Archived bool   `json:"archived"`
}

func (s *documentStore) file(id int64) string {
	return filepath.Join(s.dir, strconv.FormatInt(id, 10)+".pdf")
}

func (s *documentStore) upload(ctx context.Context, retrieval Client, title string, source io.Reader, baseID int64) (pdfDocument, error) {
	file, err := os.CreateTemp(s.dir, ".upload-")
	if err != nil {
		return pdfDocument{}, err
	}
	defer os.Remove(file.Name())
	written, copyErr := io.Copy(file, io.LimitReader(source, maxPDFBytes+1))
	closeErr := file.Close()
	if err := errors.Join(copyErr, closeErr); err != nil {
		return pdfDocument{}, err
	}
	if written > maxPDFBytes {
		return pdfDocument{}, errInvalidPDF
	}

	doc, err := s.beginUpload(ctx, title, baseID)
	if err != nil {
		return doc, err
	}
	defer func() {
		if doc.Status == "ready" {
			return
		}
		// 若客户端断开，仍标记失败。查询只读取 ready 文档，部分索引不会被召回。
		statusCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		if _, err := s.db.ExecContext(statusCtx, "UPDATE pdf_documents SET status = 'failed' WHERE id = ? AND status = 'processing'", doc.ID); err != nil {
			log.Printf("记录 PDF 失败状态: %v", err)
		}
	}()
	chunks, err := retrieval.pdfChunks(ctx, file.Name(), doc)
	if err != nil {
		return doc, err
	}
	if err := os.Rename(file.Name(), s.file(doc.ID)); err != nil {
		return doc, err
	}
	// 样例点使用小整数，PDF 为每个文档预留一段独立的点 ID。
	if err := retrieval.indexChunks(ctx, chunks, doc.ID*1000); err != nil {
		return doc, err
	}
	doc.Chunks = len(chunks)
	if _, err := s.db.ExecContext(ctx, "UPDATE pdf_documents SET status = 'ready', chunks = ? WHERE id = ?", doc.Chunks, doc.ID); err != nil {
		return doc, err
	}
	doc.Status = "ready"
	return doc, nil
}

func (s *documentStore) beginUpload(ctx context.Context, title string, baseID int64) (pdfDocument, error) {
	doc := pdfDocument{Title: title, Status: "processing", Version: 1}
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return doc, err
	}
	defer tx.Rollback()

	var rootID int64
	if baseID != 0 {
		rootID, err = lockDocumentRoot(ctx, tx, baseID)
		if err != nil {
			return doc, err
		}
		var archived bool
		if err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM pdf_document_archives WHERE root_id = ?)", rootID).Scan(&archived); err != nil {
			return doc, err
		}
		if archived {
			return doc, errArchivedPDF
		}
		// 同一文档的版本号按提交顺序分配，避免并发上传得到同一个版本号。
		if err := tx.QueryRowContext(ctx, "SELECT COALESCE(MAX(version), 1) + 1 FROM pdf_document_versions WHERE root_id = ?", rootID).Scan(&doc.Version); err != nil {
			return doc, err
		}
	}

	row, err := tx.ExecContext(ctx, "INSERT INTO pdf_documents (title, status) VALUES (?, ?)", title, doc.Status)
	if err != nil {
		return doc, err
	}
	doc.ID, err = row.LastInsertId()
	if err != nil {
		return doc, err
	}
	if rootID != 0 {
		if _, err := tx.ExecContext(ctx, "INSERT INTO pdf_document_versions (file_id, root_id, version) VALUES (?, ?, ?)", doc.ID, rootID, doc.Version); err != nil {
			return doc, err
		}
	}
	return doc, tx.Commit()
}

package web

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"regexp"
	"rk-agent/internal/agent"
	"slices"
)

const memoryTurns = 3

var (
	errMemoryGone      = errors.New("对话记忆已删除或不可用")
	memoryTokenPattern = regexp.MustCompile(`^[a-f0-9]{64}$`)
	memoryTurnPattern  = regexp.MustCompile(`^[a-f0-9]{32}$`)
)

type memoryRequest struct {
	Token     string `json:"token"`
	TurnID    string `json:"turnId"`
	StartedAt int64  `json:"startedAt"`
}

func (r memoryRequest) valid() bool {
	return memoryTokenPattern.MatchString(r.Token) && memoryTurnPattern.MatchString(r.TurnID) && r.StartedAt > 0
}

type conversationMemory struct{ db *sql.DB }

func openMemory(ctx context.Context, db *sql.DB) (*conversationMemory, error) {
	if db == nil {
		return nil, nil
	}
	_, err := db.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS rk_memory_sessions (
		id CHAR(64) CHARACTER SET ascii COLLATE ascii_bin PRIMARY KEY
	) ENGINE=InnoDB`)
	if err != nil {
		return nil, err
	}
	_, err = db.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS rk_memory_turns (
		session_id CHAR(64) CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
		turn_id CHAR(32) CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
		document_id BIGINT NOT NULL,
		started_at BIGINT NOT NULL,
		question TEXT NOT NULL,
		answer TEXT NOT NULL,
		PRIMARY KEY (session_id, turn_id),
		KEY memory_scope_order (session_id, document_id, started_at, turn_id),
		KEY memory_order (session_id, started_at, turn_id),
		FOREIGN KEY (session_id) REFERENCES rk_memory_sessions(id) ON DELETE CASCADE
	) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4`)
	if err != nil {
		return nil, err
	}
	return &conversationMemory{db}, nil
}

func (s *conversationMemory) register(mux *http.ServeMux) {
	mux.HandleFunc("POST /api/memory/session", func(w http.ResponseWriter, r *http.Request) {
		if !readMemoryJSON(w, r, &struct{}{}) {
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		if s == nil {
			http.Error(w, "会话记忆暂不可用。", http.StatusServiceUnavailable)
			return
		}
		var secret [32]byte
		rand.Read(secret[:])
		token := hex.EncodeToString(secret[:])
		if _, err := s.db.ExecContext(r.Context(), "INSERT INTO rk_memory_sessions (id) VALUES (?)", token); err != nil {
			http.Error(w, "会话记忆暂不可用。", http.StatusServiceUnavailable)
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(map[string]string{"token": token})
	})
	mux.HandleFunc("POST /api/memory/delete", func(w http.ResponseWriter, r *http.Request) {
		var input struct {
			Token string `json:"token"`
		}
		if !readMemoryJSON(w, r, &input) {
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		if !memoryTokenPattern.MatchString(input.Token) {
			http.Error(w, "对话编号无效。", http.StatusBadRequest)
			return
		}
		if s == nil {
			http.Error(w, "暂时无法删除服务端记忆。", http.StatusServiceUnavailable)
			return
		}
		if _, err := s.db.ExecContext(r.Context(), "DELETE FROM rk_memory_sessions WHERE id = ?", input.Token); err != nil {
			http.Error(w, "暂时无法删除服务端记忆。", http.StatusServiceUnavailable)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
}

func readMemoryJSON(w http.ResponseWriter, r *http.Request, input any) bool {
	if requestMediaType(r) != "application/json" {
		http.Error(w, "请提交 JSON。", http.StatusUnsupportedMediaType)
		return false
	}
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1024))
	if err := decoder.Decode(input); err != nil || decoder.Decode(new(any)) != io.EOF {
		http.Error(w, "无法读取会话请求。", http.StatusBadRequest)
		return false
	}
	return true
}

func (s *conversationMemory) recent(ctx context.Context, request memoryRequest, document int64) ([]agent.Turn, error) {
	// An outer join distinguishes an empty session from a removed session in
	// one snapshot. The order also excludes future turns when retrying an old turn.
	rows, err := s.db.QueryContext(ctx, `SELECT t.question, t.answer
		FROM rk_memory_sessions AS s LEFT JOIN rk_memory_turns AS t
		ON t.session_id = s.id AND t.document_id = ?
		AND (t.started_at < ? OR (t.started_at = ? AND t.turn_id < ?))
		WHERE s.id = ? ORDER BY t.started_at DESC, t.turn_id DESC LIMIT ?`,
		document, request.StartedAt, request.StartedAt, request.TurnID, request.Token, memoryTurns)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var result []agent.Turn
	found := false
	for rows.Next() {
		found = true
		var question, answer sql.NullString
		if err := rows.Scan(&question, &answer); err != nil {
			return nil, err
		}
		if question.Valid && answer.Valid {
			result = append(result, agent.Turn{Question: question.String, Answer: answer.String})
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if !found {
		return nil, errMemoryGone
	}
	slices.Reverse(result)
	return result, nil
}

func (s *conversationMemory) save(ctx context.Context, request memoryRequest, document int64, turn agent.Turn) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var token string
	err = tx.QueryRowContext(ctx, "SELECT id FROM rk_memory_sessions WHERE id = ? FOR UPDATE", request.Token).Scan(&token)
	if errors.Is(err, sql.ErrNoRows) {
		return errMemoryGone
	}
	if err != nil {
		return err
	}
	// A retry may replace the answer, but may not move an existing turn
	// between document scopes or change its position in the conversation.
	var existingDocument, existingStart int64
	err = tx.QueryRowContext(ctx, `SELECT document_id, started_at FROM rk_memory_turns
		WHERE session_id = ? AND turn_id = ?`, token, request.TurnID).Scan(&existingDocument, &existingStart)
	if err == nil && (existingDocument != document || existingStart != request.StartedAt) {
		return errors.New("重试的对话范围或顺序不一致")
	}
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO rk_memory_turns
		(session_id, turn_id, document_id, started_at, question, answer) VALUES (?, ?, ?, ?, ?, ?)
		ON DUPLICATE KEY UPDATE question = ?, answer = ?`,
		token, request.TurnID, document, request.StartedAt, turn.Question, turn.Answer, turn.Question, turn.Answer)
	if err != nil {
		return err
	}
	var cutoffTime int64
	var cutoffTurn string
	err = tx.QueryRowContext(ctx, `SELECT started_at, turn_id FROM rk_memory_turns
		WHERE session_id = ? ORDER BY started_at DESC, turn_id DESC LIMIT 1 OFFSET 63`, token).Scan(&cutoffTime, &cutoffTurn)
	if err == nil {
		_, err = tx.ExecContext(ctx, `DELETE FROM rk_memory_turns WHERE session_id = ?
			AND (started_at < ? OR (started_at = ? AND turn_id < ?))`, token, cutoffTime, cutoffTime, cutoffTurn)
	}
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	return tx.Commit()
}

package web

import (
	"bytes"
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"rk-agent/internal/agent"
	"rk-agent/internal/citations"
	"rk-agent/internal/ops"
	"rk-agent/internal/papers"
)

var errCheckpointMissing = errors.New("找不到可恢复的筛选结果")
var errCheckpointChanged = errors.New("该轮已有不同的筛选快照")

type screeningCheckpoints struct {
	db     *sql.DB
	export func(context.Context, []papers.Citation) (citations.Artifact, error)
}

type exportCheckpoint struct {
	Rows    []agent.ScreeningRow `json:"rows"`
	Records []papers.Citation    `json:"records"`
}

type recoveredExport struct {
	Citation   citations.Artifact `json:"citation"`
	DurationMS int64              `json:"durationMs"`
	Cached     bool               `json:"cached"`
}

func openScreeningCheckpoints(ctx context.Context, db *sql.DB) (*screeningCheckpoints, error) {
	_, err := db.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS rk_screening_checkpoints (
		session_id CHAR(64) CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
		turn_id CHAR(32) CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
		snapshot JSON NOT NULL,
		artifact JSON,
		export_ms INT,
		PRIMARY KEY (session_id, turn_id),
		FOREIGN KEY (session_id) REFERENCES rk_memory_sessions(id) ON DELETE CASCADE
	) ENGINE=InnoDB`)
	if err != nil {
		return nil, err
	}
	return &screeningCheckpoints{db, citations.GenerateBatch}, nil
}

func (s *screeningCheckpoints) exportScreening(ctx context.Context, key memoryRequest, rows []agent.ScreeningRow, records []papers.Citation) (citations.Artifact, bool, error) {
	snapshot, err := json.Marshal(exportCheckpoint{rows, records})
	if err != nil {
		return citations.Artifact{}, false, err
	}
	started := time.Now()
	_, err = s.db.ExecContext(ctx, `INSERT INTO rk_screening_checkpoints
		(session_id, turn_id, snapshot) VALUES (?, ?, ?)
		ON DUPLICATE KEY UPDATE turn_id = turn_id`, key.Token, key.TurnID, snapshot)
	if err != nil {
		ops.LogStage(ctx, "screen_checkpoint", ops.FailureStatus(err), started)
		file, exportErr := s.export(ctx, records)
		return file, false, exportErr
	}
	ops.LogStage(ctx, "screen_checkpoint", "completed", started)
	recovered, err := s.resume(ctx, key, records)
	if errors.Is(err, errCheckpointChanged) {
		// A full re-run may have different admitted papers. Keep its
		// artifact consistent with its own rows and leave the snapshot intact.
		file, exportErr := s.export(ctx, records)
		return file, false, exportErr
	}
	return recovered.Citation, err != nil, err
}

func (s *screeningCheckpoints) resume(ctx context.Context, key memoryRequest, expected []papers.Citation) (recoveredExport, error) {
	var result recoveredExport
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return result, err
	}
	defer tx.Rollback()
	var snapshot, artifact []byte
	var duration sql.NullInt64
	err = tx.QueryRowContext(ctx, `SELECT snapshot, artifact, export_ms
		FROM rk_screening_checkpoints WHERE session_id = ? AND turn_id = ? FOR UPDATE`,
		key.Token, key.TurnID).Scan(&snapshot, &artifact, &duration)
	if errors.Is(err, sql.ErrNoRows) {
		return result, errCheckpointMissing
	}
	if err != nil {
		return result, err
	}
	var checkpoint exportCheckpoint
	if err := json.Unmarshal(snapshot, &checkpoint); err != nil {
		return result, err
	}
	if expected != nil {
		previous, err := json.Marshal(checkpoint.Records)
		if err != nil {
			return result, err
		}
		current, err := json.Marshal(expected)
		if err != nil {
			return result, err
		}
		if !bytes.Equal(previous, current) {
			return result, errCheckpointChanged
		}
	}
	if len(artifact) != 0 {
		result.DurationMS, result.Cached = duration.Int64, true
		return result, json.Unmarshal(artifact, &result.Citation)
	}
	started := time.Now()
	result.Citation, err = s.export(ctx, checkpoint.Records)
	result.DurationMS = time.Since(started).Milliseconds()
	if err != nil {
		return result, err
	}
	data, err := json.Marshal(result.Citation)
	if err != nil {
		return result, err
	}
	_, err = tx.ExecContext(ctx, `UPDATE rk_screening_checkpoints SET artifact = ?, export_ms = ?
		WHERE session_id = ? AND turn_id = ?`, data, result.DurationMS, key.Token, key.TurnID)
	if err != nil {
		return result, err
	}
	return result, tx.Commit()
}

func (s *screeningCheckpoints) register(mux *http.ServeMux) {
	mux.HandleFunc("POST /api/screening/export", func(w http.ResponseWriter, r *http.Request) {
		id := rand.Text()
		w.Header().Set("X-Request-ID", id)
		w.Header().Set("Cache-Control", "no-store")
		var key memoryRequest
		if !readMemoryJSON(w, r, &key) {
			return
		}
		if !memoryTokenPattern.MatchString(key.Token) || !memoryTurnPattern.MatchString(key.TurnID) {
			http.Error(w, "筛选任务参数无效。", http.StatusBadRequest)
			return
		}
		if s == nil {
			http.Error(w, "筛选恢复暂不可用。", http.StatusServiceUnavailable)
			return
		}
		ctx, cancel := context.WithTimeout(ops.WithRequestID(r.Context(), id), 8*time.Second)
		defer cancel()
		started := time.Now()
		result, err := s.resume(ctx, key, nil)
		switch {
		case errors.Is(err, errCheckpointMissing):
			ops.LogStage(ctx, "screen_export_retry", "no_checkpoint", started)
			http.Error(w, "找不到该会话的筛选结果。", http.StatusNotFound)
		case err != nil:
			ops.LogStage(ctx, "screen_export_retry", ops.FailureStatus(err), started)
			http.Error(w, "暂时无法生成 BibTeX，请稍后重试。", http.StatusServiceUnavailable)
		default:
			status := "finished"
			if result.Cached {
				status = "cached"
			}
			ops.LogStage(ctx, "screen_export_retry", status, started)
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			_ = json.NewEncoder(w).Encode(result)
		}
	})
}

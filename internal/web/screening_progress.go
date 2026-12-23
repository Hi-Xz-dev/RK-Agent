package web

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"rk-agent/internal/agent"
)

func initScreeningProgress(ctx context.Context, db *sql.DB) error {
	_, err := db.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS rk_screening_progress (
		session_id CHAR(64) CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
		turn_id CHAR(32) CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
		question TEXT NOT NULL,
		candidates JSON NOT NULL,
		decisions JSON NOT NULL,
		PRIMARY KEY (session_id, turn_id),
		FOREIGN KEY (session_id) REFERENCES rk_memory_sessions(id) ON DELETE CASCADE
	) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4`)
	return err
}

type screeningProgress struct {
	db       *sql.DB
	key      memoryRequest
	question string
}

func (s screeningProgress) Load(ctx context.Context) ([]agent.ScreeningCandidate, map[string]agent.ScreeningRow, error) {
	ctx, stop := context.WithTimeout(ctx, 2*time.Second)
	defer stop()
	var question string
	var papers, decisions []byte
	err := s.db.QueryRowContext(ctx, `SELECT question, candidates, decisions
		FROM rk_screening_progress WHERE session_id = ? AND turn_id = ?`, s.key.Token, s.key.TurnID).Scan(&question, &papers, &decisions)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil, nil
	}
	if err != nil {
		return nil, nil, err
	}
	if question != s.question {
		return nil, nil, errCheckpointChanged
	}
	var candidates []agent.ScreeningCandidate
	var rows map[string]agent.ScreeningRow
	if err := json.Unmarshal(papers, &candidates); err != nil {
		return nil, nil, err
	}
	if err := json.Unmarshal(decisions, &rows); err != nil {
		return nil, nil, err
	}
	return candidates, rows, nil
}

func (s screeningProgress) SaveCandidates(ctx context.Context, candidates []agent.ScreeningCandidate) ([]agent.ScreeningCandidate, error) {
	ctx, stop := context.WithTimeout(ctx, 2*time.Second)
	defer stop()
	data, err := json.Marshal(candidates)
	if err != nil {
		return nil, err
	}
	_, err = s.db.ExecContext(ctx, `INSERT INTO rk_screening_progress
		(session_id, turn_id, question, candidates, decisions) VALUES (?, ?, ?, ?, JSON_OBJECT())
		ON DUPLICATE KEY UPDATE turn_id = turn_id`, s.key.Token, s.key.TurnID, s.question, string(data))
	if err != nil {
		return nil, err
	}
	saved, _, err := s.Load(ctx)
	if len(saved) == 0 && err == nil {
		err = errCheckpointMissing
	}
	return saved, err
}

func (s screeningProgress) SaveRow(ctx context.Context, row agent.ScreeningRow) (agent.ScreeningRow, error) {
	ctx, stop := context.WithTimeout(ctx, 2*time.Second)
	defer stop()
	data, err := json.Marshal(row)
	if err != nil {
		return row, err
	}
	key, err := json.Marshal(row.DOI)
	if err != nil {
		return row, err
	}
	path := "$." + string(key)
	_, err = s.db.ExecContext(ctx, `UPDATE rk_screening_progress
		SET decisions = JSON_INSERT(decisions, ?, CAST(? AS JSON))
		WHERE session_id = ? AND turn_id = ? AND BINARY question = BINARY ?`,
		path, string(data), s.key.Token, s.key.TurnID, s.question)
	if err != nil {
		return row, err
	}
	var saved []byte
	err = s.db.QueryRowContext(ctx, `SELECT JSON_EXTRACT(decisions, ?) FROM rk_screening_progress
		WHERE session_id = ? AND turn_id = ? AND BINARY question = BINARY ?`,
		path, s.key.Token, s.key.TurnID, s.question).Scan(&saved)
	if err != nil {
		return row, err
	}
	err = json.Unmarshal(saved, &row)
	return row, err
}

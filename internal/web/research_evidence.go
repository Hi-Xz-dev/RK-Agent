package web

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"rk-agent/internal/agent"
)

// Keep the original table name so previously saved dual-paper evidence remains readable.
func initResearchEvidence(ctx context.Context, db *sql.DB) error {
	_, err := db.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS rk_literature_evidence (
		session_id CHAR(64) CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
		turn_id CHAR(32) CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
		stage VARCHAR(16) CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
		binding BINARY(32) NOT NULL,
		evidence JSON NOT NULL,
		PRIMARY KEY (session_id, turn_id, stage, binding),
		FOREIGN KEY (session_id) REFERENCES rk_memory_sessions(id) ON DELETE CASCADE
	) ENGINE=InnoDB`)
	return err
}

type researchEvidence struct {
	db  *sql.DB
	key memoryRequest
}

func (s researchEvidence) Load(ctx context.Context, stage, binding string) (agent.Answer, bool, error) {
	ctx, stop := context.WithTimeout(ctx, 2*time.Second)
	defer stop()
	digest := sha256.Sum256([]byte(binding))
	var data []byte
	err := s.db.QueryRowContext(ctx, `SELECT evidence FROM rk_literature_evidence
		WHERE session_id = ? AND turn_id = ? AND stage = ? AND binding = ?`,
		s.key.Token, s.key.TurnID, stage, digest[:]).Scan(&data)
	var answer agent.Answer
	if errors.Is(err, sql.ErrNoRows) {
		return answer, false, nil
	}
	if err != nil {
		return answer, false, err
	}
	if err := json.Unmarshal(data, &answer); err != nil {
		return answer, false, err
	}
	return answer, true, nil
}

func (s researchEvidence) Save(ctx context.Context, stage, binding string, answer agent.Answer) (agent.Answer, error) {
	ctx, stop := context.WithTimeout(ctx, 2*time.Second)
	defer stop()
	data, err := json.Marshal(answer)
	if err != nil {
		return answer, err
	}
	digest := sha256.Sum256([]byte(binding))
	_, err = s.db.ExecContext(ctx, `INSERT INTO rk_literature_evidence
		(session_id, turn_id, stage, binding, evidence) VALUES (?, ?, ?, ?, ?)
		ON DUPLICATE KEY UPDATE turn_id = turn_id`,
		s.key.Token, s.key.TurnID, stage, digest[:], string(data))
	if err != nil {
		return answer, err
	}
	saved, found, err := s.Load(ctx, stage, binding)
	if !found && err == nil {
		err = errCheckpointMissing
	}
	return saved, err
}

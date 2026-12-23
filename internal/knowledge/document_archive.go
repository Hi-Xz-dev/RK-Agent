package knowledge

import (
	"context"
	"database/sql"
)

// Use the same root row lock for version creation and changes to archive state.
func lockDocumentRoot(ctx context.Context, tx *sql.Tx, fileID int64) (int64, error) {
	var rootID int64
	err := tx.QueryRowContext(ctx, `SELECT COALESCE(v.root_id, d.id)
		FROM pdf_documents d LEFT JOIN pdf_document_versions v ON v.file_id = d.id
		WHERE d.id = ? AND d.status = 'ready'`, fileID).Scan(&rootID)
	if err != nil {
		return 0, err
	}
	err = tx.QueryRowContext(ctx, "SELECT id FROM pdf_documents WHERE id = ? FOR UPDATE", rootID).Scan(&rootID)
	return rootID, err
}

func (s *documentStore) setArchived(ctx context.Context, fileID int64, archived bool) error {
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return err
	}
	defer tx.Rollback()
	rootID, err := lockDocumentRoot(ctx, tx, fileID)
	if err != nil {
		return err
	}
	if archived {
		_, err = tx.ExecContext(ctx, "INSERT INTO pdf_document_archives (root_id) VALUES (?) ON DUPLICATE KEY UPDATE root_id = ?", rootID, rootID)
	} else {
		_, err = tx.ExecContext(ctx, "DELETE FROM pdf_document_archives WHERE root_id = ?", rootID)
	}
	if err != nil {
		return err
	}
	return tx.Commit()
}

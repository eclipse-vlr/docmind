package postgres

import (
	"context"
	"docmind/internal/documents"
	"docmind/internal/identity"
	"docmind/internal/rag"
)

// Serialize with document deletion without holding locks during model calls.
func (s *Store) SaveAnswer(ctx context.Context, question string, ids []string, answer rag.Answer) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer rollback(tx)
	tag, err := tx.Exec(ctx, `SELECT id FROM documents WHERE id=ANY($1::text[]::uuid[]) AND account=$2 ORDER BY id FOR KEY SHARE`, ids, identity.Account(ctx))
	if err != nil {
		return err
	}
	if tag.RowsAffected() != int64(len(ids)) {
		return documents.ErrNotFound
	}
	_, err = tx.Exec(ctx, `INSERT INTO question_history(question,document_ids,result,account) VALUES ($1,$2::text[]::uuid[],$3,$4)`, question, ids, answer, identity.Account(ctx))
	if err != nil {
		return err
	}
	return commit(ctx, tx)
}

func (s *Store) History(ctx context.Context, before int64) ([]rag.HistoryEntry, error) {
	rows, err := s.pool.Query(ctx, `SELECT id,created_at,question,result,
 (SELECT jsonb_object_agg(d.id::text,d.original_name) FROM documents d WHERE d.account=h.account AND d.id=ANY(h.document_ids))
 FROM question_history h WHERE id < $1 AND account=$2 ORDER BY id DESC LIMIT 20`, before, identity.Account(ctx))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	entries := make([]rag.HistoryEntry, 0)
	for rows.Next() {
		var e rag.HistoryEntry
		if err := rows.Scan(&e.ID, &e.CreatedAt, &e.Question, &e.Result, &e.Documents); err != nil {
			return nil, err
		}
		entries = append(entries, e)
	}
	return entries, rows.Err()
}

func (s *Store) DeleteAnswer(ctx context.Context, id int64) error {
	_, err := s.pool.Exec(ctx, "DELETE FROM question_history WHERE id=$1 AND account=$2", id, identity.Account(ctx))
	return err
}

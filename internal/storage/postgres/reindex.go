package postgres

import (
	"context"
	"docmind/internal/identity"
	"errors"

	"docmind/internal/documents"
	"github.com/jackc/pgx/v5"
)

// RequeueDocument invalidates the old lease even when its attempt number will
// be reused. Repeating it while already queued is a no-op. Existing fragments
// remain inaccessible to search until atomically replaced by the worker.
func (s *Store) RequeueDocument(ctx context.Context, id string) error {
	return s.requeue(ctx, id, false)
}

// RetryFailed keeps matching checkpoints so a retry does not pay for them again.
func (s *Store) RetryFailed(ctx context.Context, id string) error {
	return s.requeue(ctx, id, true)
}

func (s *Store) requeue(ctx context.Context, id string, retry bool) error {
	if !documents.ValidID(id) {
		return documents.ErrInvalid
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer rollback(tx)
	var status string
	err = tx.QueryRow(ctx, "SELECT status FROM documents WHERE id=$1 AND account=$2 FOR UPDATE", id, identity.Account(ctx)).Scan(&status)
	if errors.Is(err, pgx.ErrNoRows) {
		return documents.ErrNotFound
	}
	if err != nil {
		return err
	}
	if retry && status != "failed" {
		return documents.ErrNotFailed
	}
	if status == "queued" {
		return nil
	}
	if retry {
		tag, err := tx.Exec(ctx, `UPDATE ingestion_jobs SET status='queued',attempts=0,generation=generation+1,lease_until=NULL,next_run_at=clock_timestamp(),error_message='',updated_at=clock_timestamp() WHERE document_id=$1 AND status='failed'`, id)
		if err != nil {
			return err
		}
		if tag.RowsAffected() != 1 {
			return documents.ErrNotFailed
		}
	} else {
		if _, err := tx.Exec(ctx, `UPDATE ingestion_jobs SET status='queued',attempts=0,generation=generation+1,index_generation=index_generation+1,
		lease_until=NULL,next_run_at=clock_timestamp(),error_message='',updated_at=clock_timestamp() WHERE document_id=$1`, id); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `DELETE FROM embedding_checkpoints WHERE job_id IN (SELECT id FROM ingestion_jobs WHERE document_id=$1)`, id); err != nil {
			return err
		}
	}
	if _, err := tx.Exec(ctx, "UPDATE documents SET status='queued',chunks_done=0,chunks_total=0,embedding_model='',error_message='',updated_at=clock_timestamp() WHERE id=$1", id); err != nil {
		return err
	}
	return commit(ctx, tx)
}

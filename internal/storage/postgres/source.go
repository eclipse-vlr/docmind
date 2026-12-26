package postgres

import (
	"context"
	"docmind/internal/identity"

	"docmind/internal/documents"
	"docmind/internal/rag"
)

// Read the target and surrounding chunks from one snapshot. Reindexing must
// never redirect an old citation to a different chunk at the same ordinal.
func (s *Store) SourceText(ctx context.Context, doc, chunk string) ([]rag.Source, error) {
	rows, err := s.pool.Query(ctx, `SELECT c.id::text,c.page_number,c.content
 FROM documents d JOIN document_chunks c ON c.document_id=d.id
 WHERE d.id=$1 AND d.account=$3 AND d.status='ready' AND EXISTS (
 SELECT 1 FROM document_chunks target WHERE target.document_id=d.id AND target.id=$2)
 ORDER BY c.ordinal`, doc, chunk, identity.Account(ctx))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var result []rag.Source
	for rows.Next() {
		item := rag.Source{DocumentID: doc}
		if err := rows.Scan(&item.ChunkID, &item.Page, &item.Snippet); err != nil {
			return nil, err
		}
		result = append(result, item)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(result) == 0 {
		return nil, documents.ErrNotFound
	}
	return result, nil
}

package postgres

import (
	"context"

	"docmind/internal/documents"
	"docmind/internal/identity"
	"docmind/internal/llm"
	"docmind/internal/rag"
	"github.com/jackc/pgx/v5"
)

type documentQuerier interface {
	Query(context.Context, string, ...any) (pgx.Rows, error)
}

func checkDocuments(ctx context.Context, q documentQuerier, ids []string, model string) error {
	rows, err := q.Query(ctx, "SELECT id::text,status,embedding_model FROM documents WHERE id=ANY($1::uuid[]) AND account=$2", ids, identity.Account(ctx))
	if err != nil {
		return err
	}
	defer rows.Close()
	found := 0
	var stateError error
	for rows.Next() {
		var id, status, indexedModel string
		if err := rows.Scan(&id, &status, &indexedModel); err != nil {
			return err
		}
		found++
		if status != "ready" {
			stateError = rag.ErrNotReady
		} else if indexedModel != model && stateError == nil {
			stateError = rag.ErrModelMismatch
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if found != len(ids) {
		return documents.ErrNotFound
	}
	return stateError
}

func (s *Store) CheckDocuments(ctx context.Context, ids []string, model string) error {
	return checkDocuments(ctx, s.pool, ids, model)
}

func (s *Store) SearchChunks(ctx context.Context, ids []string, model string, vector []float32, topK int, lexical string) ([]rag.Match, error) {
	if len(ids) < 1 || len(ids) > rag.MaxDocuments || topK < 1 || topK > rag.MaxTopK || llm.ValidateVector(vector) != nil {
		return nil, rag.ErrInvalid
	}
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return nil, err
	}
	defer rollback(tx)
	if err := checkDocuments(ctx, tx, ids, model); err != nil {
		return nil, err
	}
	const candidates = `SELECT c.document_id::text AS doc,c.id::text AS chunk,c.page_number,c.content,c.ordinal,
		(c.embedding OPERATOR(public.<=>) $2::text::public.vector)::float8 AS distance
		FROM document_chunks c JOIN documents d ON d.id=c.document_id
		WHERE c.document_id=ANY($1::uuid[]) AND d.status='ready' AND d.account=$5 AND d.embedding_model=$3 AND c.embedding IS NOT NULL`
	args := []any{ids, vectorString(vector), model, topK, identity.Account(ctx)}
	query := `SELECT doc,chunk,page_number,content,distance FROM (` + candidates + `) pool ORDER BY distance,doc,ordinal LIMIT $4`
	if lexical != "" {
		// Rerank the union with reciprocal rank fusion. Keep cosine distance in
		// the response for diagnostics. Never expand the authorized document set.
		args = append(args, lexical)
		query = `WITH pool AS MATERIALIZED (` + candidates + `),
 terms AS (SELECT tsvector_to_array(to_tsvector('russian', $6::text)) AS words),
 semantic AS (SELECT chunk,row_number() OVER (ORDER BY distance,doc,ordinal) AS pos
 FROM pool ORDER BY distance,doc,ordinal LIMIT 40),
 -- Count unique matching lexemes. Repeated headings must not multiply a term's weight.
 scores AS (SELECT chunk,doc,ordinal,distance,
   (SELECT count(*) FROM unnest(tsvector_to_array(to_tsvector('russian', content))) AS word
    WHERE word=ANY(terms.words)) AS score
 FROM pool CROSS JOIN terms),
 keywords AS (SELECT chunk,row_number() OVER (ORDER BY score DESC,distance,doc,ordinal) AS pos
 FROM scores WHERE score>0 ORDER BY score DESC,distance,doc,ordinal LIMIT 40),
 ranks AS (SELECT chunk,sum(1.0/(60+pos)) AS relevance FROM
 (SELECT * FROM semantic UNION ALL SELECT * FROM keywords) hits GROUP BY chunk)
 SELECT doc,chunk,page_number,content,distance FROM ranks JOIN pool USING(chunk)
 ORDER BY relevance DESC,distance,doc,ordinal LIMIT $4`
	}
	rows, err := tx.Query(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	matches := make([]rag.Match, 0)
	for rows.Next() {
		var m rag.Match
		if err := rows.Scan(&m.DocumentID, &m.ChunkID, &m.Page, &m.Snippet, &m.Distance); err != nil {
			return nil, err
		}
		matches = append(matches, m)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	rows.Close()
	if err := commit(ctx, tx); err != nil {
		return nil, err
	}
	return matches, nil
}

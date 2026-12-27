package postgres

import (
	"context"
	"errors"

	"docmind/internal/identity"

	"github.com/jackc/pgx/v5"
)

func (s *Store) ManagedDigest(ctx context.Context, name string) ([32]byte, bool, error) {
	var raw []byte
	err := s.pool.QueryRow(ctx, "SELECT digest FROM managed_accounts WHERE name=$1", name).Scan(&raw)
	if errors.Is(err, pgx.ErrNoRows) || err == nil && len(raw) == 0 {
		return [32]byte{}, false, nil
	}
	if err != nil {
		return [32]byte{}, false, err
	}
	if len(raw) != 32 {
		return [32]byte{}, false, errors.New("invalid account digest")
	}
	return [32]byte(raw), true, nil
}

func (s *Store) ManagedUsers(ctx context.Context) ([]identity.User, error) {
	if identity.Account(ctx) != identity.Owner {
		return nil, errors.New("owner required")
	}
	rows, err := s.pool.Query(ctx, "SELECT name,digest IS NOT NULL FROM managed_accounts ORDER BY name")
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[identity.User])
}

func (s *Store) ChangeUser(ctx context.Context, name string, digest []byte, create bool) (bool, error) {
	if identity.Account(ctx) != identity.Owner || !identity.ValidName(name) || name == identity.Owner || (len(digest) != 32 && (create || digest != nil)) {
		return false, errors.New("invalid account change")
	}
	query := "UPDATE managed_accounts SET digest=$2 WHERE name=$1"
	if create {
		// A previous environment-managed library must never be reassigned by creating a new login.
		query = `INSERT INTO managed_accounts(name,digest)
 SELECT $1::text,$2 WHERE NOT EXISTS (SELECT FROM documents WHERE account=$1)
 AND NOT EXISTS (SELECT FROM question_history WHERE account=$1)
 AND NOT EXISTS (SELECT FROM ai_usage_calls WHERE account=$1)
 ON CONFLICT DO NOTHING`
	}
	result, err := s.pool.Exec(ctx, query, name, digest)
	return result.RowsAffected() == 1, err
}

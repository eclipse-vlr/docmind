package postgres

import (
	"context"
	"errors"
)

// Once enabled, losing the credentials configuration must not reopen the library.
func (s *Store) CheckAccountMode(ctx context.Context, enabled bool) error {
	var required bool
	err := s.pool.QueryRow(ctx, `UPDATE account_settings SET required=required OR $1 RETURNING required`, enabled).Scan(&required)
	if err != nil {
		return err
	}
	if required && !enabled {
		return errors.New("this database requires DOCMIND_ACCOUNTS")
	}
	return nil
}

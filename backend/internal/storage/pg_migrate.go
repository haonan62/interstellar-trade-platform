package storage

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"interstellar-trade-platform/backend/internal/domain"
)

// VerifyStateIntegrity checks invariants that must hold before a state file is
// trusted as the source of a migration:
//   - every colony's ledger is a valid hash chain with contiguous sequence numbers;
//   - every colony's own books balance, and so does the total supply.
func VerifyStateIntegrity(st *domain.AppState) error {
	r := stateIntegrity(st)
	if err := r.Err(); err != nil {
		return err
	}
	for _, id := range sortedKeys(st.Colonies) {
		for _, a := range st.Colonies[id].Accounts {
			if a.Balance < 0 {
				return fmt.Errorf("colony %s: negative balance for %s", id, a.UserID)
			}
		}
		for userID, assets := range st.Colonies[id].Stock {
			for key, quantity := range assets {
				if quantity < 0 {
					return fmt.Errorf("colony %s: negative stock of %s for %s", id, key, userID)
				}
			}
		}
	}
	return nil
}

// ImportState loads a complete state (typically from state.json) into an EMPTY
// PostgreSQL database in a single transaction after verifying its integrity.
// It refuses to run against a database that already has data, so running it
// twice is safe.
func (s *Store) ImportState(ctx context.Context, st *domain.AppState) error {
	if s.pg == nil {
		return errors.New("ImportState requires the PostgreSQL store")
	}
	if err := VerifyStateIntegrity(st); err != nil {
		return fmt.Errorf("refusing to migrate: %w", err)
	}
	tx, err := s.pg.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelSerializable})
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	var n int
	if err := tx.QueryRowContext(ctx, `SELECT (SELECT count(*) FROM users) + (SELECT count(*) FROM colonies)`).Scan(&n); err != nil {
		return err
	}
	if n != 0 {
		return errors.New("target database is not empty; refusing to import")
	}
	if err := s.pg.persist(ctx, tx, st, newOrig(), Scope{}); err != nil {
		return mapPGError(err)
	}
	return tx.Commit()
}

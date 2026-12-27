package storage

import (
	"context"
	"database/sql"
	"encoding/json"
	"time"

	"interstellar-trade-platform/backend/internal/domain"
)

// integrityTimeout bounds a full verification; it reads every ledger entry.
const integrityTimeout = 10 * time.Minute

// CheckIntegrity re-verifies every ledger and the money supply against one
// consistent snapshot. Problems are in the report; the error means the check
// itself could not run. It does not block writers.
func (s *Store) CheckIntegrity(ctx context.Context) (domain.IntegrityReport, error) {
	if s.pg != nil {
		return s.pg.checkIntegrity(ctx)
	}
	// A published state is never modified (updates swap in a copy), so the lock
	// is only needed to read the pointer.
	s.mu.RLock()
	st := s.state
	s.mu.RUnlock()
	return stateIntegrity(st), nil
}

func stateIntegrity(st *domain.AppState) domain.IntegrityReport {
	r := domain.IntegrityReport{CheckedAt: domain.NowUTC(), Colonies: []domain.ColonyIntegrity{}, Money: &domain.MoneyIntegrity{}}
	for _, id := range sortedKeys(st.Colonies) {
		c := st.Colonies[id]
		v := domain.NewLedgerVerifier(id)
		for _, e := range c.Ledger {
			if !v.Add(e) {
				break
			}
		}
		r.Colonies = append(r.Colonies, v.Finish(c))
		r.Money.Minted += c.MintedTotal
		for _, a := range c.Accounts {
			r.Money.Balances += a.Balance
		}
	}
	for _, t := range st.Trades {
		if domain.IsEscrowed(t.Status) {
			r.Money.Escrow += t.Price
		}
	}
	r.Money.Check()
	r.Finish()
	return r
}

func (p *pgStore) checkIntegrity(ctx context.Context) (domain.IntegrityReport, error) {
	r := domain.IntegrityReport{CheckedAt: domain.NowUTC(), Colonies: []domain.ColonyIntegrity{}, Money: &domain.MoneyIntegrity{}}
	ctx, cancel := context.WithTimeout(ctx, integrityTimeout)
	defer cancel()
	tx, err := p.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	if err != nil {
		return r, err
	}
	defer func() { _ = tx.Rollback() }()

	docs, err := p.strings(ctx, tx, `SELECT doc::text FROM colonies ORDER BY id`)
	if err != nil {
		return r, err
	}
	for _, doc := range docs {
		var c domain.Colony
		if err := json.Unmarshal([]byte(doc), &c); err != nil {
			return r, err
		}
		v, err := verifyPGLedger(ctx, tx, c.ID)
		if err != nil {
			return r, err
		}
		r.Colonies = append(r.Colonies, v.Finish(&c))
		r.Money.Minted += c.MintedTotal
	}
	err = tx.QueryRowContext(ctx, `SELECT (SELECT COALESCE(sum(balance), 0)::bigint FROM accounts),
		(SELECT COALESCE(sum((doc->>'price')::bigint), 0)::bigint FROM trades WHERE doc->>'status' IN ($1, $2))`,
		domain.StatusAcceptancePendingExport, domain.StatusRefundPendingExport).Scan(&r.Money.Balances, &r.Money.Escrow)
	if err != nil {
		return r, err
	}
	r.Money.Check()
	r.Finish()
	return r, nil
}

func verifyPGLedger(ctx context.Context, tx *sql.Tx, colonyID string) (*domain.LedgerVerifier, error) {
	v := domain.NewLedgerVerifier(colonyID)
	rows, err := tx.QueryContext(ctx, `SELECT doc::text FROM ledger_entries WHERE colony_id = $1 ORDER BY seq`, colonyID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var doc string
		if err := rows.Scan(&doc); err != nil {
			return nil, err
		}
		var e domain.LedgerEntry
		if err := json.Unmarshal([]byte(doc), &e); err != nil {
			return nil, err
		}
		if !v.Add(&e) {
			return v, nil
		}
	}
	return v, rows.Err()
}

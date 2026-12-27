package storage

import (
	"context"
	"database/sql"
	"encoding/json"
	"strings"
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
	escrow := map[string]int64{}
	for _, t := range st.Trades {
		if domain.IsEscrowed(t.Status) {
			r.Money.Escrow += t.Price
		}
		if domain.InBuyerEscrow(t.Status) {
			escrow[t.BuyerColonyID] += t.Price
		}
	}
	for _, id := range sortedKeys(st.Colonies) {
		c := st.Colonies[id]
		v := domain.NewLedgerVerifier(id)
		for _, e := range c.Ledger {
			if !v.Add(e) {
				break
			}
		}
		balances := int64(0)
		for _, a := range c.Accounts {
			balances += a.Balance
		}
		ci := v.Finish(c)
		ci.Books = domain.CheckBooks(c, balances, escrow[id])
		r.Colonies = append(r.Colonies, ci)
		r.Money.Minted += c.MintedTotal
		r.Money.Balances += balances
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

	balances, err := p.sums(ctx, tx, `SELECT colony_id, sum(balance)::bigint FROM accounts GROUP BY colony_id`)
	if err != nil {
		return r, err
	}
	byStatus, err := p.sums(ctx, tx, `SELECT status || ' ' || buyer_colony_id, sum((doc->>'price')::bigint)::bigint FROM trades WHERE status IN ($1, $2, $3) GROUP BY status, buyer_colony_id`,
		domain.StatusAcceptancePendingExport, domain.StatusRefundPendingExport, domain.StatusSettlementPendingExport)
	if err != nil {
		return r, err
	}
	escrow := map[string]int64{}
	for k, v := range byStatus {
		status, colonyID, _ := strings.Cut(k, " ")
		if domain.IsEscrowed(status) {
			r.Money.Escrow += v
		}
		if domain.InBuyerEscrow(status) {
			escrow[colonyID] += v
		}
	}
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
		ci := v.Finish(&c)
		ci.Books = domain.CheckBooks(&c, balances[c.ID], escrow[c.ID])
		r.Colonies = append(r.Colonies, ci)
		r.Money.Minted += c.MintedTotal
	}
	for _, v := range balances {
		r.Money.Balances += v
	}
	r.Money.Check()
	r.Finish()
	return r, nil
}

// sums runs a query returning (key, bigint) rows.
func (p *pgStore) sums(ctx context.Context, tx *sql.Tx, q string, args ...any) (map[string]int64, error) {
	rows, err := tx.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := map[string]int64{}
	for rows.Next() {
		var k string
		var v int64
		if err := rows.Scan(&k, &v); err != nil {
			return nil, err
		}
		out[k] = v
	}
	return out, rows.Err()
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

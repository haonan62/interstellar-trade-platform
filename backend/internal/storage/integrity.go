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
	escrow := map[string]int64{}
	goods := map[string]map[string]domain.TradedGoods{}
	for id := range st.Colonies {
		goods[id] = map[string]domain.TradedGoods{}
	}
	for _, t := range st.Trades {
		if sums := goods[t.ColonyID]; sums != nil {
			t.CountGoods(sums)
		}
		if !t.InEscrow() {
			continue
		}
		escrow[t.ColonyID] += t.Price
		if o := st.Trade(t.SellerColonyID, t.ID); o == nil || o.Status != domain.StatusCredited {
			r.Money.Escrow += t.Price
		}
	}
	hosted := func(id string) bool { return st.Colonies[id] != nil }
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
		ci.Stock = domain.CheckStock(c, c.StockHeld(), goods[id])
		r.Colonies = append(r.Colonies, ci)
		r.Money.AddColony(c, hosted)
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
	escrow, err := p.sums(ctx, tx, `SELECT colony_id, sum((doc->>'price')::bigint)::bigint FROM trade_records
		WHERE status = $1 AND colony_id = buyer_colony_id GROUP BY colony_id`, domain.StatusAccepted)
	if err != nil {
		return r, err
	}
	credited, err := p.sums(ctx, tx, `SELECT b.colony_id, sum((b.doc->>'price')::bigint)::bigint FROM trade_records b
		JOIN trade_records s ON s.id = b.id AND s.colony_id = b.seller_colony_id AND s.status = $2
		WHERE b.status = $1 AND b.colony_id = b.buyer_colony_id GROUP BY b.colony_id`, domain.StatusAccepted, domain.StatusCredited)
	if err != nil {
		return r, err
	}
	for id, v := range escrow {
		r.Money.Escrow += v - credited[id]
	}
	ids, err := p.strings(ctx, tx, `SELECT id FROM colonies`)
	if err != nil {
		return r, err
	}
	colonies := idSet{}
	colonies.add(ids...)
	hosted := func(id string) bool { return colonies[id] }
	held, err := p.stockHeld(ctx, tx)
	if err != nil {
		return r, err
	}
	goods, err := p.tradedGoods(ctx, tx)
	if err != nil {
		return r, err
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
		ensureColonyMaps(&c)
		if err := p.loadAssetTypes(ctx, tx, map[string]*domain.Colony{c.ID: &c}, ""); err != nil {
			return r, err
		}
		v, err := verifyPGLedger(ctx, tx, c.ID)
		if err != nil {
			return r, err
		}
		ci := v.Finish(&c)
		ci.Books = domain.CheckBooks(&c, balances[c.ID], escrow[c.ID])
		ci.Stock = domain.CheckStock(&c, held[c.ID], goods[c.ID])
		r.Colonies = append(r.Colonies, ci)
		r.Money.AddColony(&c, hosted)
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

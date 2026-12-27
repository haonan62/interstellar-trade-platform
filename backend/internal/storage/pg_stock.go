package storage

import (
	"context"
	"database/sql"
	"fmt"

	"interstellar-trade-platform/backend/internal/domain"
)

type stockRow struct {
	colonyID, userID, key string
	quantity              int64
}

func (p *pgStore) stockRows(ctx context.Context, tx *sql.Tx, where string, args ...any) ([]stockRow, error) {
	rows, err := tx.QueryContext(ctx, `SELECT colony_id, user_id, origin_colony_id, code, quantity FROM stock `+where, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []stockRow
	for rows.Next() {
		var r stockRow
		var a domain.Asset
		if err := rows.Scan(&r.colonyID, &r.userID, &a.OriginColonyID, &a.Code, &r.quantity); err != nil {
			return nil, err
		}
		r.key = a.Key()
		out = append(out, r)
	}
	return out, rows.Err()
}

// listStock reads the holdings the actor may see (Scope.StockLimit), and the
// asset types of those colonies.
func (p *pgStore) listStock(ctx context.Context, tx *sql.Tx, st *domain.AppState, actor *domain.User, limit int) ([]stockRow, error) {
	own := onlyColony(actor)
	visible := keep(st.Colonies, func(c *domain.Colony) bool { return own == "" || c.ID == own })
	if err := p.loadAssetTypes(ctx, tx, visible, ""); err != nil {
		return nil, err
	}
	return p.stockRows(ctx, tx, `WHERE quantity > 0 AND colony_id = ANY($1) ORDER BY colony_id, user_id, origin_colony_id, code LIMIT $2`, sortedKeys(visible), limit)
}

// loadAssetTypes fills Colony.Assets of the loaded colonies.
func (p *pgStore) loadAssetTypes(ctx context.Context, tx *sql.Tx, colonies map[string]*domain.Colony, lockSuffix string) error {
	rows, err := tx.QueryContext(ctx, `SELECT colony_id, origin_colony_id, code, name, unit, added, removed, received, sent, locked, colony_held, created_at FROM asset_types
		WHERE colony_id = ANY($1) ORDER BY colony_id, origin_colony_id, code`+lockSuffix, sortedKeys(colonies))
	if err != nil {
		return err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var id string
		var t domain.AssetType
		if err := rows.Scan(&id, &t.OriginColonyID, &t.Code, &t.Name, &t.Unit, &t.Added, &t.Removed, &t.Received, &t.Sent, &t.Locked, &t.ColonyHeld, &t.CreatedAt); err != nil {
			return err
		}
		colonies[id].Assets[t.Key()] = &t
	}
	return rows.Err()
}

// loadStock loads the asset types of the loaded colonies and what the loaded
// users hold there.
func (p *pgStore) loadStock(ctx context.Context, tx *sql.Tx, st *domain.AppState, o *pgOrig, users []string, lockSuffix string) error {
	if err := p.loadAssetTypes(ctx, tx, st.Colonies, lockSuffix); err != nil {
		return err
	}
	for id, c := range st.Colonies {
		for key, t := range c.Assets {
			o.assets[[2]string{id, key}] = *t
		}
	}
	rows, err := p.stockRows(ctx, tx, `WHERE colony_id = ANY($1) AND user_id = ANY($2) ORDER BY colony_id, user_id, origin_colony_id, code`+lockSuffix, sortedKeys(st.Colonies), users)
	if err != nil {
		return err
	}
	for _, r := range rows {
		st.Colonies[r.colonyID].SetStock(r.userID, r.key, r.quantity)
		o.stock[[3]string{r.colonyID, r.userID, r.key}] = r.quantity
	}
	return nil
}

func persistStock(ex func(string, ...any) error, c *domain.Colony, o *pgOrig) error {
	for _, key := range sortedKeys(c.Assets) {
		t := c.Assets[key]
		if prev, ok := o.assets[[2]string{c.ID, key}]; !ok {
			if err := ex(`INSERT INTO asset_types (colony_id, origin_colony_id, code, name, unit, added, removed, received, sent, locked, colony_held, created_at) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12)`,
				c.ID, t.OriginColonyID, t.Code, t.Name, t.Unit, t.Added, t.Removed, t.Received, t.Sent, t.Locked, t.ColonyHeld, t.CreatedAt); err != nil {
				return err
			}
		} else if prev != *t {
			if err := ex(`UPDATE asset_types SET added = $4, removed = $5, received = $6, sent = $7, locked = $8, colony_held = $9 WHERE colony_id = $1 AND origin_colony_id = $2 AND code = $3`, c.ID, t.OriginColonyID, t.Code, t.Added, t.Removed, t.Received, t.Sent, t.Locked, t.ColonyHeld); err != nil {
				return err
			}
		}
	}
	for _, uid := range sortedKeys(c.Stock) {
		for _, key := range sortedKeys(c.Stock[uid]) {
			quantity, t := c.Stock[uid][key], c.Assets[key]
			if t == nil {
				return fmt.Errorf("colony %s: stock of the unknown asset %s", c.ID, key)
			}
			if prev, ok := o.stock[[3]string{c.ID, uid, key}]; !ok {
				if err := ex(`INSERT INTO stock (colony_id, user_id, origin_colony_id, code, quantity) VALUES ($1,$2,$3,$4,$5)`, c.ID, uid, t.OriginColonyID, t.Code, quantity); err != nil {
					return err
				}
			} else if prev != quantity {
				if err := ex(`UPDATE stock SET quantity = $5 WHERE colony_id = $1 AND user_id = $2 AND origin_colony_id = $3 AND code = $4`, c.ID, uid, t.OriginColonyID, t.Code, quantity); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

// stockHeld sums up what users hold, by colony and asset.
func (p *pgStore) stockHeld(ctx context.Context, tx *sql.Tx) (map[string]map[string]int64, error) {
	rows, err := tx.QueryContext(ctx, `SELECT colony_id, origin_colony_id, code, sum(quantity)::bigint FROM stock GROUP BY colony_id, origin_colony_id, code`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := map[string]map[string]int64{}
	for rows.Next() {
		var id string
		var a domain.Asset
		var sum int64
		if err := rows.Scan(&id, &a.OriginColonyID, &a.Code, &sum); err != nil {
			return nil, err
		}
		if out[id] == nil {
			out[id] = map[string]int64{}
		}
		out[id][a.Key()] = sum
	}
	return out, rows.Err()
}

// tradedGoods is Trade.CountGoods for every colony.
func (p *pgStore) tradedGoods(ctx context.Context, tx *sql.Tx) (map[string]map[string]domain.TradedGoods, error) {
	rows, err := tx.QueryContext(ctx, `SELECT colony_id, origin, code,
			COALESCE(sum(n) FILTER (WHERE locked AND status IN ($1, $2)), 0)::bigint,
			COALESCE(sum(n) FILTER (WHERE colony_id = seller_colony_id AND status = $3), 0)::bigint,
			COALESCE(sum(n) FILTER (WHERE colony_id <> seller_colony_id AND status = $4), 0)::bigint
		FROM (SELECT colony_id, seller_colony_id, status, doc->'goods'->>'origin_colony_id' AS origin, doc->'goods'->>'code' AS code,
			(doc->'goods'->>'quantity')::bigint AS n, COALESCE((doc->>'goods_locked')::boolean, false) AS locked
			FROM trade_records WHERE doc->'goods' IS NOT NULL) g
		GROUP BY colony_id, origin, code`, domain.StatusOffered, domain.StatusExpired, domain.StatusCredited, domain.StatusSettled)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := map[string]map[string]domain.TradedGoods{}
	for rows.Next() {
		var id string
		var a domain.Asset
		var s domain.TradedGoods
		if err := rows.Scan(&id, &a.OriginColonyID, &a.Code, &s.Locked, &s.Sent, &s.Received); err != nil {
			return nil, err
		}
		if out[id] == nil {
			out[id] = map[string]domain.TradedGoods{}
		}
		out[id][a.Key()] = s
	}
	return out, rows.Err()
}

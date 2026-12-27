package storage

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"sort"

	"interstellar-trade-platform/backend/internal/domain"
)

// pgOrig remembers what was loaded so persist can write only the differences.
type pgOrig struct {
	colonies  map[string]string // header JSON (Go-marshalled)
	users     map[string]string
	sessions  map[string]string
	trades    map[string]string // by domain.TradeKey
	actions   map[string]string
	locked    map[string]bool // colonies loaded for update (accounts/ledger/outbox are ours)
	accounts  map[[2]string]int64
	assets    map[[2]string]domain.AssetType // (colony, asset)
	stock     map[[3]string]int64            // (colony, user, asset)
	outbox    map[string]string              // envelope id -> colony id
	processed map[[2]string]bool             // (colony, envelope)
	held      map[[2]string]string           // (colony, envelope) -> doc
	_         struct{}
}

func newOrig() *pgOrig {
	return &pgOrig{colonies: map[string]string{}, users: map[string]string{}, sessions: map[string]string{}, trades: map[string]string{}, actions: map[string]string{}, locked: map[string]bool{}, accounts: map[[2]string]int64{}, assets: map[[2]string]domain.AssetType{}, stock: map[[3]string]int64{}, outbox: map[string]string{}, processed: map[[2]string]bool{}, held: map[[2]string]string{}}
}

type idSet map[string]bool

func (s idSet) add(ids ...string) {
	for _, id := range ids {
		if id != "" {
			s[id] = true
		}
	}
}
func (s idSet) list() []string {
	out := make([]string, 0, len(s))
	for id := range s {
		out = append(out, id)
	}
	sort.Strings(out)
	return out
}

func forUpdate(write bool) string {
	if write {
		return " FOR UPDATE"
	}
	return ""
}

func jsonOf(v any) string { b, _ := json.Marshal(v); return string(b) }

func colonyHeader(c *domain.Colony) *domain.Colony {
	h := *c
	h.Assets, h.Stock = nil, nil // tables of their own
	h.Accounts, h.Ledger, h.Outbox, h.ProcessedEnvelopes, h.Held = nil, nil, nil, nil, nil
	return &h
}

// load builds the working AppState for sc. Lock order is always: advisory ->
// colonies (sorted) -> users -> trades -> actions -> sessions -> accounts -> stock, so
// concurrent requests can never deadlock.
func (p *pgStore) load(ctx context.Context, tx *sql.Tx, sc Scope, write bool) (*domain.AppState, *pgOrig, error) {
	st := newEmptyState()
	o := newOrig()
	all := sc.isAll()
	users, trades, colonies, actions := idSet{}, idSet{}, idSet{}, idSet{}
	var tokens, callers []string
	userSessions := append([]string(nil), sc.UserSessions...)

	// ---- discovery (unlocked reads of immutable relations) --------------
	var actor *domain.User
	if all {
		for _, q := range []struct {
			set idSet
			sql string
		}{{users, `SELECT id FROM users`}, {trades, `SELECT DISTINCT id FROM trade_records`}, {colonies, `SELECT id FROM colonies`}, {actions, `SELECT id FROM pending_actions`}} {
			ids, err := p.strings(ctx, tx, q.sql)
			if err != nil {
				return nil, nil, err
			}
			q.set.add(ids...)
		}
	} else {
		users.add(sc.Users...)
		trades.add(sc.Trades...)
		colonies.add(sc.Colonies...)
		colonies.add(sc.Colony)
		actions.add(sc.Actions...)
		if len(sc.Tokens) > 0 {
			rows, err := p.strings(ctx, tx, `SELECT user_id FROM sessions WHERE token = ANY($1) AND expires_at > now()`, sc.Tokens)
			if err != nil {
				return nil, nil, err
			}
			users.add(rows...)
			tokens, callers = sc.Tokens, rows
			if len(rows) > 0 {
				actor, err = p.userByID(ctx, tx, rows[0])
				if err != nil {
					return nil, nil, err
				}
			}
		}
		if len(sc.Usernames) > 0 {
			ids, err := p.strings(ctx, tx, `SELECT id FROM users WHERE username_lower = ANY($1)`, sc.Usernames)
			if err != nil {
				return nil, nil, err
			}
			users.add(ids...)
		}
		if sc.AllUsers {
			limit := sc.UserLimit
			if limit <= 0 {
				limit = 1000
			}
			ids, err := p.strings(ctx, tx, `SELECT id FROM users WHERE $2 = '' OR colony_id = $2 ORDER BY id LIMIT $1`, limit, onlyColony(actor))
			if err != nil {
				return nil, nil, err
			}
			users.add(ids...)
		}
		if sc.AllActions {
			ids, err := p.strings(ctx, tx, `SELECT id FROM pending_actions ORDER BY proposed_at DESC, id DESC LIMIT 500`)
			if err != nil {
				return nil, nil, err
			}
			actions.add(ids...)
		}
		if sc.TradesForActor > 0 && actor != nil {
			q, args := visibleTradesSQL(actor, "id")
			q += fmt.Sprintf(" ORDER BY created_at DESC, id DESC LIMIT %d", sc.TradesForActor)
			ids, err := p.strings(ctx, tx, q, args...)
			if err != nil {
				return nil, nil, err
			}
			trades.add(ids...)
		}
		if sc.Escrow {
			ids, err := p.strings(ctx, tx, `SELECT id FROM trade_records WHERE colony_id = $1 AND buyer_colony_id = $1 AND status = $2`, sc.Colony, domain.StatusAccepted)
			if err != nil {
				return nil, nil, err
			}
			trades.add(ids...)
		}
		if len(actions) > 0 {
			rows, err := tx.QueryContext(ctx, `SELECT colony_id, trade_id, user_id, COALESCE(doc->>'proposed_by', '') FROM pending_actions WHERE id = ANY($1) AND ($2 = '' OR colony_id = $2)`, actions.list(), sc.Colony)
			if err != nil {
				return nil, nil, err
			}
			for rows.Next() {
				var c, t, u, proposer string
				if err := rows.Scan(&c, &t, &u, &proposer); err != nil {
					_ = rows.Close()
					return nil, nil, err
				}
				colonies.add(c)
				trades.add(t)
				users.add(u, proposer)
			}
			if err := rows.Close(); err != nil {
				return nil, nil, err
			}
		}
		if len(trades) > 0 {
			rows, err := tx.QueryContext(ctx, `SELECT seller_user_id, buyer_user_id, colony_id FROM trade_records WHERE id = ANY($1) AND ($2 = '' OR colony_id = $2)`, trades.list(), sc.Colony)
			if err != nil {
				return nil, nil, err
			}
			for rows.Next() {
				var su, bu, owner string
				if err := rows.Scan(&su, &bu, &owner); err != nil {
					_ = rows.Close()
					return nil, nil, err
				}
				users.add(su, bu)
				colonies.add(owner)
			}
			if err := rows.Close(); err != nil {
				return nil, nil, err
			}
		}
		if sc.UserColonies && len(users) > 0 {
			ids, err := p.strings(ctx, tx, `SELECT DISTINCT colony_id FROM users WHERE id = ANY($1) AND colony_id <> ''`, users.list())
			if err != nil {
				return nil, nil, err
			}
			colonies.add(ids...)
		}
	}

	// ---- lock colonies (sorted), then load everything ------------------
	lockSuffix := forUpdate(write)
	lockedList := colonies.list()
	if len(lockedList) > 0 {
		rows, err := tx.QueryContext(ctx, `SELECT id, doc::text FROM colonies WHERE id = ANY($1) ORDER BY id`+lockSuffix, lockedList)
		if err != nil {
			return nil, nil, err
		}
		if err := p.scanColonies(rows, st, o, write); err != nil {
			return nil, nil, err
		}
	}
	if sc.ColonyHeaders || sc.Ledger != nil || sc.AccountsLimit > 0 {
		q, args := `SELECT id, doc::text FROM colonies ORDER BY id`, []any{}
		if !sc.ColonyHeaders && sc.Ledger != nil {
			q, args = `SELECT id, doc::text FROM colonies WHERE id = $1`, []any{sc.Ledger.ColonyID}
		}
		rows, err := tx.QueryContext(ctx, q, args...)
		if err != nil {
			return nil, nil, err
		}
		if err := p.scanColonies(rows, st, o, false); err != nil { // header-only: no lock
			return nil, nil, err
		}
	}

	// accounts listing for AccountsLimit adds users before users are loaded
	type acctRow struct {
		c, u string
		b    int64
	}
	var listed []acctRow
	if sc.AccountsLimit > 0 {
		q, args := `SELECT colony_id, user_id, balance FROM accounts ORDER BY colony_id, user_id LIMIT $1`, []any{sc.AccountsLimit}
		if actor != nil && !domain.HasRole(actor, "super_admin") {
			q, args = `SELECT colony_id, user_id, balance FROM accounts WHERE colony_id = $1 ORDER BY colony_id, user_id LIMIT $2`, []any{actor.ColonyID, sc.AccountsLimit}
		}
		rows, err := tx.QueryContext(ctx, q, args...)
		if err != nil {
			return nil, nil, err
		}
		for rows.Next() {
			var r acctRow
			if err := rows.Scan(&r.c, &r.u, &r.b); err != nil {
				_ = rows.Close()
				return nil, nil, err
			}
			listed = append(listed, r)
			users.add(r.u)
		}
		if err := rows.Close(); err != nil {
			return nil, nil, err
		}
	}

	if sc.StockLimit > 0 {
		holdings, err := p.listStock(ctx, tx, st, actor, sc.StockLimit)
		if err != nil {
			return nil, nil, err
		}
		for _, r := range holdings {
			st.Colonies[r.colonyID].SetStock(r.userID, r.key, r.quantity)
			users.add(r.userID)
		}
	}

	if len(users) > 0 {
		rows, err := tx.QueryContext(ctx, `SELECT id, doc::text FROM users WHERE id = ANY($1)
			AND ($2 = '' OR colony_id IN ($2, '') OR id = ANY($3) OR doc->'roles' @> '"super_admin"') ORDER BY id`+lockSuffix, users.list(), sc.Colony, callers)
		if err != nil {
			return nil, nil, err
		}
		for rows.Next() {
			var id, doc string
			if err := rows.Scan(&id, &doc); err != nil {
				_ = rows.Close()
				return nil, nil, err
			}
			var u domain.User
			if err := json.Unmarshal([]byte(doc), &u); err != nil {
				_ = rows.Close()
				return nil, nil, err
			}
			st.Users[id] = &u
			o.users[id] = jsonOf(&u)
		}
		if err := rows.Close(); err != nil {
			return nil, nil, err
		}
	}
	if len(trades) > 0 {
		rows, err := tx.QueryContext(ctx, `SELECT doc::text FROM trade_records WHERE id = ANY($1) AND ($2 = '' OR colony_id = $2) ORDER BY id, colony_id`+lockSuffix, trades.list(), sc.Colony)
		if err != nil {
			return nil, nil, err
		}
		for rows.Next() {
			var doc string
			if err := rows.Scan(&doc); err != nil {
				_ = rows.Close()
				return nil, nil, err
			}
			var t domain.Trade
			if err := json.Unmarshal([]byte(doc), &t); err != nil {
				_ = rows.Close()
				return nil, nil, err
			}
			st.AddTrade(&t)
			o.trades[domain.TradeKey(t.ColonyID, t.ID)] = jsonOf(&t)
		}
		if err := rows.Close(); err != nil {
			return nil, nil, err
		}
	}
	if len(actions) > 0 {
		rows, err := tx.QueryContext(ctx, `SELECT id, doc::text FROM pending_actions WHERE id = ANY($1) AND ($2 = '' OR colony_id = $2) ORDER BY id`+lockSuffix, actions.list(), sc.Colony)
		if err != nil {
			return nil, nil, err
		}
		for rows.Next() {
			var id, doc string
			if err := rows.Scan(&id, &doc); err != nil {
				_ = rows.Close()
				return nil, nil, err
			}
			var a domain.PendingAction
			if err := json.Unmarshal([]byte(doc), &a); err != nil {
				_ = rows.Close()
				return nil, nil, err
			}
			st.PendingActions[id] = &a
			o.actions[id] = jsonOf(&a)
		}
		if err := rows.Close(); err != nil {
			return nil, nil, err
		}
	}
	if all || len(tokens) > 0 || len(userSessions) > 0 {
		q, args := `SELECT token, doc::text FROM sessions WHERE token = ANY($1) OR user_id = ANY($2) ORDER BY token`+lockSuffix, []any{tokens, userSessions}
		if all {
			q, args = `SELECT token, doc::text FROM sessions ORDER BY token`+lockSuffix, nil
		}
		rows, err := tx.QueryContext(ctx, q, args...)
		if err != nil {
			return nil, nil, err
		}
		for rows.Next() {
			var tok, doc string
			if err := rows.Scan(&tok, &doc); err != nil {
				_ = rows.Close()
				return nil, nil, err
			}
			var s domain.Session
			if err := json.Unmarshal([]byte(doc), &s); err != nil {
				_ = rows.Close()
				return nil, nil, err
			}
			st.Sessions[tok] = &s
			o.sessions[tok] = jsonOf(&s)
		}
		if err := rows.Close(); err != nil {
			return nil, nil, err
		}
	}

	// accounts of loaded users in locked colonies (or all in the slow path)
	if len(lockedList) > 0 && (len(users) > 0 || all) {
		q, args := `SELECT colony_id, user_id, balance FROM accounts WHERE colony_id = ANY($1) AND user_id = ANY($2) ORDER BY colony_id, user_id`+lockSuffix, []any{lockedList, users.list()}
		if all {
			q, args = `SELECT colony_id, user_id, balance FROM accounts ORDER BY colony_id, user_id`+lockSuffix, nil
		}
		rows, err := tx.QueryContext(ctx, q, args...)
		if err != nil {
			return nil, nil, err
		}
		for rows.Next() {
			var r acctRow
			if err := rows.Scan(&r.c, &r.u, &r.b); err != nil {
				_ = rows.Close()
				return nil, nil, err
			}
			if col := st.Colonies[r.c]; col != nil {
				col.Accounts[r.u] = &domain.Account{UserID: r.u, ColonyID: r.c, Balance: r.b}
				o.accounts[[2]string{r.c, r.u}] = r.b
			}
		}
		if err := rows.Close(); err != nil {
			return nil, nil, err
		}
	}
	for _, r := range listed { // read-only listing (AccountsLimit)
		if col := st.Colonies[r.c]; col != nil {
			if _, ok := col.Accounts[r.u]; !ok {
				col.Accounts[r.u] = &domain.Account{UserID: r.u, ColonyID: r.c, Balance: r.b}
			}
		}
	}

	if all || sc.Stock {
		if err := p.loadStock(ctx, tx, st, o, users.list(), lockSuffix); err != nil {
			return nil, nil, err
		}
	}

	if (write || sc.Outbox) && len(lockedList) > 0 {
		rows, err := tx.QueryContext(ctx, `SELECT colony_id, envelope_id, doc::text FROM outbox WHERE colony_id = ANY($1) ORDER BY ord`, lockedList)
		if err != nil {
			return nil, nil, err
		}
		for rows.Next() {
			var cid, eid, doc string
			if err := rows.Scan(&cid, &eid, &doc); err != nil {
				_ = rows.Close()
				return nil, nil, err
			}
			var e domain.Envelope
			if err := json.Unmarshal([]byte(doc), &e); err != nil {
				_ = rows.Close()
				return nil, nil, err
			}
			if col := st.Colonies[cid]; col != nil {
				col.Outbox = append(col.Outbox, &e)
				o.outbox[eid] = cid
			}
		}
		if err := rows.Close(); err != nil {
			return nil, nil, err
		}
	}
	if len(lockedList) > 0 {
		if err := p.loadHeld(ctx, tx, st, o, lockedList); err != nil {
			return nil, nil, err
		}
	}
	if len(lockedList) > 0 && (len(sc.EnvelopeIDs) > 0 || all) {
		q, args := `SELECT colony_id, envelope_id FROM processed_envelopes WHERE colony_id = ANY($1) AND envelope_id = ANY($2)`, []any{lockedList, sc.EnvelopeIDs}
		if all {
			q, args = `SELECT colony_id, envelope_id FROM processed_envelopes`, nil
		}
		rows, err := tx.QueryContext(ctx, q, args...)
		if err != nil {
			return nil, nil, err
		}
		for rows.Next() {
			var cid, eid string
			if err := rows.Scan(&cid, &eid); err != nil {
				_ = rows.Close()
				return nil, nil, err
			}
			if col := st.Colonies[cid]; col != nil {
				col.ProcessedEnvelopes[eid] = true
				o.processed[[2]string{cid, eid}] = true
			}
		}
		if err := rows.Close(); err != nil {
			return nil, nil, err
		}
	}
	if sc.Ledger != nil {
		if col := st.Colonies[sc.Ledger.ColonyID]; col != nil {
			limit := sc.Ledger.Limit
			if limit <= 0 || limit > domain.MaxLedgerLimit {
				limit = domain.MaxLedgerLimit
			}
			rows, err := tx.QueryContext(ctx, `SELECT doc::text FROM ledger_entries WHERE colony_id = $1 AND ($2 = 0 OR seq < $2) ORDER BY seq DESC LIMIT $3`, sc.Ledger.ColonyID, sc.Ledger.BeforeSeq, limit)
			if err != nil {
				return nil, nil, err
			}
			var page []*domain.LedgerEntry
			for rows.Next() {
				var doc string
				if err := rows.Scan(&doc); err != nil {
					_ = rows.Close()
					return nil, nil, err
				}
				var e domain.LedgerEntry
				if err := json.Unmarshal([]byte(doc), &e); err != nil {
					_ = rows.Close()
					return nil, nil, err
				}
				page = append(page, &e)
			}
			if err := rows.Close(); err != nil {
				return nil, nil, err
			}
			for i := len(page) - 1; i >= 0; i-- { // ascending
				col.Ledger = append(col.Ledger, page[i])
			}
		}
	}
	if err := p.loadBundles(ctx, tx, sc, st); err != nil {
		return nil, nil, err
	}
	if sc.Counts {
		if err := p.loadCounts(ctx, tx, st, actor); err != nil {
			return nil, nil, err
		}
	}
	if write && sc.PruneSessions {
		if _, err := tx.ExecContext(ctx, `DELETE FROM sessions WHERE expires_at < now()`); err != nil {
			return nil, nil, err
		}
	}
	return st, o, nil
}

func (p *pgStore) loadHeld(ctx context.Context, tx *sql.Tx, st *domain.AppState, o *pgOrig, colonyIDs []string) error {
	rows, err := tx.QueryContext(ctx, `SELECT colony_id, doc::text FROM held_messages WHERE colony_id = ANY($1) ORDER BY ord`, colonyIDs)
	if err != nil {
		return err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var cid, doc string
		if err := rows.Scan(&cid, &doc); err != nil {
			return err
		}
		var h domain.HeldMessage
		if err := json.Unmarshal([]byte(doc), &h); err != nil {
			return err
		}
		if col := st.Colonies[cid]; col != nil {
			col.Held = append(col.Held, &h)
			o.held[[2]string{cid, h.Envelope.ID}] = jsonOf(&h)
		}
	}
	return rows.Err()
}

func (p *pgStore) loadBundles(ctx context.Context, tx *sql.Tx, sc Scope, st *domain.AppState) error {
	if len(sc.Bundles) > 0 {
		docs, err := p.strings(ctx, tx, `SELECT doc::text FROM bundles WHERE id = ANY($1)`, sc.Bundles)
		if err != nil {
			return err
		}
		for _, doc := range docs {
			var b domain.Bundle
			if err := json.Unmarshal([]byte(doc), &b); err != nil {
				return err
			}
			if sc.Colony == "" || b.FromColonyID == sc.Colony {
				st.Bundles[b.ID] = &b
			}
		}
	}
	if sc.BundlesFrom == nil {
		return nil
	}
	// The CASE guards json_array_length against a stored "messages": null.
	rows, err := tx.QueryContext(ctx, `SELECT id, to_colony_id, exported_at, n FROM (
		SELECT id, doc->>'to_colony_id' AS to_colony_id, doc->>'exported_at' AS exported_at,
		       CASE WHEN json_typeof(doc->'messages') = 'array' THEN json_array_length(doc->'messages') ELSE 0 END AS n
		FROM bundles WHERE doc->>'from_colony_id' = $1) b
		WHERE n > 0 ORDER BY exported_at DESC, id DESC LIMIT $2`, sc.BundlesFrom.FromColonyID, sc.BundlesFrom.Limit)
	if err != nil {
		return err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		b := domain.BundleSummary{FromColonyID: sc.BundlesFrom.FromColonyID}
		if err := rows.Scan(&b.ID, &b.ToColonyID, &b.ExportedAt, &b.MessageCount); err != nil {
			return err
		}
		st.BundleSummaries = append(st.BundleSummaries, b)
	}
	return rows.Err()
}

func (p *pgStore) scanColonies(rows *sql.Rows, st *domain.AppState, o *pgOrig, lock bool) error {
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var id, doc string
		if err := rows.Scan(&id, &doc); err != nil {
			return err
		}
		if _, exists := st.Colonies[id]; exists {
			continue // already loaded (locked) earlier
		}
		var c domain.Colony
		if err := json.Unmarshal([]byte(doc), &c); err != nil {
			return err
		}
		ensureColonyMaps(&c)
		st.Colonies[id] = &c
		o.colonies[id] = jsonOf(colonyHeader(&c))
		if lock {
			o.locked[id] = true
		}
	}
	return rows.Err()
}

func (p *pgStore) strings(ctx context.Context, tx *sql.Tx, q string, args ...any) ([]string, error) {
	rows, err := tx.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []string
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

func (p *pgStore) userByID(ctx context.Context, tx *sql.Tx, id string) (*domain.User, error) {
	var doc string
	err := tx.QueryRowContext(ctx, `SELECT doc::text FROM users WHERE id = $1`, id).Scan(&doc)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var u domain.User
	if err := json.Unmarshal([]byte(doc), &u); err != nil {
		return nil, err
	}
	return &u, nil
}

// onlyColony is the colony a caller's user list is limited to, "" for all.
func onlyColony(actor *domain.User) string {
	if actor == nil || domain.HasRole(actor, "super_admin") {
		return ""
	}
	return actor.ColonyID
}

// visibleTradesSQL limits a query on trade_records to what the actor may see
// (same rule as tradeVisibleToActor).
func visibleTradesSQL(actor *domain.User, sel string) (string, []any) {
	if domain.HasRole(actor, "super_admin") {
		return "SELECT " + sel + " FROM trade_records", nil
	}
	return "SELECT " + sel + " FROM trade_records WHERE colony_id = $1", []any{actor.ColonyID}
}

func (p *pgStore) loadCounts(ctx context.Context, tx *sql.Tx, st *domain.AppState, actor *domain.User) error {
	c := &domain.StateCounts{AccountsByColony: map[string]int{}, TradesByColony: map[string]int{}}
	if err := tx.QueryRowContext(ctx, `SELECT (SELECT count(*) FROM users), (SELECT count(*) FROM colonies), (SELECT count(*) FROM accounts)`).Scan(&c.Users, &c.Colonies, &c.Accounts); err != nil {
		return err
	}
	if actor != nil {
		q, args := visibleTradesSQL(actor, "count(DISTINCT id)")
		if err := tx.QueryRowContext(ctx, q, args...).Scan(&c.VisibleTrades); err != nil {
			return err
		}
	}
	for _, q := range []struct {
		sql string
		dst map[string]int
	}{
		{`SELECT colony_id, count(*) FROM accounts GROUP BY colony_id`, c.AccountsByColony},
		{`SELECT colony_id, count(*) FROM trade_records GROUP BY colony_id`, c.TradesByColony},
	} {
		rows, err := tx.QueryContext(ctx, q.sql)
		if err != nil {
			return err
		}
		for rows.Next() {
			var id string
			var n int
			if err := rows.Scan(&id, &n); err != nil {
				_ = rows.Close()
				return err
			}
			q.dst[id] = n
		}
		if err := rows.Close(); err != nil {
			return err
		}
	}
	st.Counts = c
	return nil
}

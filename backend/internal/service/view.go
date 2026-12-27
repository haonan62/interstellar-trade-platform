package service

import (
	"maps"
	"slices"
	"sort"

	"interstellar-trade-platform/backend/internal/domain"
	"interstellar-trade-platform/backend/internal/storage"
)

func (s *Service) Dashboard(token string) (domain.Dashboard, error) {
	return storage.StoreReadScoped(s.store, storage.Scope{Tokens: []string{token}, ColonyHeaders: true, TradesForActor: 10, Counts: true}, func(state *domain.AppState) (domain.Dashboard, error) {
		actor, err := actorFromToken(state, token)
		if err != nil {
			return domain.Dashboard{}, err
		}
		d := domain.Dashboard{
			User:            toUserView(actor),
			ColonySummaries: []domain.ColonySummary{},
			RecentTrades:    []domain.TradeView{},
		}
		d.Counts.Colonies = len(state.Colonies)
		d.Counts.Users = len(state.Users)
		seen := map[string]bool{} // both sides' records of a trade count once
		for _, t := range state.Trades {
			if tradeVisibleToActor(t, actor) {
				seen[t.ID] = true
			}
		}
		d.Counts.Trades = len(seen)
		accounts := 0
		for _, c := range state.Colonies {
			accounts += len(c.Accounts)
		}
		d.Counts.Accounts = accounts
		if cn := state.Counts; cn != nil { // scoped (PostgreSQL) state holds only a subset of rows
			d.Counts.Colonies, d.Counts.Users, d.Counts.Trades, d.Counts.Accounts = cn.Colonies, cn.Users, cn.VisibleTrades, cn.Accounts
		}
		colonyIDs := []string{}
		for _, c := range state.Colonies {
			if domain.HasRole(actor, "super_admin") || actor.ColonyID == c.ID {
				colonyIDs = append(colonyIDs, c.ID)
			}
		}
		sort.Strings(colonyIDs)
		for _, colonyID := range colonyIDs {
			colony := state.Colonies[colonyID]
			summary := domain.ColonySummary{Colony: toColonyView(colony), Accounts: len(colony.Accounts)}
			for _, t := range state.Trades {
				if t.ColonyID == colonyID {
					summary.TradesInvolved++
				}
			}
			if cn := state.Counts; cn != nil {
				summary.Accounts, summary.TradesInvolved = cn.AccountsByColony[colonyID], cn.TradesByColony[colonyID]
			}
			d.ColonySummaries = append(d.ColonySummaries, summary)
		}
		if !domain.HasRole(actor, "super_admin") { // other colonies' numbers are theirs
			d.Counts.Colonies, d.Counts.Users, d.Counts.Accounts = len(d.ColonySummaries), 0, 0
			for _, sum := range d.ColonySummaries {
				d.Counts.Users += sum.Accounts // every user of a colony has an account
				d.Counts.Accounts += sum.Accounts
			}
		}
		trades := filterTradesForActor(state, actor)
		if len(trades) > 10 {
			trades = trades[:10]
		}
		d.RecentTrades = trades
		return d, nil
	})
}
func (s *Service) ListColonies(token string) ([]domain.ColonyView, error) {
	return storage.StoreReadScoped(s.store, storage.Scope{Tokens: []string{token}, ColonyHeaders: true}, func(state *domain.AppState) ([]domain.ColonyView, error) {
		actor, err := actorFromToken(state, token)
		if err != nil {
			return nil, err
		}
		out := make([]domain.ColonyView, 0, len(state.Colonies))
		for _, c := range state.Colonies {
			if belongsTo(actor, c.ID) {
				out = append(out, toColonyView(c))
			} else {
				out = append(out, strangerView(c))
			}
		}
		domain.SortColonies(out)
		return out, nil
	})
}

// ListUsers returns the caller's own colony, or everyone for a super_admin.
func (s *Service) ListUsers(token string) ([]domain.UserView, error) {
	return storage.StoreReadScoped(s.store, storage.Scope{Tokens: []string{token}, AllUsers: true, UserLimit: 1000}, func(state *domain.AppState) ([]domain.UserView, error) {
		actor, err := actorFromToken(state, token)
		if err != nil {
			return nil, err
		}
		out := make([]domain.UserView, 0, len(state.Users))
		for _, u := range state.Users {
			if u.ID == actor.ID || belongsTo(actor, u.ColonyID) {
				out = append(out, toUserView(u))
			}
		}
		domain.SortUsers(out)
		return out, nil
	})
}

func (s *Service) ListAccounts(token string) ([]domain.AccountView, error) {
	return storage.StoreReadScoped(s.store, storage.Scope{Tokens: []string{token}, ColonyHeaders: true, AccountsLimit: 2000}, func(state *domain.AppState) ([]domain.AccountView, error) {
		actor, err := actorFromToken(state, token)
		if err != nil {
			return nil, err
		}
		out := []domain.AccountView{}
		for _, colony := range state.Colonies {
			if !domain.HasRole(actor, "super_admin") && actor.ColonyID != colony.ID {
				continue
			}
			for userID, acc := range colony.Accounts {
				user := state.Users[userID]
				if user == nil {
					continue
				}
				out = append(out, domain.AccountView{UserID: acc.UserID, Username: user.Username, DisplayName: user.DisplayName, ColonyID: acc.ColonyID, ColonyName: colony.Name, Balance: acc.Balance})
			}
		}
		domain.SortAccounts(out)
		return out, nil
	})
}
func (s *Service) ListTrades(token string) ([]domain.TradeView, error) {
	return storage.StoreReadScoped(s.store, storage.Scope{Tokens: []string{token}, TradesForActor: 500}, func(state *domain.AppState) ([]domain.TradeView, error) {
		actor, err := actorFromToken(state, token)
		if err != nil {
			return nil, err
		}
		return filterTradesForActor(state, actor), nil
	})
}

// GetTrade returns one record of a trade. colonyID is only needed by a
// super_admin when both colonies are on this server.
func (s *Service) GetTrade(token, tradeID, colonyID string) (domain.TradeView, error) {
	view, err := storage.StoreReadScoped(s.store, storage.Scope{Tokens: []string{token}, Trades: []string{tradeID}}, func(state *domain.AppState) (domain.TradeView, error) {
		actor, err := actorFromToken(state, token)
		if err != nil {
			return domain.TradeView{}, err
		}
		trade, err := findRecord(state, actor, tradeID, colonyID, nil)
		if err != nil {
			return domain.TradeView{}, err
		}
		view := toTradeView(trade)
		view.SignedOffer, view.SignedAcceptance = trade.SignedOffer, trade.SignedAcceptance
		return view, nil
	})
	if err != nil || view.Status != domain.StatusReceived {
		return view, err
	}
	view.CreditWarning, err = readColony(s, token, view.ColonyID, storage.Scope{Trades: []string{tradeID}, Escrow: true}, func(state *domain.AppState, _ *domain.User, colony *domain.Colony) (*domain.CreditWarning, error) {
		trade := state.Trade(colony.ID, tradeID)
		if trade == nil {
			return nil, domain.NotFound("trade not found")
		}
		return creditWarning(state, colony, trade), nil
	})
	return view, err
}

func (s *Service) ListLedger(token, colonyID string, limit int) ([]*domain.LedgerEntry, error) {
	return s.ListLedgerPage(token, colonyID, limit, 0)
}

// ListLedgerPage returns up to `limit` entries in ascending seq order, ending
// just before beforeSeq (0 = newest page). Only the returned page is copied.
func (s *Service) ListLedgerPage(token, colonyID string, limit int, beforeSeq int64) ([]*domain.LedgerEntry, error) {
	if limit <= 0 {
		limit = domain.DefaultLedgerLimit
	}
	if limit > domain.MaxLedgerLimit {
		limit = domain.MaxLedgerLimit
	}
	return storage.StoreReadScoped(s.store, storage.Scope{Tokens: []string{token}, Ledger: &storage.LedgerQuery{ColonyID: colonyID, Limit: limit, BeforeSeq: beforeSeq}}, func(state *domain.AppState) ([]*domain.LedgerEntry, error) {
		actor, err := actorFromToken(state, token)
		if err != nil {
			return nil, err
		}
		colony := state.Colonies[colonyID]
		if colony == nil {
			return nil, domain.NotFound("colony not found")
		}
		if !domain.HasRole(actor, "super_admin") && actor.ColonyID != colonyID {
			return nil, domain.Forbidden("not allowed to read this colony ledger")
		}
		end := len(colony.Ledger)
		if beforeSeq > 0 { // entries are in ascending seq order: binary search
			end = sort.Search(len(colony.Ledger), func(i int) bool { return colony.Ledger[i].Seq >= beforeSeq })
		}
		start := end - limit
		if start < 0 {
			start = 0
		}
		entries, err := domain.CloneJSON(colony.Ledger[start:end])
		if err != nil {
			return nil, domain.InternalErr(err.Error())
		}
		return entries, nil
	})
}
func filterTradesForActor(state *domain.AppState, actor *domain.User) []domain.TradeView {
	out := []domain.TradeView{}
	for _, t := range state.Trades {
		if tradeVisibleToActor(t, actor) {
			out = append(out, toTradeView(t))
		}
	}
	domain.SortTrades(out)
	return out
}

// tradeVisibleToActor: a colony's records are for that colony's users only.
func tradeVisibleToActor(trade *domain.Trade, actor *domain.User) bool {
	return domain.HasRole(actor, "super_admin") || (actor.ColonyID != "" && actor.ColonyID == trade.ColonyID)
}

func isBuyerRecord(t *domain.Trade) bool { return t.Side() == domain.SideBuyer }

// findRecord returns the one record of a trade the actor means: their own
// colony's, or for a super_admin any record that satisfies want (nil = any).
// colonyID picks one when that is ambiguous.
func findRecord(state *domain.AppState, actor *domain.User, tradeID, colonyID string, want func(*domain.Trade) bool) (*domain.Trade, error) {
	var found, other *domain.Trade
	for cid := range state.Colonies {
		t := state.Trade(cid, tradeID)
		if t == nil || !tradeVisibleToActor(t, actor) || (colonyID != "" && cid != colonyID) {
			continue
		}
		if want != nil && !want(t) {
			other = t
			continue
		}
		if found != nil {
			return nil, domain.BadRequest("both colonies of this trade are on this server; give colony_id")
		}
		found = t
	}
	switch {
	case found != nil:
		return found, nil
	case other != nil:
		return nil, domain.Conflict("not possible for the " + other.Side() + " colony's record, which is " + other.Status)
	}
	return nil, domain.NotFound("trade not found")
}
func toUserView(user *domain.User) domain.UserView {
	if user == nil {
		return domain.UserView{}
	}
	roles := append([]string{}, user.Roles...)
	sort.Strings(roles)
	return domain.UserView{ID: user.ID, Username: user.Username, DisplayName: user.DisplayName, ColonyID: user.ColonyID, Roles: roles, CreatedAt: user.CreatedAt, Active: user.Active, MFAEnabled: user.MFAEnabled, SignsOnDevice: user.SignsOnDevice()}
}

// strangerView is what users of one colony see of another on the same server:
// its card, which is public. Its books, policy and peers are its own business.
func strangerView(c *domain.Colony) domain.ColonyView {
	card := cardOf(c)
	return domain.ColonyView{ID: card.ID, Name: card.Name, PublicKey: card.PublicKey, Fingerprint: card.Fingerprint, ConfirmKey: card.ConfirmKey, CardOnly: true, TrustedColonies: map[string]string{}, PeerNames: map[string]string{}, NetObligations: map[string]int64{}, NetClaims: map[string]int64{}, Positions: map[string]int64{}, CreditLimits: map[string]int64{}}
}
func toColonyView(colony *domain.Colony) domain.ColonyView {
	if colony == nil {
		return domain.ColonyView{}
	}
	trusted, names, claims, obligations := map[string]string{}, map[string]string{}, map[string]int64{}, map[string]int64{}
	for k, v := range colony.PeerNames {
		names[k] = v
	}
	for k, v := range colony.TrustedColonies {
		trusted[k] = v
	}
	for k, v := range colony.NetClaims {
		claims[k] = v
	}
	for k, v := range colony.NetObligations {
		obligations[k] = v
	}
	positions, limits := map[string]int64{}, map[string]int64{}
	for _, m := range []map[string]int64{colony.NetClaims, colony.NetObligations} {
		for k := range m {
			positions[k] = colony.Position(k)
		}
	}
	statements := map[string]domain.StatementView{}
	for k, d := range colony.PeerDealings {
		positions[k] = colony.Position(k)
		if d.Statement != nil {
			statements[k] = domain.StatementView{PeerStatement: *d.Statement, Ours: colony.Statement(k), Result: colony.CompareStatement(k)}
		}
	}
	for k, v := range colony.CreditLimits {
		limits[k] = v
	}
	view := domain.ColonyView{ID: colony.ID, Name: colony.Name, PublicKey: colony.PublicKey, CreatedAt: colony.CreatedAt, Fingerprint: domain.Fingerprint(colony.ID, colony.PublicKey), TrustedColonies: trusted, PeerNames: names, NetObligations: obligations, NetClaims: claims, Positions: positions, CreditLimits: limits, Statements: statements, MintCap: domain.EffectiveMintCap(colony), MintedTotal: colony.MintedTotal, RequireDualControl: colony.RequireDualControl}
	if p := colony.PreviousKey; p != nil {
		view.ConfirmKey, view.OldKeyPeers = true, slices.Sorted(maps.Keys(p.Peers))
	}
	for _, id := range slices.Sorted(maps.Keys(colony.PeerKeys)) {
		if key := colony.PeerKeys[id].Announced; key != "" {
			view.AnnouncedKeys = append(view.AnnouncedKeys, domain.ColonyCard{ID: id, Name: peerName(colony, id), PublicKey: key, Fingerprint: domain.Fingerprint(id, key)})
		}
	}
	return view
}
func toTradeView(trade *domain.Trade) domain.TradeView {
	view := domain.TradeView{ID: trade.ID, ColonyID: trade.ColonyID, Side: trade.Side(), Asset: trade.Asset, Price: trade.Price, SellerUserID: trade.SellerUserID, SellerName: trade.SellerName, SellerColonyID: trade.SellerColonyID, SellerColonyName: trade.SellerColonyName, BuyerUserID: trade.BuyerUserID, BuyerName: trade.BuyerName, BuyerColonyID: trade.BuyerColonyID, BuyerColonyName: trade.BuyerColonyName, Status: trade.Status, CreatedAt: trade.CreatedAt, AcceptedAt: trade.AcceptedAt, SettledAt: trade.SettledAt, CompletedAt: trade.CompletedAt, OfferEnvelopeID: trade.OfferEnvelopeID, AcceptanceEnvelopeID: trade.AcceptanceEnvelopeID, SettlementEnvelopeID: trade.SettlementEnvelopeID, ExpiresAt: trade.ExpiresAt, SettleBy: trade.SettleBy, RefundedAt: trade.RefundedAt, ForceRefundedAt: trade.ForceRefundedAt, Reason: trade.Reason}
	if g := trade.Goods; g != nil {
		view.Goods, view.GoodsLocked = &domain.GoodsView{Goods: *g}, trade.GoodsLocked
		switch g.OriginColonyID {
		case trade.SellerColonyID:
			view.Goods.OriginName = trade.SellerColonyName
		case trade.BuyerColonyID:
			view.Goods.OriginName = trade.BuyerColonyName
		}
	}
	if view.BuyerName == "" {
		view.BuyerName = trade.BuyerUsername
	}
	return view
}

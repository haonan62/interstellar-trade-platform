package service

import (
	"time"

	"interstellar-trade-platform/backend/internal/domain"
	"interstellar-trade-platform/backend/internal/storage"
)

func isExpired(t *domain.Trade, now time.Time) bool {
	if t.ExpiresAt == "" {
		return false
	}
	exp, err := time.Parse(time.RFC3339, t.ExpiresAt)
	return err == nil && now.After(exp)
}

// pastSettleBy reports whether it is too late to credit even an acceptance that
// was signed in time. Offers from before the date existed get the default.
func pastSettleBy(t *domain.Trade, now time.Time) bool {
	if by, err := time.Parse(time.RFC3339, t.SettleBy); err == nil {
		return now.After(by)
	}
	exp, err := time.Parse(time.RFC3339, t.ExpiresAt)
	return err == nil && now.After(exp.Add(DefaultSettleWindow))
}

// acceptedAfterExpiry reports whether the buyer-attested acceptance time is
// later than the offer's expiry. We use the signed acceptance timestamp, not
// the arrival time: light delay must not turn a timely acceptance into a late one.
func acceptedAfterExpiry(t *domain.Trade, acceptedAt string) (bool, error) {
	if t.ExpiresAt == "" {
		return false, nil
	}
	exp, err := time.Parse(time.RFC3339, t.ExpiresAt)
	if err != nil {
		return false, nil
	}
	at, err := time.Parse(time.RFC3339, acceptedAt)
	if err != nil {
		return false, domain.BadRequest("invalid accepted_at")
	}
	return at.After(exp), nil
}

func isCancellable(t *domain.Trade) bool {
	return t.Status == domain.StatusOffered || t.Status == domain.StatusAccepted
}

// CancelTrade has two meanings, depending on whose record it is:
//   - seller, offer still open: withdraw it and tell the buyer colony;
//   - buyer, payment in escrow: ask the seller colony for a refund. The buyer is
//     NOT refunded here; only a signed refund does that. Calling it again repeats
//     the request, which is safe.
//
// colonyID is only needed by a super_admin when both are possible.
func (s *Service) CancelTrade(token, tradeID, colonyID string) (domain.TradeView, error) {
	return storage.StoreUpdateScoped(s.store, storage.Scope{Tokens: []string{token}, Trades: []string{tradeID}}, func(state *domain.AppState) (domain.TradeView, error) {
		actor, err := actorFromToken(state, token)
		if err != nil {
			return domain.TradeView{}, err
		}
		if !domain.HasRole(actor, "super_admin") && !domain.HasRole(actor, "trader") {
			return domain.TradeView{}, domain.Forbidden("trader role is required")
		}
		trade, err := findRecord(state, actor, tradeID, colonyID, isCancellable)
		if err != nil {
			return domain.TradeView{}, err
		}
		colony := state.Colonies[trade.ColonyID]
		if trade.Side() == domain.SideSeller {
			err = withdrawOffer(actor, colony, trade)
		} else {
			err = requestCancel(actor, colony, trade, state.Users[trade.BuyerUserID])
		}
		if err != nil {
			return domain.TradeView{}, err
		}
		return toTradeView(state, trade), nil
	})
}

func withdrawOffer(actor *domain.User, colony *domain.Colony, trade *domain.Trade) error {
	if actor.ID != trade.SellerUserID && !domain.HasRole(actor, "super_admin") {
		return domain.Forbidden("only the seller can withdraw an offer")
	}
	now := domain.NowUTC()
	env, err := newEnvelope(colony, "offer_withdrawn", trade.BuyerColonyID, domain.OfferWithdrawnPayload{TradeID: trade.ID, SellerColonyID: colony.ID, BuyerColonyID: trade.BuyerColonyID, WithdrawnAt: now}, now)
	if err != nil {
		return err
	}
	if err := domain.AdvanceTrade(trade, domain.StatusWithdrawn); err != nil {
		return err
	}
	colony.Outbox = append(colony.Outbox, env)
	if err := appendLedger(colony, "trade_offer_withdrawn", actor.ID, map[string]any{"trade_id": trade.ID, "envelope_id": env.ID}); err != nil {
		return domain.InternalErr(err.Error())
	}
	return nil
}

func requestCancel(actor *domain.User, colony *domain.Colony, trade *domain.Trade, buyer *domain.User) error {
	if buyer == nil {
		return domain.NotFound("buyer not found")
	}
	if actor.ID != buyer.ID && !domain.HasRole(actor, "super_admin") {
		return domain.Forbidden("only the buyer can request cancellation of an acceptance")
	}
	now := domain.NowUTC()
	sig, err := domain.SignWithPrivateKey(buyer.PrivateKey, domain.CancelUserSignable{TradeID: trade.ID, BuyerUserID: buyer.ID, BuyerColonyID: colony.ID, RequestedAt: now})
	if err != nil {
		return domain.InternalErr(err.Error())
	}
	env, err := newEnvelope(colony, "cancel_request", trade.SellerColonyID, domain.CancelPayload{TradeID: trade.ID, BuyerUserID: buyer.ID, BuyerColonyID: colony.ID, RequestedAt: now, BuyerSignature: sig, BuyerPublicKey: buyer.PublicKey}, now)
	if err != nil {
		return err
	}
	colony.Outbox = append(colony.Outbox, env)
	trade.CancelEnvelopeID = env.ID
	if err := appendLedger(colony, "trade_cancel_requested", actor.ID, map[string]any{"trade_id": trade.ID, "envelope_id": env.ID}); err != nil {
		return domain.InternalErr(err.Error())
	}
	return nil
}

// SweepExpired closes open offers whose expiry has passed, on each side by
// itself. It never touches a payment in escrow: that is resolved only by the
// seller colony, never by a local timer. It returns the number of records closed.
func (s *Service) SweepExpired() (int, error) {
	now := domain.NowFn()
	due := func(t *domain.Trade) bool {
		return (t.Status == domain.StatusOffered || t.Status == domain.StatusReceived) && isExpired(t, now)
	}
	// PostgreSQL: find due offers by index instead of scanning every trade.
	sc := storage.Scope{}
	if s.store.IsPostgres() {
		ids, err := s.store.DueTradeIDs(now, 200)
		if err != nil || len(ids) == 0 {
			return 0, err
		}
		sc = storage.Scope{Trades: ids}
	}
	n, err := storage.StoreReadScoped(s.store, sc, func(state *domain.AppState) (int, error) {
		c := 0
		for _, t := range state.Trades {
			if due(t) {
				c++
			}
		}
		return c, nil
	})
	if err != nil || n == 0 {
		return 0, err
	}
	return storage.StoreUpdateScoped(s.store, sc, func(state *domain.AppState) (int, error) {
		c := 0
		for _, t := range state.Trades {
			colony := state.Colonies[t.ColonyID]
			if !due(t) || colony == nil {
				continue
			}
			if err := domain.AdvanceTrade(t, domain.StatusExpired); err != nil {
				return 0, err
			}
			if err := appendLedger(colony, "trade_offer_expired", "", map[string]any{"trade_id": t.ID, "expires_at": t.ExpiresAt}); err != nil {
				return 0, domain.InternalErr(err.Error())
			}
			c++
		}
		return c, nil
	})
}

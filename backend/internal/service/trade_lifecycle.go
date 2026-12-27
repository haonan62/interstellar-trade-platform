package service

import (
	"errors"
	"maps"
	"slices"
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
	return t.Status == domain.StatusOffered || t.Status == domain.StatusAccepted || (t.Status == domain.StatusExpired && t.GoodsLocked)
}

// CancelTrade has two meanings, depending on whose record it is:
//   - seller, offer still open: withdraw it and tell the buyer colony;
//   - seller, offer expired but its goods still locked: release them, and refund
//     an acceptance that arrives later;
//   - buyer, payment in escrow: ask the seller colony for a refund. The buyer is
//     NOT refunded here; only a signed refund does that. Calling it again repeats
//     the request, which is safe.
//
// colonyID is only needed by a super_admin when both are possible.
func (s *Service) CancelTrade(token, tradeID, colonyID string, signed *domain.SignedText) (domain.TradeView, error) {
	colonyID, err := s.tradeColony(token, tradeID, colonyID, isCancellable)
	if err != nil {
		return domain.TradeView{}, err
	}
	return updateColony(s, token, colonyID, storage.Scope{Trades: []string{tradeID}, Stock: true}, func(state *domain.AppState, actor *domain.User, colony *domain.Colony) (domain.TradeView, error) {
		if !domain.HasRole(actor, "super_admin") && !domain.HasRole(actor, "trader") {
			return domain.TradeView{}, domain.Forbidden("trader role is required")
		}
		trade := state.Trade(colony.ID, tradeID)
		if trade == nil || !isCancellable(trade) { // changed since the lookup
			return domain.TradeView{}, domain.Conflict("this trade can no longer be cancelled")
		}
		var err error
		if trade.Side() == domain.SideSeller {
			if signed != nil {
				return domain.TradeView{}, domain.BadRequest("withdrawing an offer is signed by the colony, not by the user")
			}
			err = withdrawOffer(actor, colony, trade)
		} else {
			err = requestCancel(actor, colony, trade, state.Users[trade.BuyerUserID], signed)
		}
		if err != nil {
			return domain.TradeView{}, err
		}
		return toTradeView(trade), nil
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
	expired := trade.Status == domain.StatusExpired
	if err := domain.AdvanceTrade(trade, domain.StatusWithdrawn); err != nil {
		return err
	}
	details := map[string]any{"trade_id": trade.ID}
	if !expired { // nobody can accept an expired offer any more, so there is nothing to tell
		colony.Outbox = append(colony.Outbox, env)
		details["envelope_id"] = env.ID
	}
	if err := appendLedger(colony, "trade_offer_withdrawn", actor.ID, details); err != nil {
		return domain.InternalErr(err.Error())
	}
	return releaseGoods(colony, trade, actor.ID)
}

// DraftCancel returns the text to sign for asking the seller colony to cancel.
func (s *Service) DraftCancel(token, tradeID, colonyID string) (DraftText, error) {
	colonyID, err := s.tradeColony(token, tradeID, colonyID, isCancellable)
	if err != nil {
		return DraftText{}, err
	}
	return readColony(s, token, colonyID, storage.Scope{Trades: []string{tradeID}}, func(state *domain.AppState, actor *domain.User, colony *domain.Colony) (DraftText, error) {
		trade := state.Trade(colony.ID, tradeID)
		if trade == nil || !isCancellable(trade) || trade.Side() == domain.SideSeller {
			return DraftText{}, domain.Conflict("this trade needs no signed cancellation")
		}
		if actor.ID != trade.BuyerUserID && !domain.HasRole(actor, "super_admin") {
			return DraftText{}, domain.Forbidden("only the buyer can request cancellation of an acceptance")
		}
		return draft(cancelTerms(trade, domain.NowFn()))
	})
}

func cancelTerms(t *domain.Trade, at time.Time) *domain.CancelPayload {
	return &domain.CancelPayload{TradeID: t.ID, SellerColonyID: t.SellerColonyID, BuyerUserID: t.BuyerUserID, BuyerColonyID: t.BuyerColonyID, RequestedAt: at.UTC().Format(time.RFC3339)}
}

func requestCancel(actor *domain.User, colony *domain.Colony, trade *domain.Trade, buyer *domain.User, signed *domain.SignedText) error {
	if buyer == nil {
		return domain.NotFound("buyer not found")
	}
	if actor.ID != buyer.ID && !domain.HasRole(actor, "super_admin") {
		return domain.Forbidden("only the buyer can request cancellation of an acceptance")
	}
	at := domain.NowFn()
	if signed != nil {
		var p domain.CancelPayload
		err := domain.ParseTerms(signed.Text, &p)
		if err == nil {
			at, err = signingTime(p.RequestedAt)
		}
		if err != nil {
			return err
		}
	}
	signed, err := userSignature(actor, buyer, cancelTerms(trade, at), signed)
	if err != nil {
		return err
	}
	env, err := newEnvelope(colony, "cancel_request", trade.SellerColonyID, domain.CancelPayload{TradeID: trade.ID, Signed: signed}, domain.NowUTC())
	if err != nil {
		return err
	}
	// The request also proves the debit, so it replaces an acceptance that is not
	// confirmed yet. If the acceptance did arrive, the seller colony has answered
	// it and ignores the request; otherwise it decides a refund.
	unqueue(colony, trade.ID, "acceptance", "cancel_request")
	colony.Outbox = append(colony.Outbox, env)
	trade.CancelEnvelopeID = env.ID
	if err := appendLedger(colony, "trade_cancel_requested", actor.ID, map[string]any{"trade_id": trade.ID, "envelope_id": env.ID}); err != nil {
		return domain.InternalErr(err.Error())
	}
	return nil
}

// SweepExpired closes open offers whose expiry has passed, on each side by
// itself. It never touches a payment in escrow: that is resolved only by the
// seller colony, never by a local timer. Goods of an expired offer are released
// once no acceptance can be credited any more. It returns the number of records
// changed.
func (s *Service) SweepExpired() (int, error) {
	now := domain.NowFn()
	due := func(t *domain.Trade) bool {
		return ((t.Status == domain.StatusOffered || t.Status == domain.StatusReceived) && isExpired(t, now)) || goodsOverdue(t, now)
	}
	open, err := s.dueTrades(now, due)
	if err != nil {
		return 0, err
	}
	// One transaction per colony, so trouble in one does not stop the others.
	n, errs := 0, []error{}
	for _, colonyID := range slices.Sorted(maps.Keys(open)) {
		c, err := s.sweepColony(colonyID, open[colonyID], due)
		n += c
		errs = append(errs, err)
	}
	return n, errors.Join(errs...)
}

// dueTrades lists trade IDs per colony. PostgreSQL uses an index for it.
func (s *Service) dueTrades(now time.Time, due func(*domain.Trade) bool) (map[string][]string, error) {
	if s.store.IsPostgres() {
		return s.store.DueTrades(now, 200)
	}
	return storage.StoreReadScoped(s.store, storage.Scope{}, func(state *domain.AppState) (map[string][]string, error) {
		out := map[string][]string{}
		for _, t := range state.Trades {
			if due(t) {
				out[t.ColonyID] = append(out[t.ColonyID], t.ID)
			}
		}
		return out, nil
	})
}

func (s *Service) sweepColony(colonyID string, tradeIDs []string, due func(*domain.Trade) bool) (int, error) {
	return storage.StoreUpdateScoped(s.store, storage.Scope{Colony: colonyID, Trades: tradeIDs, Stock: true}, func(state *domain.AppState) (int, error) {
		n, colony := 0, state.Colonies[colonyID]
		for _, t := range state.Trades {
			if colony == nil || !due(t) {
				continue
			}
			if t.Status == domain.StatusExpired { // only its goods are due
				if err := releaseGoods(colony, t, ""); err != nil {
					return 0, err
				}
				n++
				continue
			}
			if err := domain.AdvanceTrade(t, domain.StatusExpired); err != nil {
				return 0, err
			}
			unqueue(colony, t.ID, "offer") // no use sending it any more
			if err := appendLedger(colony, "trade_offer_expired", "", map[string]any{"trade_id": t.ID, "expires_at": t.ExpiresAt}); err != nil {
				return 0, domain.InternalErr(err.Error())
			}
			n++
		}
		return n, nil
	})
}

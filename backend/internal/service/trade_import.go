package service

import (
	"encoding/json"
	"strings"

	"interstellar-trade-platform/backend/internal/domain"
)

// holdError says that a verified message does not fit this colony's records.
// Nothing was changed; the message is kept and retried, see holdMessage.
type holdError struct{ reason string }

func (e *holdError) Error() string { return e.reason }

func hold(reason string) error { return &holdError{reason: reason} }

func holdUnlessKnown(t *domain.Trade) error {
	if t == nil {
		return hold("this colony has no record of the trade")
	}
	return nil
}

func envelopeTradeID(env *domain.Envelope) string {
	var p struct {
		TradeID string `json:"trade_id"`
	}
	_ = json.Unmarshal(env.Payload, &p)
	return p.TradeID
}

// importEnvelope applies one verified envelope to target's own records.
// applied=false means the trade had already passed this step and nothing was
// changed. Messages about keys, payments and statements have no trade. A holdError also means that nothing was changed.
func importEnvelope(state *domain.AppState, sourceID string, target *domain.Colony, env *domain.Envelope) (trade *domain.Trade, applied bool, err error) {
	switch env.Type {
	case "offer":
		return importOffer(state, sourceID, target, env)
	case "offer_withdrawn":
		return importWithdrawal(state, sourceID, target, env)
	case "offer_rejected":
		return importRejection(state, sourceID, target, env)
	case "acceptance":
		return importAcceptance(state, sourceID, target, env)
	case "settlement":
		return importSettlement(state, sourceID, target, env)
	case "cancel_request":
		return importCancel(state, sourceID, target, env)
	case "refund":
		return importRefund(state, sourceID, target, env)
	case "key_change":
		applied, err = importKeyChange(target, sourceID, env)
		return nil, applied, err
	case "key_confirmed":
		applied, err = importKeyConfirmed(target, sourceID, env)
		return nil, applied, err
	case "payment_recorded":
		applied, err = importPayment(target, sourceID, env)
		return nil, applied, err
	case "statement":
		applied, err = importStatement(target, sourceID, env)
		return nil, applied, err
	default:
		return nil, false, domain.BadRequest("unsupported envelope type")
	}
}

// ---- on the buyer colony ----

func importOffer(state *domain.AppState, sourceID string, target *domain.Colony, env *domain.Envelope) (*domain.Trade, bool, error) {
	p, err := readOffer(env)
	if err != nil {
		return nil, false, err
	}
	if p.TradeID == "" || p.SellerColonyID != sourceID || p.BuyerColonyID != target.ID {
		return nil, false, domain.BadRequest("offer colonies do not match envelope route")
	}
	if !domain.ValidAmount(p.Price) || strings.TrimSpace(p.Asset) == "" {
		return nil, false, domain.BadRequest("offer has invalid asset or price")
	}
	signable := domain.OfferUserSignable{TradeID: p.TradeID, Asset: p.Asset, Price: p.Price, SellerUserID: p.SellerUserID, SellerColonyID: p.SellerColonyID, BuyerUserID: p.BuyerUserID, BuyerColonyID: p.BuyerColonyID, CreatedAt: p.CreatedAt, ExpiresAt: p.ExpiresAt, SettleBy: p.SettleBy, BuyerUsername: p.BuyerUsername}
	if p.Goods != nil {
		if err := p.Goods.Valid(); err != nil {
			return nil, false, err
		}
	}
	if err := verifyPeerUser(state, p.SellerUserID, sourceID, p.Signed, p.SellerPublicKey, signable, p.SellerSignature); err != nil {
		return nil, false, err
	}
	if t := state.Trade(target.ID, p.TradeID); t != nil {
		if t.ExpiresAt != p.ExpiresAt || t.SettleBy != p.SettleBy || t.Asset != p.Asset || !domain.SameGoods(t.Goods, p.Goods) || t.Price != p.Price || t.SellerUserID != p.SellerUserID || t.SellerColonyID != p.SellerColonyID || t.BuyerColonyID != p.BuyerColonyID ||
			t.BuyerUsername != p.BuyerUsername || (p.BuyerUserID != "" && t.BuyerUserID != p.BuyerUserID) {
			return nil, false, domain.BadRequest("offer does not match existing trade")
		}
		return t, false, nil
	}
	trade := &domain.Trade{ID: p.TradeID, ColonyID: target.ID, Asset: p.Asset, Goods: p.Goods, Price: p.Price, SellerUserID: p.SellerUserID, SellerName: p.SellerName, SellerColonyID: sourceID, SellerColonyName: peerName(target, sourceID), BuyerUserID: p.BuyerUserID, BuyerUsername: p.BuyerUsername, BuyerColonyID: target.ID, BuyerColonyName: target.Name, CreatedAt: p.CreatedAt, ExpiresAt: p.ExpiresAt, SettleBy: p.SettleBy, SellerSignature: p.SellerSignature, SignedOffer: p.Signed, OfferEnvelopeID: env.ID, Status: domain.StatusReceived}
	buyer := state.Users[p.BuyerUserID]
	if p.BuyerUserID == "" {
		buyer = findUserByUsername(state, NormalizeUsername(p.BuyerUsername))
	}
	if buyer == nil || buyer.ColonyID != target.ID || !buyer.Active {
		return rejectOffer(state, target, trade, "no such buyer in this colony")
	}
	if reason := misfit(target, p.Goods); reason != "" {
		return rejectOffer(state, target, trade, reason)
	}
	trade.BuyerUserID, trade.BuyerName = buyer.ID, buyer.DisplayName
	state.AddTrade(trade)
	if err := appendLedger(target, "trade_offer_imported", buyer.ID, map[string]any{"trade_id": trade.ID, "from_colony_id": sourceID, "offer_envelope_id": env.ID}); err != nil {
		return nil, false, domain.InternalErr(err.Error())
	}
	return trade, true, nil
}

// rejectOffer answers an offer that nobody here can accept. The
// record stays so that a repeated offer or its withdrawal is recognised.
func rejectOffer(state *domain.AppState, target *domain.Colony, trade *domain.Trade, reason string) (*domain.Trade, bool, error) {
	now := domain.NowUTC()
	env, err := newEnvelope(target, "offer_rejected", trade.SellerColonyID, domain.OfferRejectedPayload{TradeID: trade.ID, SellerColonyID: trade.SellerColonyID, BuyerColonyID: target.ID, Reason: reason, RejectedAt: now}, now)
	if err != nil {
		return nil, false, err
	}
	trade.Status, trade.Reason = domain.StatusRejected, reason
	state.AddTrade(trade)
	target.Outbox = append(target.Outbox, env)
	if err := appendLedger(target, "trade_offer_rejected", "", map[string]any{"trade_id": trade.ID, "from_colony_id": trade.SellerColonyID, "reason": reason, "envelope_id": env.ID}); err != nil {
		return nil, false, domain.InternalErr(err.Error())
	}
	return trade, true, nil
}

func importWithdrawal(state *domain.AppState, sourceID string, target *domain.Colony, env *domain.Envelope) (*domain.Trade, bool, error) {
	var p domain.OfferWithdrawnPayload
	if err := json.Unmarshal(env.Payload, &p); err != nil {
		return nil, false, domain.BadRequest("invalid offer_withdrawn payload")
	}
	if p.TradeID == "" || p.SellerColonyID != sourceID || p.BuyerColonyID != target.ID {
		return nil, false, domain.BadRequest("offer_withdrawn colonies do not match envelope route")
	}
	trade := state.Trade(target.ID, p.TradeID)
	if err := holdUnlessKnown(trade); err != nil {
		return nil, false, err
	}
	if trade.SellerColonyID != sourceID {
		return nil, false, domain.BadRequest("offer_withdrawn does not match trade")
	}
	if trade.Status != domain.StatusReceived {
		// If the buyer was faster, their acceptance is on its way and the seller
		// colony answers it with a refund.
		return trade, false, nil
	}
	if err := domain.AdvanceTrade(trade, domain.StatusWithdrawn); err != nil {
		return nil, false, err
	}
	if err := appendLedger(target, "trade_offer_withdrawn", "", map[string]any{"trade_id": trade.ID, "envelope_id": env.ID}); err != nil {
		return nil, false, domain.InternalErr(err.Error())
	}
	return trade, true, nil
}

func importSettlement(state *domain.AppState, sourceID string, target *domain.Colony, env *domain.Envelope) (*domain.Trade, bool, error) {
	var p domain.SettlementPayload
	if err := json.Unmarshal(env.Payload, &p); err != nil {
		return nil, false, domain.BadRequest("invalid settlement payload")
	}
	trade := state.Trade(target.ID, p.TradeID)
	if err := holdUnlessKnown(trade); err != nil {
		return nil, false, err
	}
	if p.SellerColonyID != sourceID || p.AcceptedFromColony != target.ID || p.SellerUserID != trade.SellerUserID ||
		trade.BuyerColonyID != target.ID || trade.SellerColonyID != sourceID || trade.Price != p.CreditAmount {
		return nil, false, domain.BadRequest("settlement payload does not match trade")
	}
	switch trade.Status {
	case domain.StatusAccepted:
	case domain.StatusSettled:
		return trade, false, nil
	default:
		return nil, false, hold("the seller colony says it was paid, but here the trade is " + trade.Status)
	}
	newObligations, err := domain.AddChecked(target.NetObligations[sourceID], trade.Price)
	if err != nil {
		return nil, false, err
	}
	if err := domain.AdvanceTrade(trade, domain.StatusSettled); err != nil {
		return nil, false, err
	}
	// The payment leaves this colony's escrow and becomes a debt to the seller's
	// colony, which recorded the matching claim when it credited the seller.
	target.NetObligations[sourceID] = newObligations
	target.Dealings(sourceID).Obligations++
	trade.SettledAt = p.SettledAt
	trade.CompletedAt = domain.NowUTC()
	trade.SettlementEnvelopeID = env.ID
	if err := appendLedger(target, "trade_completed", trade.BuyerUserID, map[string]any{"trade_id": trade.ID, "settlement_envelope_id": env.ID, "completed_at": trade.CompletedAt}); err != nil {
		return nil, false, domain.InternalErr(err.Error())
	}
	if err := receiveGoods(target, trade); err != nil {
		return nil, false, err
	}
	return trade, true, nil
}

// importRefund returns the payment from escrow to the buyer. If a force refund
// already repaid the buyer with new money, that money is cancelled instead.
func importRefund(state *domain.AppState, sourceID string, target *domain.Colony, env *domain.Envelope) (*domain.Trade, bool, error) {
	var p domain.RefundPayload
	if err := json.Unmarshal(env.Payload, &p); err != nil {
		return nil, false, domain.BadRequest("invalid refund payload")
	}
	trade := state.Trade(target.ID, p.TradeID)
	if err := holdUnlessKnown(trade); err != nil {
		return nil, false, err
	}
	if p.SellerColonyID != sourceID || p.BuyerColonyID != target.ID || trade.SellerColonyID != sourceID || trade.BuyerColonyID != target.ID ||
		trade.BuyerUserID != p.BuyerUserID || trade.Price != p.RefundAmount {
		return nil, false, domain.BadRequest("refund payload does not match trade")
	}
	switch trade.Status {
	case domain.StatusAccepted:
	case domain.StatusRefunded:
		return trade, false, nil
	default:
		return nil, false, hold("the seller colony refunds a payment, but here the trade is " + trade.Status)
	}
	acc := target.Accounts[trade.BuyerUserID]
	if acc == nil {
		return nil, false, domain.NotFound("buyer account not found")
	}
	newBalance, err := domain.AddChecked(acc.Balance, trade.Price)
	if err != nil {
		return nil, false, err
	}
	if err := domain.AdvanceTrade(trade, domain.StatusRefunded); err != nil {
		return nil, false, err
	}
	trade.RefundedAt, trade.RefundEnvelopeID, trade.Reason = domain.NowUTC(), env.ID, p.Reason
	entry, details := "trade_refunded", map[string]any{"trade_id": trade.ID, "refund_envelope_id": env.ID}
	if trade.ForceRefundedAt == "" {
		acc.Balance = newBalance
		details["refund_amount"], details["new_balance"] = trade.Price, newBalance
	} else {
		target.MintedTotal -= trade.Price
		entry = "mint_cancelled"
		details["amount"], details["minted_total"] = trade.Price, target.MintedTotal
	}
	if err := appendLedger(target, entry, trade.BuyerUserID, details); err != nil {
		return nil, false, domain.InternalErr(err.Error())
	}
	return trade, true, nil
}

// ---- on the seller colony ----

func importRejection(state *domain.AppState, sourceID string, target *domain.Colony, env *domain.Envelope) (*domain.Trade, bool, error) {
	var p domain.OfferRejectedPayload
	if err := json.Unmarshal(env.Payload, &p); err != nil {
		return nil, false, domain.BadRequest("invalid offer_rejected payload")
	}
	if p.TradeID == "" || p.BuyerColonyID != sourceID || p.SellerColonyID != target.ID {
		return nil, false, domain.BadRequest("offer_rejected colonies do not match envelope route")
	}
	trade := state.Trade(target.ID, p.TradeID)
	if err := holdUnlessKnown(trade); err != nil {
		return nil, false, err
	}
	if trade.BuyerColonyID != sourceID {
		return nil, false, domain.BadRequest("offer_rejected does not match trade")
	}
	if trade.Status == domain.StatusExpired && trade.GoodsLocked { // nobody accepted it
		trade.Reason = p.Reason
		return trade, true, releaseGoods(target, trade, "")
	}
	if trade.Status != domain.StatusOffered {
		return trade, false, nil
	}
	if err := domain.AdvanceTrade(trade, domain.StatusRejected); err != nil {
		return nil, false, err
	}
	trade.Reason = p.Reason
	if err := appendLedger(target, "trade_offer_rejected", trade.SellerUserID, map[string]any{"trade_id": trade.ID, "reason": p.Reason, "envelope_id": env.ID}); err != nil {
		return nil, false, domain.InternalErr(err.Error())
	}
	return trade, true, releaseGoods(target, trade, "")
}

// matchBuyer checks a buyer's message against the seller colony's record.
func matchBuyer(trade *domain.Trade, target *domain.Colony, sourceID, buyerUserID string) error {
	if trade.SellerColonyID != target.ID || trade.BuyerColonyID != sourceID || (trade.BuyerUserID != "" && trade.BuyerUserID != buyerUserID) {
		return domain.BadRequest("message does not match trade")
	}
	return nil
}

func importAcceptance(state *domain.AppState, sourceID string, target *domain.Colony, env *domain.Envelope) (*domain.Trade, bool, error) {
	p, err := readAcceptance(env)
	if err != nil {
		return nil, false, err
	}
	if p.BuyerColonyID != sourceID {
		return nil, false, domain.BadRequest("acceptance buyer colony does not match envelope source")
	}
	signable := domain.AcceptanceUserSignable{TradeID: p.TradeID, BuyerUserID: p.BuyerUserID, BuyerColonyID: p.BuyerColonyID, DebitAmount: p.DebitAmount, AcceptedAt: p.AcceptedAt}
	if err := verifyPeerUser(state, p.BuyerUserID, sourceID, p.Signed, p.BuyerPublicKey, signable, p.BuyerSignature); err != nil {
		return nil, false, err
	}
	trade := state.Trade(target.ID, p.TradeID)
	if err := holdUnlessKnown(trade); err != nil {
		return nil, false, err
	}
	if err := matchBuyer(trade, target, sourceID, p.BuyerUserID); err != nil {
		return nil, false, err
	}
	if p.Signed != nil && (p.SellerColonyID != target.ID || p.OfferSHA256 != trade.SignedOffer.SHA256()) {
		return nil, false, domain.BadRequest("the buyer accepted other terms than the seller offered")
	}
	if trade.Price != p.DebitAmount {
		return nil, false, domain.BadRequest("acceptance payload does not match trade")
	}
	// The signed acceptance is the evidence that the buyer was debited, so every
	// path below either credits the seller or refunds the buyer.
	refund := ""
	switch trade.Status {
	case domain.StatusOffered, domain.StatusExpired:
		late, err := acceptedAfterExpiry(trade, p.AcceptedAt)
		if err != nil {
			return nil, false, err
		}
		switch {
		case late:
			refund = "accepted after the offer expired"
		case pastSettleBy(trade, domain.NowFn()):
			refund = "acceptance arrived after the settle-by date"
		case target.TrustedColonies[sourceID] == "": // take on no new claims against this peer
			refund = "trust was revoked before the acceptance arrived"
		case !target.AllowsCredit(sourceID, trade.Price):
			refund = "credit limit reached"
		case trade.Goods != nil && !trade.GoodsLocked:
			refund = "the goods were released before the acceptance arrived"
		}
	case domain.StatusWithdrawn, domain.StatusRejected:
		refund = "offer was " + trade.Status + " before the acceptance arrived"
	default:
		return trade, false, nil // already credited or refunded
	}
	if refund != "" {
		return decideRefund(sourceID, target, trade, env, p.BuyerUserID, refund)
	}
	sellerAcc := target.Accounts[trade.SellerUserID]
	if sellerAcc == nil {
		return nil, false, domain.NotFound("seller account not found")
	}
	// Validate everything that can fail BEFORE changing anything.
	newBalance, err := domain.AddChecked(sellerAcc.Balance, trade.Price)
	if err != nil {
		return nil, false, err
	}
	newClaims, err := domain.AddChecked(target.NetClaims[sourceID], trade.Price)
	if err != nil {
		return nil, false, err
	}
	settledAt := domain.NowUTC()
	settlement, err := newEnvelope(target, "settlement", sourceID, domain.SettlementPayload{TradeID: trade.ID, SellerUserID: trade.SellerUserID, SellerColonyID: target.ID, CreditAmount: trade.Price, AcceptedFromColony: sourceID, SettledAt: settledAt}, settledAt)
	if err != nil {
		return nil, false, err
	}
	if err := domain.AdvanceTrade(trade, domain.StatusCredited); err != nil {
		return nil, false, err
	}
	sellerAcc.Balance = newBalance
	target.NetClaims[sourceID] = newClaims
	target.Dealings(sourceID).Claims++
	trade.BuyerUserID = p.BuyerUserID
	if p.BuyerName != "" {
		trade.BuyerName = p.BuyerName
	}
	trade.AcceptedAt = p.AcceptedAt
	trade.AcceptanceEnvelopeID = env.ID
	trade.BuyerSignature, trade.SignedAcceptance = p.BuyerSignature, p.Signed
	trade.SettledAt = settledAt
	trade.SettlementEnvelopeID = settlement.ID
	target.Outbox = append(target.Outbox, settlement)
	if err := appendLedger(target, "trade_acceptance_imported", trade.SellerUserID, map[string]any{"trade_id": trade.ID, "acceptance_envelope_id": env.ID, "credited_amount": trade.Price, "new_balance": sellerAcc.Balance, "settlement_envelope_id": settlement.ID}); err != nil {
		return nil, false, domain.InternalErr(err.Error())
	}
	return trade, true, sendGoods(target, trade)
}

// importCancel: a cancel request is only signed after the buyer was debited, so
// unless the seller colony already credited the payment it decides a refund. The
// acceptance itself may still be on its way or lost.
func importCancel(state *domain.AppState, sourceID string, target *domain.Colony, env *domain.Envelope) (*domain.Trade, bool, error) {
	p, err := readCancel(env)
	if err != nil {
		return nil, false, err
	}
	if p.BuyerColonyID != sourceID {
		return nil, false, domain.BadRequest("cancel buyer colony does not match envelope source")
	}
	signable := domain.CancelUserSignable{TradeID: p.TradeID, BuyerUserID: p.BuyerUserID, BuyerColonyID: p.BuyerColonyID, RequestedAt: p.RequestedAt}
	if err := verifyPeerUser(state, p.BuyerUserID, sourceID, p.Signed, p.BuyerPublicKey, signable, p.BuyerSignature); err != nil {
		return nil, false, err
	}
	trade := state.Trade(target.ID, p.TradeID)
	if err := holdUnlessKnown(trade); err != nil {
		return nil, false, err
	}
	if err := matchBuyer(trade, target, sourceID, p.BuyerUserID); err != nil {
		return nil, false, err
	}
	if p.Signed != nil && p.SellerColonyID != target.ID {
		return nil, false, domain.BadRequest("the cancel request is for another colony")
	}
	if trade.Status == domain.StatusCredited || trade.Status == domain.StatusRefundDecided {
		return trade, false, nil
	}
	return decideRefund(sourceID, target, trade, env, p.BuyerUserID, "cancelled by the buyer before the payment was credited")
}

// decideRefund records the seller colony's decision NOT to credit the seller and
// queues a signed refund. Locked goods go back to the seller. No balance changes
// here: the buyer colony still holds the payment and returns it when it imports
// the refund.
func decideRefund(sourceID string, target *domain.Colony, trade *domain.Trade, trigger *domain.Envelope, buyerUserID, reason string) (*domain.Trade, bool, error) {
	decidedAt := domain.NowUTC()
	env, err := newEnvelope(target, "refund", sourceID, domain.RefundPayload{TradeID: trade.ID, BuyerUserID: buyerUserID, BuyerColonyID: sourceID, SellerColonyID: target.ID, RefundAmount: trade.Price, Reason: reason, DecidedAt: decidedAt}, decidedAt)
	if err != nil {
		return nil, false, err
	}
	if err := domain.AdvanceTrade(trade, domain.StatusRefundDecided); err != nil {
		return nil, false, err
	}
	switch trigger.Type {
	case "cancel_request":
		trade.CancelEnvelopeID = trigger.ID
	case "acceptance":
		trade.AcceptanceEnvelopeID = trigger.ID
	}
	trade.BuyerUserID, trade.RefundEnvelopeID, trade.Reason = buyerUserID, env.ID, reason
	target.Outbox = append(target.Outbox, env)
	if err := appendLedger(target, "trade_refund_decided", trade.SellerUserID, map[string]any{"trade_id": trade.ID, "trigger_envelope_id": trigger.ID, "refund_envelope_id": env.ID, "reason": reason}); err != nil {
		return nil, false, domain.InternalErr(err.Error())
	}
	return trade, true, releaseGoods(target, trade, "")
}

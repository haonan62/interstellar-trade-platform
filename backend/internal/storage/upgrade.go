package storage

import (
	"fmt"

	"interstellar-trade-platform/backend/internal/domain"
)

// upgradeState applies one-time corrections to a state file. PostgreSQL does the
// same with migrations 003 to 005.
func upgradeState(s *domain.AppState) error {
	if s.Meta.BooksVersion < 1 {
		// Remove obligations that the seller colony recorded for settlements the
		// buyer colony has not imported yet; the import records them now.
		for _, t := range s.Trades {
			if c := s.Colonies[t.BuyerColonyID]; c != nil && t.Status == "settlement_pending_export" {
				c.NetObligations[t.SellerColonyID] -= t.Price
			}
		}
	}
	if s.Meta.BooksVersion < 2 {
		if err := splitTrades(s); err != nil {
			return err
		}
		for _, c := range s.Colonies { // username@colony needs a name for every peer
			for id := range c.TrustedColonies {
				if p := s.Colonies[id]; p != nil && c.PeerNames[id] == "" {
					c.PeerNames[id] = p.Name
				}
			}
		}
	}
	if s.Meta.BooksVersion < 3 {
		domain.CountDealings(s)
	}
	s.Meta.BooksVersion = max(s.Meta.BooksVersion, domain.CurrentBooksVersion)
	return nil
}

// splitTrades turns every shared trade into one record per colony on this
// server. What only the other side knew at that point is dropped.
func splitTrades(s *domain.AppState) error {
	shared := s.Trades
	s.Trades = map[string]*domain.Trade{}
	for id, t := range shared {
		seller, buyer := *t, *t
		seller.ColonyID, buyer.ColonyID = t.SellerColonyID, t.BuyerColonyID
		seller.CompletedAt, seller.RefundedAt = "", ""
		switch t.Status {
		case "offer_pending_export", "offer_received":
			seller.Status, buyer.Status = domain.StatusOffered, domain.StatusReceived
		case "acceptance_pending_export":
			seller.Status, buyer.Status = domain.StatusOffered, domain.StatusAccepted
			seller.AcceptedAt, seller.AcceptanceEnvelopeID, seller.BuyerSignature, seller.CancelEnvelopeID = "", "", "", ""
		case "settlement_pending_export", "refund_pending_export":
			seller.Status, buyer.Status = domain.StatusCredited, domain.StatusAccepted
			if t.Status == "refund_pending_export" {
				seller.Status = domain.StatusRefundDecided
			}
			buyer.SettledAt, buyer.SettlementEnvelopeID, buyer.RefundEnvelopeID = "", "", ""
		case "completed":
			seller.Status, buyer.Status = domain.StatusCredited, domain.StatusSettled
		case "refunded":
			// Also stops an acceptance still in transit from being credited after
			// a force refund.
			seller.Status, buyer.Status = domain.StatusRefundDecided, domain.StatusRefunded
		case "cancelled":
			seller.Status, buyer.Status = domain.StatusWithdrawn, domain.StatusWithdrawn
		case "expired":
			seller.Status, buyer.Status = domain.StatusExpired, domain.StatusExpired
		default:
			return fmt.Errorf("trade %s has unknown status %q", id, t.Status)
		}
		buyerColony := s.Colonies[t.BuyerColonyID]
		neverImported := t.Status == "offer_pending_export" ||
			((t.Status == "cancelled" || t.Status == "expired") && buyerColony != nil && !buyerColony.ProcessedEnvelopes[t.OfferEnvelopeID])
		for _, r := range []*domain.Trade{&seller, &buyer} {
			if s.Colonies[r.ColonyID] == nil || (r == &buyer && neverImported) {
				continue
			}
			if u := s.Users[t.SellerUserID]; u != nil {
				r.SellerName = u.DisplayName
			}
			if u := s.Users[t.BuyerUserID]; u != nil {
				r.BuyerName = u.DisplayName
			}
			if c := s.Colonies[t.SellerColonyID]; c != nil {
				r.SellerColonyName = c.Name
			}
			if c := s.Colonies[t.BuyerColonyID]; c != nil {
				r.BuyerColonyName = c.Name
			}
			s.AddTrade(r)
		}
	}
	return nil
}

package service

import (
	"encoding/json"

	"interstellar-trade-platform/backend/internal/domain"
)

// Reading what a user signed. In a message with a signed text, every signed value
// comes from that text; the same field next to it is overwritten. Only names for
// display stay unsigned. Messages without one are from before signed texts, and
// are checked by verifyPeerUser as they were then. Nothing here checks a signature.

func readOffer(env *domain.Envelope) (domain.OfferPayload, error) {
	var p domain.OfferPayload
	if err := json.Unmarshal(env.Payload, &p); err != nil {
		return p, domain.BadRequest("invalid offer payload")
	}
	err := readSigned(p.Signed, &p, &p.TradeID)
	if p.Goods != nil {
		p.Asset = p.Goods.Label()
	}
	return p, err
}

func readAcceptance(env *domain.Envelope) (domain.AcceptancePayload, error) {
	var p domain.AcceptancePayload
	if err := json.Unmarshal(env.Payload, &p); err != nil {
		return p, domain.BadRequest("invalid acceptance payload")
	}
	err := readSigned(p.Signed, &p, &p.TradeID)
	return p, err
}

func readCancel(env *domain.Envelope) (domain.CancelPayload, error) {
	var p domain.CancelPayload
	if err := json.Unmarshal(env.Payload, &p); err != nil {
		return p, domain.BadRequest("invalid cancel payload")
	}
	err := readSigned(p.Signed, &p, &p.TradeID)
	return p, err
}

// readSigned replaces the values in terms by the signed ones. The trade ID next to
// the text must be the same: other code goes by it, see envelopeTradeID.
func readSigned(s *domain.SignedText, terms domain.SignedTerms, tradeID *string) error {
	if s == nil {
		return nil
	}
	id := *tradeID
	if err := domain.ParseTerms(s.Text, terms); err != nil {
		return err
	}
	if *tradeID != id {
		return domain.BadRequest("the signed text is about another trade")
	}
	return nil
}

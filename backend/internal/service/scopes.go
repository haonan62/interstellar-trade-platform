package service

import (
	"interstellar-trade-platform/backend/internal/domain"
	"interstellar-trade-platform/backend/internal/storage"
)

// messageScope derives the rows that importing messages touches from the messages: the
// envelope IDs (idempotency lookups) and every trade and user the payloads name.
// Only those of the importing colony are loaded.
func messageScope(messages ...*domain.Envelope) storage.Scope {
	sc := storage.Scope{Stock: true} // a trade may move goods
	for _, env := range messages {
		if env == nil {
			continue
		}
		sc.EnvelopeIDs = append(sc.EnvelopeIDs, env.ID)
		if id := envelopeTradeID(env); id != "" {
			sc.Trades = append(sc.Trades, id)
		}
		switch env.Type {
		case "offer":
			p, _ := readOffer(env)
			sc.Users = append(sc.Users, p.SellerUserID, p.BuyerUserID)
			if p.BuyerUsername != "" {
				sc.Usernames = append(sc.Usernames, NormalizeUsername(p.BuyerUsername))
			}
		case "acceptance":
			p, _ := readAcceptance(env)
			sc.Users = append(sc.Users, p.BuyerUserID)
		case "cancel_request":
			p, _ := readCancel(env)
			sc.Users = append(sc.Users, p.BuyerUserID)
		}
	}
	return sc
}

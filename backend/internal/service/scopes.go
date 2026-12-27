package service

import (
	"encoding/json"

	"interstellar-trade-platform/backend/internal/storage"
)

// bundleScope derives the rows an import touches from the bundle itself: the
// two colonies (locked), the envelope IDs (idempotency lookups) and every
// trade/user the payloads reference. The source colony is loaded only for
// display names and to accept older messages; imports do not depend on it.
func bundleScope(token string, req ImportBundleRequest) storage.Scope {
	sc := storage.Scope{Tokens: []string{token}, Colonies: []string{req.ColonyID, req.Bundle.FromColonyID}}
	for _, env := range req.Bundle.Messages {
		if env == nil {
			continue
		}
		sc.EnvelopeIDs = append(sc.EnvelopeIDs, env.ID)
		var p struct {
			TradeID       string `json:"trade_id"`
			SellerUserID  string `json:"seller_user_id"`
			BuyerUserID   string `json:"buyer_user_id"`
			BuyerUsername string `json:"buyer_username"`
		}
		if json.Unmarshal(env.Payload, &p) == nil {
			if p.TradeID != "" {
				sc.Trades = append(sc.Trades, p.TradeID)
			}
			sc.Users = append(sc.Users, p.SellerUserID, p.BuyerUserID)
			if p.BuyerUsername != "" {
				sc.Usernames = append(sc.Usernames, NormalizeUsername(p.BuyerUsername))
			}
		}
	}
	return sc
}

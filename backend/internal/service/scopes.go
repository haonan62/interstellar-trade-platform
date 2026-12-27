package service

import (
	"encoding/json"

	"interstellar-trade-platform/backend/internal/storage"
)

// bundleScope derives the rows an import touches from the bundle itself: the
// envelope IDs (idempotency lookups) and every trade and user the payloads name.
// Only those of the importing colony are loaded.
func bundleScope(req ImportBundleRequest) storage.Scope {
	sc := storage.Scope{}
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

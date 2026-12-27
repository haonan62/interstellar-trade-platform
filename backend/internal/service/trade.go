package service

import (
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"interstellar-trade-platform/backend/internal/domain"
	"interstellar-trade-platform/backend/internal/storage"
)

const (
	DefaultOfferTTL = 7 * 24 * time.Hour
	MinOfferTTL     = 60 * time.Second
	MaxOfferTTL     = 90 * 24 * time.Hour
	// After an offer expires, an acceptance signed in time is still credited
	// for this long; messages between colonies can be slow.
	DefaultSettleWindow = 30 * 24 * time.Hour
	MinSettleWindow     = 60 * time.Second
	MaxSettleWindow     = 10 * 365 * 24 * time.Hour
	// maxAddressNameLen bounds a username this colony cannot check.
	maxAddressNameLen = 100
	// PendingActionTTL is how long a dual-control proposal stays approvable.
	PendingActionTTL = 72 * time.Hour
	// MaxAssetLen (characters) keeps one offer from filling a relay bundle.
	MaxAssetLen = 200
	// MaxBundleBytes bounds an exported bundle. It is half the import body
	// limit, which leaves room for clients that re-indent the JSON.
	MaxBundleBytes = 4 << 20
	// bundleListLimit is how many recent exports are listed for re-download.
	bundleListLimit = 50
)

func (s *Service) CreateOffer(token string, req CreateOfferRequest) (domain.TradeView, error) {
	asset := strings.TrimSpace(req.Asset)
	if asset == "" || !domain.ValidAmount(req.Price) {
		return domain.TradeView{}, domain.BadRequest("asset and a positive price within limits are required")
	}
	if utf8.RuneCountInString(asset) > MaxAssetLen {
		return domain.TradeView{}, domain.BadRequest(fmt.Sprintf("asset must be at most %d characters", MaxAssetLen))
	}
	ttl, err := duration("ttl_seconds", req.TTLSeconds, DefaultOfferTTL, MinOfferTTL, MaxOfferTTL)
	if err != nil {
		return domain.TradeView{}, err
	}
	settle, err := duration("settle_within_seconds", req.SettleWithinSeconds, DefaultSettleWindow, MinSettleWindow, MaxSettleWindow)
	if err != nil {
		return domain.TradeView{}, err
	}
	if (req.BuyerUserID == "") == (strings.TrimSpace(req.BuyerAddress) == "") {
		return domain.TradeView{}, domain.BadRequest("give either buyer_address (username@colony) or buyer_user_id")
	}
	colonyID, buyer, err := s.offerParties(token, req)
	if err != nil {
		return domain.TradeView{}, err
	}
	return updateColony(s, token, colonyID, storage.Scope{Users: []string{req.SellerUserID}}, func(state *domain.AppState, actor *domain.User, colony *domain.Colony) (domain.TradeView, error) {
		seller := state.Users[req.SellerUserID]
		if seller == nil || seller.ColonyID != colony.ID {
			return domain.TradeView{}, domain.NotFound("seller not found")
		}
		if actor.ID != seller.ID && !domain.HasRole(actor, "super_admin") {
			return domain.TradeView{}, domain.Forbidden("only the seller can create this offer")
		}
		if !domain.HasRole(actor, "super_admin") && !domain.HasRole(actor, "trader") {
			return domain.TradeView{}, domain.Forbidden("trader role is required")
		}
		trade := &domain.Trade{ColonyID: colony.ID, Asset: asset, Price: req.Price, SellerUserID: seller.ID, SellerName: seller.DisplayName, SellerColonyID: colony.ID, SellerColonyName: colony.Name, Status: domain.StatusOffered}
		if err := addressBuyer(colony, trade, buyer, req.BuyerAddress); err != nil {
			return domain.TradeView{}, err
		}
		if err := requireTrust(colony, trade.BuyerColonyID); err != nil {
			return domain.TradeView{}, err
		}
		var err error
		if trade.ID, err = domain.NewID("trd"); err != nil {
			return domain.TradeView{}, domain.InternalErr(err.Error())
		}
		expires := domain.NowFn().UTC().Add(ttl)
		trade.CreatedAt = domain.NowUTC()
		trade.ExpiresAt = expires.Format(time.RFC3339)
		trade.SettleBy = expires.Add(settle).Format(time.RFC3339)
		signable := domain.OfferUserSignable{TradeID: trade.ID, Asset: asset, Price: req.Price, SellerUserID: seller.ID, SellerColonyID: colony.ID, BuyerUserID: trade.BuyerUserID, BuyerColonyID: trade.BuyerColonyID, CreatedAt: trade.CreatedAt, ExpiresAt: trade.ExpiresAt, SettleBy: trade.SettleBy, BuyerUsername: trade.BuyerUsername}
		if trade.SellerSignature, err = domain.SignWithPrivateKey(seller.PrivateKey, signable); err != nil {
			return domain.TradeView{}, domain.InternalErr(err.Error())
		}
		payload := domain.OfferPayload{TradeID: trade.ID, Asset: asset, Price: req.Price, SellerUserID: seller.ID, SellerName: seller.DisplayName, SellerColonyID: colony.ID, BuyerUserID: trade.BuyerUserID, BuyerName: trade.BuyerName, BuyerColonyID: trade.BuyerColonyID, CreatedAt: trade.CreatedAt, ExpiresAt: trade.ExpiresAt, SellerSignature: trade.SellerSignature, SellerPublicKey: seller.PublicKey, SettleBy: trade.SettleBy, BuyerUsername: trade.BuyerUsername}
		env, err := newEnvelope(colony, "offer", trade.BuyerColonyID, payload, trade.CreatedAt)
		if err != nil {
			return domain.TradeView{}, err
		}
		trade.OfferEnvelopeID = env.ID
		colony.Outbox = append(colony.Outbox, env)
		state.AddTrade(trade)
		if err := appendLedger(colony, "trade_offer_created", actor.ID, map[string]any{"trade_id": trade.ID, "asset": trade.Asset, "price": trade.Price, "buyer_user_id": trade.BuyerUserID, "buyer_username": trade.BuyerUsername, "buyer_colony_id": trade.BuyerColonyID, "envelope_id": env.ID, "expires_at": trade.ExpiresAt, "settle_by": trade.SettleBy}); err != nil {
			return domain.TradeView{}, domain.InternalErr(err.Error())
		}
		return toTradeView(trade), nil
	})
}

// duration reads an optional number of seconds; 0 means the default.
func duration(field string, seconds int64, def, min, max time.Duration) (time.Duration, error) {
	if seconds == 0 {
		return def, nil
	}
	if seconds < int64(min/time.Second) || seconds > int64(max/time.Second) {
		return 0, domain.BadRequest(fmt.Sprintf("%s must be between %d and %d", field, int64(min/time.Second), int64(max/time.Second)))
	}
	return time.Duration(seconds) * time.Second, nil
}

// addressBuyer fills in who the offer goes to. The seller colony does not know
// the peer's users: an address is only checked by the buyer's colony, which
// rejects the offer if there is no such user.
func addressBuyer(colony *domain.Colony, trade *domain.Trade, hosted *domain.User, address string) error {
	if hosted != nil { // named by ID: a user on this server
		trade.BuyerUserID, trade.BuyerName, trade.BuyerColonyID = hosted.ID, hosted.DisplayName, hosted.ColonyID
	} else {
		at := strings.LastIndex(address, "@")
		if at < 0 {
			return domain.BadRequest("buyer_address must look like username@colony")
		}
		username, name := NormalizeUsername(address[:at]), strings.TrimSpace(address[at+1:])
		if username == "" || name == "" || utf8.RuneCountInString(username) > maxAddressNameLen {
			return domain.BadRequest("buyer_address must look like username@colony")
		}
		peerID, err := findPeer(colony, name)
		if err != nil {
			return err
		}
		trade.BuyerUsername, trade.BuyerColonyID = username, peerID
	}
	if trade.BuyerColonyID == colony.ID {
		return domain.BadRequest("the buyer must be in another colony")
	}
	trade.BuyerColonyName = peerName(colony, trade.BuyerColonyID)
	return nil
}

// findPeer resolves a colony name or ID among the peers c trusts.
func findPeer(c *domain.Colony, name string) (string, error) {
	if name == c.ID || strings.EqualFold(name, c.Name) {
		return c.ID, nil
	}
	if c.TrustedColonies[name] != "" {
		return name, nil
	}
	found := ""
	for id := range c.TrustedColonies {
		if !strings.EqualFold(c.PeerNames[id], name) {
			continue
		}
		if found != "" {
			return "", domain.Conflict("several trusted colonies are named " + name + "; use the colony id: username@col_...")
		}
		found = id
	}
	if found == "" {
		return "", domain.NotFound(c.Name + " trusts no colony named " + name)
	}
	return found, nil
}

func (s *Service) AcceptTrade(token, tradeID string) (domain.TradeView, error) {
	colonyID, err := s.tradeColony(token, tradeID, "", isBuyerRecord)
	if err != nil {
		return domain.TradeView{}, err
	}
	return updateColony(s, token, colonyID, storage.Scope{Trades: []string{tradeID}}, func(state *domain.AppState, actor *domain.User, colony *domain.Colony) (domain.TradeView, error) {
		trade := state.Trade(colony.ID, tradeID)
		if trade == nil {
			return domain.TradeView{}, domain.NotFound("trade not found")
		}
		if trade.Status != domain.StatusReceived {
			return domain.TradeView{}, domain.Conflict("trade is not ready for acceptance (" + trade.Status + ")")
		}
		if isExpired(trade, domain.NowFn()) {
			return domain.TradeView{}, domain.Conflict("offer has expired")
		}
		buyer := state.Users[trade.BuyerUserID]
		if buyer == nil {
			return domain.TradeView{}, domain.NotFound("buyer not found")
		}
		if actor.ID != buyer.ID && !domain.HasRole(actor, "super_admin") {
			return domain.TradeView{}, domain.Forbidden("only the buyer can accept this trade")
		}
		if !domain.HasRole(actor, "super_admin") && !domain.HasRole(actor, "trader") {
			return domain.TradeView{}, domain.Forbidden("trader role is required")
		}
		if err := requireTrust(colony, trade.SellerColonyID); err != nil {
			return domain.TradeView{}, err
		}
		acc := colony.Accounts[buyer.ID]
		if acc == nil {
			return domain.TradeView{}, domain.NotFound("buyer account not found")
		}
		if acc.Balance < trade.Price {
			return domain.TradeView{}, domain.Conflict("insufficient buyer balance")
		}
		acceptedAt := domain.NowUTC()
		signable := domain.AcceptanceUserSignable{TradeID: trade.ID, BuyerUserID: buyer.ID, BuyerColonyID: colony.ID, DebitAmount: trade.Price, AcceptedAt: acceptedAt}
		buyerSig, err := domain.SignWithPrivateKey(buyer.PrivateKey, signable)
		if err != nil {
			return domain.TradeView{}, domain.InternalErr(err.Error())
		}
		payload := domain.AcceptancePayload{TradeID: trade.ID, BuyerUserID: buyer.ID, BuyerColonyID: colony.ID, DebitAmount: trade.Price, AcceptedAt: acceptedAt, BuyerSignature: buyerSig, BuyerPublicKey: buyer.PublicKey, BuyerName: buyer.DisplayName}
		env, err := newEnvelope(colony, "acceptance", trade.SellerColonyID, payload, acceptedAt)
		if err != nil {
			return domain.TradeView{}, err
		}
		// Everything that can fail has been computed; now apply.
		if err := domain.AdvanceTrade(trade, domain.StatusAccepted); err != nil {
			return domain.TradeView{}, err
		}
		acc.Balance -= trade.Price
		colony.Outbox = append(colony.Outbox, env)
		trade.AcceptedAt = acceptedAt
		trade.BuyerSignature = buyerSig
		trade.AcceptanceEnvelopeID = env.ID
		if err := appendLedger(colony, "trade_accepted", actor.ID, map[string]any{"trade_id": trade.ID, "debit_amount": trade.Price, "new_balance": acc.Balance, "envelope_id": env.ID}); err != nil {
			return domain.TradeView{}, domain.InternalErr(err.Error())
		}
		return toTradeView(trade), nil
	})
}

// ExportBundle bundles everything the destination has not confirmed yet, together
// with a receipt for what arrived from it. The bundle is not stored: if it is
// lost, the next export carries the same messages again.
func (s *Service) ExportBundle(token string, req ExportBundleRequest) (ExportBundleResult, error) {
	if req.ColonyID == "" || req.ToColonyID == "" {
		return ExportBundleResult{}, domain.BadRequest("colony_id and to_colony_id are required")
	}
	return updateColony(s, token, req.ColonyID, storage.Scope{}, func(state *domain.AppState, actor *domain.User, colony *domain.Colony) (ExportBundleResult, error) {
		if !canRelay(actor, req.ColonyID) {
			return ExportBundleResult{}, domain.Forbidden("not allowed to export for this colony")
		}
		if key, _ := peerKey(colony, req.ToColonyID); key == "" && !slices.ContainsFunc(colony.Outbox, func(e *domain.Envelope) bool { return e.ToColonyID == req.ToColonyID }) {
			return ExportBundleResult{}, domain.NotFound("this colony has never trusted the destination colony")
		}
		messages, left := nextMessages(colony, req.ToColonyID)
		receipt, err := newReceipt(colony, req.ToColonyID)
		if err != nil {
			return ExportBundleResult{}, err
		}
		bundleID, err := domain.NewID("bdl")
		if err != nil {
			return ExportBundleResult{}, domain.InternalErr(err.Error())
		}
		bundle := domain.Bundle{ID: bundleID, FromColonyID: req.ColonyID, ToColonyID: req.ToColonyID, ExportedAt: domain.NowUTC(), Messages: messages, Receipt: receipt}
		if err := appendLedger(colony, "bundle_exported", actor.ID, map[string]any{"bundle_id": bundle.ID, "to_colony_id": req.ToColonyID, "message_count": len(messages), "remaining": left}); err != nil {
			return ExportBundleResult{}, domain.InternalErr(err.Error())
		}
		return ExportBundleResult{Bundle: bundle, Remaining: left}, nil
	})
}

// ListExportedBundles lists stored bundles, newest first: messages the peer has
// confirmed, and exports from before confirmed delivery. Neither is sent again by
// itself, so a peer that lost them needs the download.
func (s *Service) ListExportedBundles(token, colonyID string) ([]domain.BundleSummary, error) {
	if colonyID == "" {
		return nil, domain.BadRequest("colony_id is required")
	}
	return storage.StoreReadScoped(s.store, storage.Scope{Tokens: []string{token}, BundlesFrom: &storage.BundleQuery{FromColonyID: colonyID, Limit: bundleListLimit}}, func(state *domain.AppState) ([]domain.BundleSummary, error) {
		actor, err := actorFromToken(state, token)
		if err != nil {
			return nil, err
		}
		if !canRelay(actor, colonyID) {
			return nil, domain.Forbidden("not allowed to export for this colony")
		}
		out := append([]domain.BundleSummary{}, state.BundleSummaries...)
		for _, b := range state.Bundles { // file store; empty for PostgreSQL
			if b.FromColonyID == colonyID && len(b.Messages) > 0 {
				out = append(out, domain.BundleSummary{ID: b.ID, FromColonyID: b.FromColonyID, ToColonyID: b.ToColonyID, ExportedAt: b.ExportedAt, MessageCount: len(b.Messages)})
			}
		}
		sort.Slice(out, func(i, j int) bool {
			return out[i].ExportedAt > out[j].ExportedAt || (out[i].ExportedAt == out[j].ExportedAt && out[i].ID > out[j].ID)
		})
		if len(out) > bundleListLimit {
			out = out[:bundleListLimit]
		}
		return out, nil
	})
}

// GetExportedBundle returns a stored bundle, see ListExportedBundles. Delivering a bundle twice is safe: imports are idempotent.
func (s *Service) GetExportedBundle(token, bundleID string) (domain.Bundle, error) {
	return storage.StoreReadScoped(s.store, storage.Scope{Tokens: []string{token}, Bundles: []string{bundleID}}, func(state *domain.AppState) (domain.Bundle, error) {
		actor, err := actorFromToken(state, token)
		if err != nil {
			return domain.Bundle{}, err
		}
		b := state.Bundles[bundleID]
		if b == nil {
			return domain.Bundle{}, domain.NotFound("bundle not found")
		}
		if !canRelay(actor, b.FromColonyID) {
			return domain.Bundle{}, domain.Forbidden("not allowed to export for this colony")
		}
		return *b, nil
	})
}

func (s *Service) ImportBundle(token string, req ImportBundleRequest) (ImportBundleResult, error) {
	if req.ColonyID == "" {
		return ImportBundleResult{}, domain.BadRequest("colony_id is required")
	}
	return updateColony(s, token, req.ColonyID, bundleScope(req), func(state *domain.AppState, actor *domain.User, target *domain.Colony) (ImportBundleResult, error) {
		if !canRelay(actor, req.ColonyID) {
			return ImportBundleResult{}, domain.Forbidden("not allowed to import for this colony")
		}
		if req.Bundle.ToColonyID != req.ColonyID {
			return ImportBundleResult{}, domain.BadRequest("bundle destination does not match target colony")
		}
		// The source may be on another server: only its ID and the key the target
		// holds for it are used, never the source's own data.
		sourceID := req.Bundle.FromColonyID
		sourceKey, trusted := peerKey(target, sourceID)
		if sourceKey == "" {
			return ImportBundleResult{}, domain.Forbidden("target colony does not trust the source colony")
		}
		result := ImportBundleResult{BundleID: req.Bundle.ID, ProcessedTypes: []string{}, Trades: []domain.TradeView{}}
		confirmed, err := applyReceipt(state, target, sourceID, sourceKey, req.Bundle.Receipt)
		if err != nil {
			return ImportBundleResult{}, err
		}
		result.Confirmed = confirmed
		generatedBefore := len(target.Outbox)
		touched := map[string]bool{}
		for _, env := range req.Bundle.Messages {
			if env == nil {
				continue
			}
			if env.ToColonyID != target.ID || env.FromColonyID != sourceID {
				return ImportBundleResult{}, domain.BadRequest("bundle contains message with mismatched route")
			}
			if target.ProcessedEnvelopes[env.ID] {
				confirmArrival(target, env) // the last receipt may have been lost
				result.SkippedDuplicates++
				continue
			}
			if err := verifyEnvelope(sourceKey, env); err != nil {
				return ImportBundleResult{}, domain.BadRequest(fmt.Sprintf("invalid envelope %s: %v", env.ID, err))
			}
			if env.Type == "offer" && !trusted {
				// Skipped, not failed: the rest of the bundle may carry refunds.
				// Not marked as processed, so it can be imported if trust returns.
				// Not confirmed either, so the peer keeps offering it.
				result.RefusedOffers++
				continue
			}
			tradeID := envelopeTradeID(env)
			trade, applied, err := importEnvelope(state, sourceID, target, env)
			if reason, ok := holdReason(err); ok {
				confirmArrival(target, env)
				if env.Type == "offer_withdrawn" && !trusted { // its offer was refused above
					result.RefusedOffers++
					continue
				}
				if err := holdMessage(target, env, tradeID, reason); err != nil {
					return ImportBundleResult{}, err
				}
				target.ProcessedEnvelopes[env.ID] = true
				result.Held++
				continue
			}
			if err != nil {
				return ImportBundleResult{}, err
			}
			target.ProcessedEnvelopes[env.ID] = true
			confirmArrival(target, env)
			if !applied {
				// Per-trade idempotency: this trade already passed this step
				// (e.g. a re-wrapped replay under a new envelope ID).
				result.SkippedDuplicates++
				continue
			}
			touched[tradeID] = true
			result.add(env.Type, trade)
		}
		// Something arrived that held messages may have been waiting for.
		for _, h := range append([]*domain.HeldMessage{}, target.Held...) {
			if !touched[h.TradeID] {
				continue
			}
			if trade, applied, err := applyHeld(state, target, h); err != nil {
				return ImportBundleResult{}, err
			} else if applied {
				result.add(h.Envelope.Type, trade)
			}
		}
		result.GeneratedOutbox = len(target.Outbox) - generatedBefore
		if err := appendLedger(target, "bundle_imported", actor.ID, map[string]any{"bundle_id": req.Bundle.ID, "from_colony_id": sourceID, "imported_count": result.ImportedCount, "skipped_duplicates": result.SkippedDuplicates, "refused_offers": result.RefusedOffers, "held": result.Held, "confirmed": result.Confirmed}); err != nil {
			return ImportBundleResult{}, domain.InternalErr(err.Error())
		}
		return result, nil
	})
}

func (r *ImportBundleResult) add(kind string, trade *domain.Trade) {
	r.ImportedCount++
	r.ProcessedTypes = append(r.ProcessedTypes, kind)
	r.Trades = append(r.Trades, toTradeView(trade))
}

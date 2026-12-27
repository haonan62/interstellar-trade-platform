package service

import (
	"interstellar-trade-platform/backend/internal/domain"
	"interstellar-trade-platform/backend/internal/storage"
)

// colonyFunc acts for one colony. The state it gets holds only that colony's
// data (see storage.Scope.Colony), whether or not its peers are on this server.
type colonyFunc[T any] func(state *domain.AppState, actor *domain.User, colony *domain.Colony) (T, error)

func updateColony[T any](s *Service, token, colonyID string, sc storage.Scope, fn colonyFunc[T]) (T, error) {
	return inColony(storage.StoreUpdateScoped[T], s, token, colonyID, sc, fn)
}

func readColony[T any](s *Service, token, colonyID string, sc storage.Scope, fn colonyFunc[T]) (T, error) {
	return inColony(storage.StoreReadScoped[T], s, token, colonyID, sc, fn)
}

type runner[T any] func(*storage.Store, storage.Scope, func(*domain.AppState) (T, error)) (T, error)

func inColony[T any](run runner[T], s *Service, token, colonyID string, sc storage.Scope, fn colonyFunc[T]) (T, error) {
	if colonyID == "" { // an empty scope would mean every colony
		var zero T
		return zero, domain.BadRequest("colony_id is required")
	}
	sc.Tokens, sc.Colony = []string{token}, colonyID
	return run(s.store, sc, func(state *domain.AppState) (T, error) {
		var zero T
		actor, err := actorFromToken(state, token)
		if err != nil {
			return zero, err
		}
		if !belongsTo(actor, colonyID) {
			return zero, domain.Forbidden("not allowed to act for this colony")
		}
		colony := state.Colonies[colonyID]
		if colony == nil {
			return zero, domain.NotFound("colony not found")
		}
		return fn(state, actor, colony)
	})
}

// belongsTo: a super_admin runs the server and may act for any colony on it.
func belongsTo(actor *domain.User, colonyID string) bool {
	return domain.HasRole(actor, "super_admin") || (actor.ColonyID != "" && actor.ColonyID == colonyID)
}

// The lookups below find out which colony on this server a request is about.
// They are the only trade-related reads that span colonies; what they return is
// passed on explicitly.

// tradeColony returns the colony whose record of a trade the caller means.
func (s *Service) tradeColony(token, tradeID, colonyID string, want func(*domain.Trade) bool) (string, error) {
	return storage.StoreReadScoped(s.store, storage.Scope{Tokens: []string{token}, Trades: []string{tradeID}}, func(state *domain.AppState) (string, error) {
		actor, err := actorFromToken(state, token)
		if err != nil {
			return "", err
		}
		trade, err := findRecord(state, actor, tradeID, colonyID, want)
		if err != nil {
			return "", err
		}
		return trade.ColonyID, nil
	})
}

// offerParties returns the seller's colony and, for a request that names the
// buyer by ID instead of by address, what the offer says about the buyer.
func (s *Service) offerParties(token string, req CreateOfferRequest) (sellerColony string, buyer *domain.User, err error) {
	sellerColony, err = storage.StoreReadScoped(s.store, storage.Scope{Tokens: []string{token}, Users: []string{req.SellerUserID, req.BuyerUserID}}, func(state *domain.AppState) (string, error) {
		if _, err := actorFromToken(state, token); err != nil {
			return "", err
		}
		seller := state.Users[req.SellerUserID]
		if seller == nil {
			return "", domain.NotFound("seller not found")
		}
		if seller.ColonyID == "" {
			return "", domain.BadRequest("the seller must belong to a colony")
		}
		if req.BuyerUserID != "" {
			u := state.Users[req.BuyerUserID]
			if u == nil {
				return "", domain.NotFound("buyer not found")
			}
			if u.ColonyID == "" {
				return "", domain.BadRequest("the buyer must belong to a colony")
			}
			buyer = &domain.User{ID: u.ID, DisplayName: u.DisplayName, ColonyID: u.ColonyID}
		}
		return seller.ColonyID, nil
	})
	return sellerColony, buyer, err
}

// hostedCard returns the card of a colony on this server, or nil.
func (s *Service) hostedCard(token, colonyID string) (*domain.ColonyCard, error) {
	return storage.StoreReadScoped(s.store, storage.Scope{Tokens: []string{token}, Colonies: []string{colonyID}}, func(state *domain.AppState) (*domain.ColonyCard, error) {
		if _, err := actorFromToken(state, token); err != nil {
			return nil, err
		}
		c := state.Colonies[colonyID]
		if c == nil {
			return nil, nil
		}
		card := cardOf(c)
		return &card, nil
	})
}

func (s *Service) actionColony(token, actionID string) (string, error) {
	return storage.StoreReadScoped(s.store, storage.Scope{Tokens: []string{token}, Actions: []string{actionID}}, func(state *domain.AppState) (string, error) {
		if _, err := actorFromToken(state, token); err != nil {
			return "", err
		}
		pa := state.PendingActions[actionID]
		if pa == nil {
			return "", domain.NotFound("approval not found")
		}
		return pa.ColonyID, nil
	})
}

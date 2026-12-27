package service

import (
	"errors"
	"fmt"
	"slices"

	"interstellar-trade-platform/backend/internal/domain"
	"interstellar-trade-platform/backend/internal/storage"
)

// MaxHeldMessages bounds what a colony keeps, so a faulty peer cannot fill it.
const MaxHeldMessages = 500

// holdMessage keeps a verified message that cannot be applied yet, instead of
// failing the whole bundle.
func holdMessage(c *domain.Colony, env *domain.Envelope, tradeID, reason string) error {
	if len(c.Held) >= MaxHeldMessages {
		return domain.Conflict(fmt.Sprintf("%s already holds %d messages; an administrator must resolve them first", c.Name, MaxHeldMessages))
	}
	c.Held = append(c.Held, &domain.HeldMessage{Envelope: env, TradeID: tradeID, Reason: reason, HeldAt: domain.NowUTC()})
	if err := appendLedger(c, "message_held", "", map[string]any{"envelope_id": env.ID, "type": env.Type, "from_colony_id": env.FromColonyID, "trade_id": tradeID, "reason": reason}); err != nil {
		return domain.InternalErr(err.Error())
	}
	return nil
}

// applyHeld tries a held message again. It was verified when it arrived. The
// message stays, with the current reason, while it still does not fit.
func applyHeld(state *domain.AppState, c *domain.Colony, h *domain.HeldMessage) (*domain.Trade, bool, error) {
	trade, applied, err := importEnvelope(state, h.Envelope.FromColonyID, c, h.Envelope)
	if err != nil {
		var held *holdError
		var app *domain.AppError
		if errors.As(err, &held) || (errors.As(err, &app) && app.Status < 500) {
			h.Reason = err.Error()
			return nil, false, nil
		}
		return nil, false, err
	}
	dropHeld(c, h)
	if err := appendLedger(c, "held_message_applied", "", map[string]any{"envelope_id": h.Envelope.ID, "type": h.Envelope.Type, "trade_id": h.TradeID, "changed_trade": applied}); err != nil {
		return nil, false, domain.InternalErr(err.Error())
	}
	return trade, applied, nil
}

func dropHeld(c *domain.Colony, h *domain.HeldMessage) {
	c.Held = slices.DeleteFunc(c.Held, func(x *domain.HeldMessage) bool { return x == h })
}

func findHeld(c *domain.Colony, envelopeID string) *domain.HeldMessage {
	for _, h := range c.Held {
		if h.Envelope.ID == envelopeID {
			return h
		}
	}
	return nil
}

func (s *Service) ListHeld(token, colonyID string) ([]domain.HeldMessage, error) {
	return storage.StoreReadScoped(s.store, storage.Scope{Tokens: []string{token}, Colonies: []string{colonyID}}, func(state *domain.AppState) ([]domain.HeldMessage, error) {
		actor, err := actorFromToken(state, token)
		if err != nil {
			return nil, err
		}
		if !canRelay(actor, colonyID) {
			return nil, domain.Forbidden("not allowed to see this colony's held messages")
		}
		colony := state.Colonies[colonyID]
		if colony == nil {
			return nil, domain.NotFound("colony not found")
		}
		out := make([]domain.HeldMessage, 0, len(colony.Held))
		for _, h := range colony.Held {
			out = append(out, *h)
		}
		return out, nil
	})
}

// HeldResult tells what happened to a held message. Resolved=false means it is
// still held, for the given reason.
type HeldResult struct {
	Resolved bool   `json:"resolved"`
	Reason   string `json:"reason,omitempty"`
}

// ResolveHeld retries a held message, or discards it for good. Discarding
// changes no trade and no balance.
func (s *Service) ResolveHeld(token, colonyID, envelopeID string, discard bool) (HeldResult, error) {
	// The trade must be known before loading its records.
	held, err := s.ListHeld(token, colonyID)
	if err != nil {
		return HeldResult{}, err
	}
	i := slices.IndexFunc(held, func(h domain.HeldMessage) bool { return h.Envelope.ID == envelopeID })
	if i < 0 {
		return HeldResult{}, domain.NotFound("held message not found")
	}
	return storage.StoreUpdateScoped(s.store, storage.Scope{Tokens: []string{token}, Colonies: []string{colonyID}, Trades: []string{held[i].TradeID}}, func(state *domain.AppState) (HeldResult, error) {
		actor, err := actorFromToken(state, token)
		if err != nil {
			return HeldResult{}, err
		}
		if !canManageColony(actor, colonyID) {
			return HeldResult{}, domain.Forbidden("only an admin of this colony can resolve held messages")
		}
		colony := state.Colonies[colonyID]
		if colony == nil {
			return HeldResult{}, domain.NotFound("colony not found")
		}
		h := findHeld(colony, envelopeID)
		if h == nil {
			return HeldResult{}, domain.NotFound("held message not found")
		}
		if discard {
			dropHeld(colony, h)
			if err := appendLedger(colony, "held_message_discarded", actor.ID, map[string]any{"envelope_id": envelopeID, "type": h.Envelope.Type, "trade_id": h.TradeID, "reason": h.Reason}); err != nil {
				return HeldResult{}, domain.InternalErr(err.Error())
			}
			return HeldResult{Resolved: true}, nil
		}
		if _, _, err := applyHeld(state, colony, h); err != nil {
			return HeldResult{}, err
		}
		if findHeld(colony, envelopeID) != nil {
			return HeldResult{Reason: h.Reason}, nil
		}
		return HeldResult{Resolved: true}, nil
	})
}

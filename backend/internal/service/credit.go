package service

import (
	"fmt"

	"interstellar-trade-platform/backend/internal/domain"
	"interstellar-trade-platform/backend/internal/storage"
)

type CreditLimitRequest struct {
	PeerColonyID string `json:"peer_colony_id"`
	CreditLimit  *int64 `json:"credit_limit"`
}

// SetCreditLimit changes how much a trusted peer may owe a colony. Where dual
// control is required a higher limit is only proposed; a lower one applies at
// once, so that one administrator can react to trouble.
func (s *Service) SetCreditLimit(token, colonyID string, req CreditLimitRequest) (PolicyOutcome, error) {
	if req.CreditLimit == nil {
		return PolicyOutcome{}, domain.BadRequest("credit_limit is required")
	}
	return updateColony(s, token, colonyID, storage.Scope{}, func(state *domain.AppState, actor *domain.User, colony *domain.Colony) (PolicyOutcome, error) {
		if !canManageColony(actor, colonyID) {
			return PolicyOutcome{}, domain.Forbidden("not allowed to change credit limits for this colony")
		}
		if err := canLimitCredit(colony, req.PeerColonyID); err != nil {
			return PolicyOutcome{}, err
		}
		pa, err := changeCreditLimit(state, colony, actor, req.PeerColonyID, *req.CreditLimit)
		if err != nil {
			return PolicyOutcome{}, err
		}
		if pa != nil {
			return PolicyOutcome{Pending: pa}, nil
		}
		view := toColonyView(colony)
		return PolicyOutcome{Colony: &view}, nil
	})
}

func canLimitCredit(c *domain.Colony, peerID string) error {
	if peerID == c.ID {
		return domain.BadRequest("a colony has no credit limit for itself")
	}
	return requireTrust(c, peerID)
}

// changeCreditLimit applies a limit, or proposes it and returns the proposal.
func changeCreditLimit(state *domain.AppState, c *domain.Colony, actor *domain.User, peerID string, limit int64) (*domain.PendingAction, error) {
	if limit < 0 || limit > domain.DefaultMintCap {
		return nil, domain.BadRequest(fmt.Sprintf("credit_limit must be between 0 and %d", domain.DefaultMintCap))
	}
	old, limited := c.CreditLimits[peerID]
	if limited && limit == old {
		return nil, nil
	}
	if !c.RequireDualControl || !limited || limit <= old {
		return nil, applyCreditLimit(c, peerID, limit, actor.ID, "")
	}
	pa, err := newPendingAction(state, actor, "credit_limit", c.ID)
	if err != nil {
		return nil, err
	}
	pa.PeerColonyID, pa.CreditLimit, pa.PreviousLimit = peerID, &limit, &old
	if err := appendLedger(c, "credit_limit_proposed", actor.ID, map[string]any{"action_id": pa.ID, "peer_colony_id": peerID, "credit_limit": limit}); err != nil {
		return nil, domain.InternalErr(err.Error())
	}
	return pa, nil
}

// approveCreditLimit applies a proposal, unless the limit has changed since: it
// may have been lowered for a reason that the proposer did not know.
func approveCreditLimit(c *domain.Colony, pa *domain.PendingAction, approvedBy string) error {
	if err := canLimitCredit(c, pa.PeerColonyID); err != nil {
		return err
	}
	if pa.CreditLimit == nil || pa.PreviousLimit == nil {
		return domain.InternalErr("incomplete credit limit proposal")
	}
	if now, limited := c.CreditLimits[pa.PeerColonyID]; !limited || now != *pa.PreviousLimit {
		return domain.Conflict("the credit limit has changed since this was proposed; propose it again")
	}
	return applyCreditLimit(c, pa.PeerColonyID, *pa.CreditLimit, pa.ProposedBy, approvedBy)
}

func applyCreditLimit(c *domain.Colony, peerID string, limit int64, actorID, approvedBy string) error {
	payload := map[string]any{"peer_colony_id": peerID, "credit_limit": limit, "position": c.Position(peerID)}
	if old, limited := c.CreditLimits[peerID]; limited {
		payload["previous_limit"] = old
	}
	if approvedBy != "" {
		payload["approved_by"] = approvedBy
	}
	if c.CreditLimits == nil {
		c.CreditLimits = map[string]int64{}
	}
	c.CreditLimits[peerID] = limit
	if err := appendLedger(c, "credit_limit_changed", actorID, payload); err != nil {
		return domain.InternalErr(err.Error())
	}
	return queueStatement(c, peerID) // so that the peer's buyers know
}

package service

import (
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"interstellar-trade-platform/backend/internal/domain"
	"interstellar-trade-platform/backend/internal/storage"
)

const maxReferenceLen = 200

type PaymentRequest struct {
	PeerColonyID string `json:"peer_colony_id"`
	Amount       int64  `json:"amount"`
	Kind         string `json:"kind"` // paid | forgiven
	// Reference says what happened outside the platform.
	Reference string `json:"reference"`
}

// RecordPayment reduces what a peer owes. Only the creditor can record it, since
// only the creditor loses by it; the debtor's colony is told in a message. Where
// dual control is required it is only proposed.
func (s *Service) RecordPayment(token, colonyID string, req PaymentRequest) (PolicyOutcome, error) {
	req.Reference = strings.TrimSpace(req.Reference)
	return updateColony(s, token, colonyID, storage.Scope{}, func(state *domain.AppState, actor *domain.User, colony *domain.Colony) (PolicyOutcome, error) {
		if !canManageColony(actor, colonyID) {
			return PolicyOutcome{}, domain.Forbidden("not allowed to record payments for this colony")
		}
		if err := validatePayment(colony, req); err != nil {
			return PolicyOutcome{}, err
		}
		if colony.RequireDualControl {
			pa, err := newPendingAction(state, actor, "payment", colonyID)
			if err != nil {
				return PolicyOutcome{}, err
			}
			pa.PeerColonyID, pa.Amount, pa.PaymentKind, pa.Reference = req.PeerColonyID, req.Amount, req.Kind, req.Reference
			if err := appendLedger(colony, "payment_proposed", actor.ID, map[string]any{"action_id": pa.ID, "peer_colony_id": req.PeerColonyID, "amount": req.Amount}); err != nil {
				return PolicyOutcome{}, domain.InternalErr(err.Error())
			}
			return PolicyOutcome{Pending: pa}, nil
		}
		if err := applyPayment(colony, req, actor.ID, ""); err != nil {
			return PolicyOutcome{}, err
		}
		view := toColonyView(colony)
		return PolicyOutcome{Colony: &view}, nil
	})
}

func validPayment(amount int64, kind, reference string) error {
	switch {
	case !domain.ValidAmount(amount):
		return domain.BadRequest("a positive amount within limits is required")
	case kind != domain.PaymentPaid && kind != domain.PaymentForgiven:
		return domain.BadRequest("kind must be paid or forgiven")
	case reference == "" || !domain.OneLine(reference) || utf8.RuneCountInString(reference) > maxReferenceLen:
		return domain.BadRequest(fmt.Sprintf("a reference of one line and at most %d characters is required", maxReferenceLen))
	}
	return nil
}

func validatePayment(c *domain.Colony, req PaymentRequest) error {
	if err := validPayment(req.Amount, req.Kind, req.Reference); err != nil {
		return err
	}
	if owed := c.Position(req.PeerColonyID); req.Amount > owed {
		return domain.Conflict(fmt.Sprintf("the peer owes only %d", max(0, owed)))
	}
	return nil
}

func applyPayment(c *domain.Colony, req PaymentRequest, actorID, approvedBy string) error {
	if err := validatePayment(c, req); err != nil {
		return err
	}
	id, err := domain.NewID("pay")
	if err != nil {
		return domain.InternalErr(err.Error())
	}
	d := c.Dealings(req.PeerColonyID)
	received, err := d.Received.Plus(req.Amount)
	if err != nil {
		return err
	}
	now := domain.NowUTC()
	env, err := newEnvelope(c, "payment_recorded", req.PeerColonyID, domain.PaymentPayload{PaymentID: id, Amount: req.Amount, Kind: req.Kind, Reference: req.Reference, RecordedAt: now}, now)
	if err != nil {
		return err
	}
	d.Received = received
	c.Outbox = append(c.Outbox, env)
	payload := map[string]any{"payment_id": id, "peer_colony_id": req.PeerColonyID, "amount": req.Amount, "kind": req.Kind, "reference": req.Reference, "position": c.Position(req.PeerColonyID)}
	if approvedBy != "" {
		payload["approved_by"] = approvedBy
	}
	if err := appendLedger(c, "payment_received", actorID, payload); err != nil {
		return domain.InternalErr(err.Error())
	}
	return queueStatement(c, req.PeerColonyID)
}

// importPayment applies what a creditor recorded. It needs no consent here: it
// only reduces what this colony owes.
func importPayment(c *domain.Colony, sourceID string, env *domain.Envelope) (bool, error) {
	var p domain.PaymentPayload
	if err := readPayload(env, &p); err != nil {
		return false, err
	}
	if err := validPayment(p.Amount, p.Kind, p.Reference); err != nil {
		return false, err
	}
	d := c.Dealings(sourceID)
	made, err := d.Made.Plus(p.Amount)
	if err != nil {
		return false, err
	}
	d.Made = made
	if err := appendLedger(c, "payment_made", "", map[string]any{"payment_id": p.PaymentID, "peer_colony_id": sourceID, "amount": p.Amount, "kind": p.Kind, "reference": p.Reference, "position": c.Position(sourceID)}); err != nil {
		return false, domain.InternalErr(err.Error())
	}
	return true, nil
}

type StatementRequest struct {
	PeerColonyID string `json:"peer_colony_id"`
}

// SendStatement tells a peer what this colony has recorded about it.
func (s *Service) SendStatement(token, colonyID string, req StatementRequest) (domain.ColonyView, error) {
	return updateColony(s, token, colonyID, storage.Scope{}, func(_ *domain.AppState, actor *domain.User, colony *domain.Colony) (domain.ColonyView, error) {
		if !canManageColony(actor, colonyID) {
			return domain.ColonyView{}, domain.Forbidden("not allowed to send statements for this colony")
		}
		if key, _ := peerKey(colony, req.PeerColonyID); key == "" || req.PeerColonyID == colonyID {
			return domain.ColonyView{}, domain.Conflict("this colony has no such peer")
		}
		if err := queueStatement(colony, req.PeerColonyID); err != nil {
			return domain.ColonyView{}, err
		}
		return toColonyView(colony), nil
	})
}

// queueStatement replaces a statement that the peer has not confirmed yet. It
// comes after the settlements and payments it counts, also in the bundle.
func queueStatement(c *domain.Colony, peerID string) error {
	p := c.Statement(peerID)
	env, err := newEnvelope(c, "statement", peerID, p, p.StatedAt)
	if err != nil {
		return err
	}
	c.Outbox = slices.DeleteFunc(c.Outbox, func(e *domain.Envelope) bool { return e.Type == "statement" && e.ToColonyID == peerID })
	c.Outbox = append(c.Outbox, env)
	return nil
}

// importStatement keeps a peer's latest statement. It changes no money.
func importStatement(c *domain.Colony, sourceID string, env *domain.Envelope) (bool, error) {
	var p domain.StatementPayload
	if err := readPayload(env, &p); err != nil {
		return false, err
	}
	for _, n := range []domain.Tally{p.Claims, p.Received, p.Obligations, p.Made} {
		if n.Count < 0 || n.Sum < 0 {
			return false, domain.BadRequest("the statement has a negative number")
		}
	}
	if p.CreditLimit != nil && *p.CreditLimit < 0 {
		return false, domain.BadRequest("the statement has a negative number")
	}
	if _, err := time.Parse("2006-01-02T15:04:05Z", p.StatedAt); err != nil { // comparable as text
		return false, domain.BadRequest("the statement has no valid time")
	}
	d := c.Dealings(sourceID)
	if last := d.Statement; last != nil && (p.StatedAt < last.StatedAt || (p.StatedAt == last.StatedAt && olderCounts(p, last.StatementPayload))) {
		return false, nil // a newer one overtook it
	}
	d.Statement = &domain.PeerStatement{StatementPayload: p, ReceivedAt: domain.NowUTC()}
	result := c.CompareStatement(sourceID)
	if err := appendLedger(c, "statement_received", "", map[string]any{"peer_colony_id": sourceID, "claims": p.Claims, "received": p.Received, "obligations": p.Obligations, "made": p.Made, "result": result}); err != nil {
		return false, domain.InternalErr(err.Error())
	}
	return true, nil
}

// olderCounts tells two statements of the same second apart.
func olderCounts(a, b domain.StatementPayload) bool {
	return a.Claims.Count+a.Received.Count+a.Obligations.Count+a.Made.Count < b.Claims.Count+b.Received.Count+b.Obligations.Count+b.Made.Count
}

// creditWarning tells a buyer that the seller's colony will probably refund the
// payment. The peer's limit may be out of date, so this never refuses anything.
func creditWarning(state *domain.AppState, c *domain.Colony, trade *domain.Trade) *domain.CreditWarning {
	d := c.PeerDealings[trade.SellerColonyID]
	if trade.Side() != domain.SideBuyer || trade.Status != domain.StatusReceived || d == nil || d.Statement == nil || d.Statement.CreditLimit == nil {
		return nil
	}
	owed := -c.Position(trade.SellerColonyID)
	for _, t := range state.Trades {
		if t.ColonyID == c.ID && t.SellerColonyID == trade.SellerColonyID && t.InEscrow() {
			owed += t.Price
		}
	}
	limit := *d.Statement.CreditLimit
	if trade.Price <= limit-owed {
		return nil
	}
	return &domain.CreditWarning{Limit: limit, Owed: owed, StatedAt: d.Statement.StatedAt}
}

package service

import (
	"slices"
	"sort"

	"interstellar-trade-platform/backend/internal/domain"
	"interstellar-trade-platform/backend/internal/storage"
)

// Confirmed delivery. A message stays in the outbox, and is exported again with
// every bundle, until the peer confirms it. A bundle therefore carries a signed
// receipt: the IDs of the messages that arrived last from that peer. Losing any
// bundle is harmless: an unconfirmed message is sent again, and a message that
// arrives again is confirmed again.
//
// Receipts name message IDs rather than the last sequence number. A colony
// restored from a backup would hand out old numbers a second time, and the
// peer's "received up to 10" would then confirm messages it never saw.

// maxReceiptIDs is how many of the latest arrivals every receipt repeats. More
// than that are confirmed in turns: the peer sends the rest again.
const maxReceiptIDs = 1000

// confirmArrival notes that a message arrived, perhaps not for the first time.
func confirmArrival(c *domain.Colony, env *domain.Envelope) {
	if c.Arrivals == nil {
		c.Arrivals = map[string][]string{}
	}
	if c.ReceiptsDue == nil {
		c.ReceiptsDue = map[string]int{}
	}
	from := env.FromColonyID
	ids := slices.DeleteFunc(slices.Clone(c.Arrivals[from]), func(id string) bool { return id == env.ID })
	ids = append(ids, env.ID)
	c.Arrivals[from] = ids[max(0, len(ids)-maxReceiptIDs):]
	c.ReceiptsDue[from] = min(c.ReceiptsDue[from]+1, len(c.Arrivals[from]))
}

// newReceipt confirms the latest arrivals from a peer, nil if there are none. It
// repeats them in every bundle: which bundles get lost is unknown.
func newReceipt(c *domain.Colony, peerID string) (*domain.Receipt, error) {
	if len(c.Arrivals[peerID]) == 0 {
		return nil, nil
	}
	r := &domain.Receipt{FromColonyID: c.ID, ToColonyID: peerID, EnvelopeIDs: slices.Clone(c.Arrivals[peerID]), IssuedAt: domain.NowUTC()}
	sig, err := c.SignFor(peerID, r.Signable())
	if err != nil {
		return nil, domain.InternalErr(err.Error())
	}
	r.ColonySignature = sig
	delete(c.ReceiptsDue, peerID)
	return r, nil
}

// applyReceipt removes the messages a peer confirmed from c's outbox and returns
// their number. A receipt stays true forever, so an old one arriving late does no
// harm. The messages are kept as a bundle: a peer restored from a backup has lost
// what it confirmed since, and they are never sent again by themselves.
func applyReceipt(state *domain.AppState, c *domain.Colony, peerID string, keys *sourceKeys, r *domain.Receipt) (int, error) {
	if r == nil {
		return 0, nil
	}
	if r.FromColonyID != peerID || r.ToColonyID != c.ID {
		return 0, domain.BadRequest("receipt does not match the bundle's route")
	}
	if err := keys.check(func(key string) error { return domain.VerifyWithPublicKey(key, r.Signable(), r.ColonySignature) }); err != nil {
		return 0, domain.BadRequest("invalid receipt signature" + wrongKeyHint)
	}
	confirmed, withdrawn := map[string]bool{}, map[string]bool{}
	for _, id := range r.EnvelopeIDs {
		confirmed[id] = true
	}
	done := []*domain.Envelope{}
	c.Outbox = slices.DeleteFunc(c.Outbox, func(e *domain.Envelope) bool {
		if e.ToColonyID != peerID || !confirmed[e.ID] {
			return false
		}
		if e.Type == "offer_withdrawn" {
			withdrawn[envelopeTradeID(e)] = true
		}
		// Created after the last replacement, so it was signed with the current key.
		if at := c.MissedKey[peerID]; at != "" && e.CreatedAt > at {
			delete(c.MissedKey, peerID)
		}
		done = append(done, e)
		return true
	})
	// Whoever knows that an offer is withdrawn does not need the offer.
	for id := range withdrawn {
		unqueue(c, id, "offer")
	}
	if len(done) == 0 {
		return 0, nil
	}
	id, err := domain.NewID("bdl")
	if err != nil {
		return 0, domain.InternalErr(err.Error())
	}
	state.Bundles[id] = &domain.Bundle{ID: id, FromColonyID: c.ID, ToColonyID: peerID, ExportedAt: domain.NowUTC(), Messages: done}
	return len(done), nil
}

const wrongKeyHint = "; if the peer has replaced its key, export again there, or trust its new card here"

// unqueue drops waiting messages about a trade that a newer one replaces.
func unqueue(c *domain.Colony, tradeID string, types ...string) {
	c.Outbox = slices.DeleteFunc(c.Outbox, func(e *domain.Envelope) bool {
		return slices.Contains(types, e.Type) && envelopeTradeID(e) == tradeID
	})
}

// nextMessages picks what the next bundle to a peer carries: everything not yet
// confirmed, oldest first, up to MaxBundleBytes. If that is not everything, the
// next export continues where this one stopped, and starts over after the last.
func nextMessages(c *domain.Colony, peerID string) (messages []*domain.Envelope, left int) {
	waiting := []*domain.Envelope{}
	start := 0
	for _, e := range c.Outbox {
		if e.ToColonyID != peerID {
			continue
		}
		waiting = append(waiting, e)
		if e.ID == c.ExportedUpTo[peerID] {
			start = len(waiting)
		}
	}
	if start == len(waiting) {
		start = 0
	}
	messages = []*domain.Envelope{}
	size := 0
	for _, e := range waiting[start:] {
		n := len(domain.MustJSON(e))
		// The first message is always taken, so the queue cannot stall.
		if len(messages) > 0 && size+n > MaxBundleBytes {
			break
		}
		messages = append(messages, e)
		size += n
	}
	left = len(waiting) - start - len(messages)
	if left == 0 {
		delete(c.ExportedUpTo, peerID)
	} else {
		if c.ExportedUpTo == nil {
			c.ExportedUpTo = map[string]string{}
		}
		c.ExportedUpTo[peerID] = messages[len(messages)-1].ID
	}
	return messages, left
}

// ListDelivery shows, per peer, what is not confirmed yet.
func (s *Service) ListDelivery(token, colonyID string) ([]domain.DeliveryStatus, error) {
	return readColony(s, token, colonyID, storage.Scope{Outbox: true}, func(_ *domain.AppState, actor *domain.User, colony *domain.Colony) ([]domain.DeliveryStatus, error) {
		if !canRelay(actor, colonyID) {
			return nil, domain.Forbidden("not allowed to see this colony's messages")
		}
		byPeer := map[string]*domain.DeliveryStatus{}
		peer := func(id string) *domain.DeliveryStatus {
			if byPeer[id] == nil {
				byPeer[id] = &domain.DeliveryStatus{PeerColonyID: id, PeerName: peerName(colony, id)}
			}
			return byPeer[id]
		}
		for _, e := range colony.Outbox {
			d := peer(e.ToColonyID)
			d.Unconfirmed++
			if d.OldestCreatedAt == "" || e.CreatedAt < d.OldestCreatedAt {
				d.OldestCreatedAt = e.CreatedAt
			}
		}
		for id, due := range colony.ReceiptsDue {
			peer(id).ReceiptsDue = due
		}
		out := make([]domain.DeliveryStatus, 0, len(byPeer))
		for _, d := range byPeer {
			out = append(out, *d)
		}
		sort.Slice(out, func(i, j int) bool { return out[i].PeerColonyID < out[j].PeerColonyID })
		return out, nil
	})
}

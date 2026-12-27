package service

import (
	"encoding/json"
	"maps"
	"slices"
	"strings"

	"interstellar-trade-platform/backend/internal/domain"
	"interstellar-trade-platform/backend/internal/storage"
)

type ReplaceKeyRequest struct {
	// Compromised: someone else may have the old key. It is not used again, not
	// even to announce the new one, so every peer needs the new card.
	Compromised bool `json:"compromised"`
}

// ReplaceColonyKey gives a colony a new signing key.
func (s *Service) ReplaceColonyKey(token, colonyID string, req ReplaceKeyRequest) (domain.ColonyView, error) {
	return updateColony(s, token, colonyID, storage.Scope{}, func(_ *domain.AppState, actor *domain.User, c *domain.Colony) (domain.ColonyView, error) {
		if !canManageColony(actor, colonyID) {
			return domain.ColonyView{}, domain.Forbidden("not allowed to replace this colony's key")
		}
		if c.PreviousKey != nil && !req.Compromised {
			return domain.ColonyView{}, domain.Conflict("the last replacement is not finished: some peers have not confirmed the new key; stop using the old key first")
		}
		pub, priv, err := generateEd25519Keypair()
		if err != nil {
			return domain.ColonyView{}, domain.InternalErr(err.Error())
		}
		if priv, err = domain.SealKey(c.KeyOwner(), priv); err != nil {
			return domain.ColonyView{}, domain.InternalErr(err.Error())
		}
		c.FormerKeys = append(c.FormerKeys, domain.FormerKey{PublicKey: c.PublicKey, ReplacedAt: domain.NowUTC(), Compromised: req.Compromised})
		old := &domain.PreviousKey{PublicKey: c.PublicKey, PrivateKey: c.PrivateKey, Peers: keyHolders(c)}
		c.PublicKey, c.PrivateKey, c.TrustedColonies[c.ID] = pub, priv, pub
		if err := appendLedger(c, "colony_key_replaced", actor.ID, map[string]any{"old_fingerprint": domain.Fingerprint(c.ID, old.PublicKey), "new_fingerprint": domain.Fingerprint(c.ID, pub), "compromised": req.Compromised}); err != nil {
			return domain.ColonyView{}, domain.InternalErr(err.Error())
		}
		if req.Compromised {
			missKey(c, old.Peers)
			dropPreviousKey(c)
			return toColonyView(c), nil
		}
		for id := range c.MissedKey { // they may not know the key replaced now either
			delete(old.Peers, id)
			c.MissedKey[id] = domain.NowUTC()
		}
		if len(old.Peers) == 0 {
			dropPreviousKey(c)
			return toColonyView(c), nil
		}
		c.PreviousKey = old
		signed, err := c.SignTerms(&domain.KeyChangeTerms{ColonyID: c.ID, PreviousPublicKey: old.PublicKey, PublicKey: pub})
		if err != nil {
			return domain.ColonyView{}, err
		}
		for _, peerID := range slices.Sorted(maps.Keys(old.Peers)) {
			env, err := newEnvelope(c, "key_change", peerID, domain.KeyChangePayload{Signed: signed}, domain.NowUTC())
			if err != nil {
				return domain.ColonyView{}, err
			}
			c.Outbox = append(c.Outbox, env)
		}
		return toColonyView(c), nil
	})
}

// keyHolders are the peers that may know c's key. Whether they do is unknown
// here: trust is one-directional, so this is everyone c ever trusted.
func keyHolders(c *domain.Colony) map[string]bool {
	peers := map[string]bool{}
	for id := range c.TrustedColonies {
		peers[id] = true
	}
	for id := range c.RevokedColonies {
		peers[id] = true
	}
	for _, e := range c.Outbox {
		peers[e.ToColonyID] = true
	}
	delete(peers, c.ID)
	return peers
}

// dropPreviousKey destroys the old key and withdraws what it still announced.
func dropPreviousKey(c *domain.Colony) {
	c.PreviousKey = nil
	c.Outbox = slices.DeleteFunc(c.Outbox, func(e *domain.Envelope) bool { return e.Type == "key_change" })
}

// missKey notes that the key which these peers know is about to be destroyed.
func missKey(c *domain.Colony, peers map[string]bool) {
	if c.MissedKey == nil {
		c.MissedKey = map[string]string{}
	}
	now := domain.NowUTC()
	for id := range peers {
		c.MissedKey[id] = now
	}
}

// RetireColonyKey stops using the old key at once. Peers that have not confirmed
// the new one refuse this colony's messages until they add its new card.
func (s *Service) RetireColonyKey(token, colonyID string) (domain.ColonyView, error) {
	return updateColony(s, token, colonyID, storage.Scope{}, func(_ *domain.AppState, actor *domain.User, c *domain.Colony) (domain.ColonyView, error) {
		if !canManageColony(actor, colonyID) {
			return domain.ColonyView{}, domain.Forbidden("not allowed to change this colony's key")
		}
		if c.PreviousKey == nil {
			return domain.ColonyView{}, domain.Conflict("this colony has no old key in use")
		}
		waiting := slices.Sorted(maps.Keys(c.PreviousKey.Peers))
		missKey(c, c.PreviousKey.Peers)
		dropPreviousKey(c)
		if err := appendLedger(c, "colony_key_retired", actor.ID, map[string]any{"unconfirmed_peers": waiting}); err != nil {
			return domain.ColonyView{}, domain.InternalErr(err.Error())
		}
		return toColonyView(c), nil
	})
}

type ConfirmPeerKeyRequest struct {
	PeerColonyID string `json:"peer_colony_id"`
	// Fingerprint of the new key, as the administrator compared it.
	Fingerprint string `json:"fingerprint"`
}

// ConfirmPeerKey accepts the new key that a peer announced.
func (s *Service) ConfirmPeerKey(token, colonyID string, req ConfirmPeerKeyRequest) (domain.ColonyView, error) {
	return updateColony(s, token, colonyID, storage.Scope{}, func(_ *domain.AppState, actor *domain.User, c *domain.Colony) (domain.ColonyView, error) {
		if !canManageColony(actor, colonyID) {
			return domain.ColonyView{}, domain.Forbidden("not allowed to change trust for this colony")
		}
		k := c.PeerKeys[req.PeerColonyID]
		old, trusted := peerKey(c, req.PeerColonyID)
		if k == nil || k.Announced == "" || old == "" {
			return domain.ColonyView{}, domain.Conflict("this peer has announced no new key")
		}
		key := k.Announced
		fingerprint := domain.Fingerprint(req.PeerColonyID, key)
		if !strings.EqualFold(strings.TrimSpace(req.Fingerprint), fingerprint) {
			return domain.ColonyView{}, domain.Conflict("this is not the fingerprint of the announced key")
		}
		if trusted {
			c.TrustedColonies[req.PeerColonyID] = key
		} else { // trust stays revoked, but trades in progress can finish
			c.RevokedColonies[req.PeerColonyID] = key
		}
		c.PeerKeys[req.PeerColonyID] = &domain.PeerKeys{Former: old}
		if err := peerKeyChanged(c, actor, req.PeerColonyID, "announcement"); err != nil {
			return domain.ColonyView{}, err
		}
		return toColonyView(c), nil
	})
}

// peerKeyChanged records that c now holds another key for a peer, and tells the
// peer, which then stops using its old one.
func peerKeyChanged(c *domain.Colony, actor *domain.User, peerID, source string) error {
	key, _ := peerKey(c, peerID)
	c.Outbox = slices.DeleteFunc(c.Outbox, func(e *domain.Envelope) bool { return e.Type == "key_confirmed" && e.ToColonyID == peerID })
	env, err := newEnvelope(c, "key_confirmed", peerID, domain.KeyConfirmedPayload{PublicKey: key}, domain.NowUTC())
	if err != nil {
		return err
	}
	c.Outbox = append(c.Outbox, env)
	if err := appendLedger(c, "peer_key_changed", actor.ID, map[string]any{"peer_colony_id": peerID, "fingerprint": domain.Fingerprint(peerID, key), "source": source}); err != nil {
		return domain.InternalErr(err.Error())
	}
	return nil
}

// importKeyChange notes a peer's new key for an administrator to confirm.
func importKeyChange(c *domain.Colony, sourceID string, env *domain.Envelope) (bool, error) {
	var p domain.KeyChangePayload
	if err := readPayload(env, &p); err != nil {
		return false, err
	}
	var terms domain.KeyChangeTerms
	if p.Signed == nil {
		return false, domain.BadRequest("the announcement is not signed with the new key")
	}
	if err := domain.ParseTerms(p.Signed.Text, &terms); err != nil {
		return false, err
	}
	if terms.ColonyID != sourceID || terms.PublicKey != p.Signed.PublicKey {
		return false, domain.BadRequest("the announcement is about another colony or key")
	}
	if err := p.Signed.VerifyTerms(&terms); err != nil {
		return false, err
	}
	current, _ := peerKey(c, sourceID)
	if terms.PublicKey == current {
		return false, nil
	}
	if terms.PreviousPublicKey != current {
		return false, domain.BadRequest("the announcement replaces a key that this colony does not hold")
	}
	if c.PeerKeys == nil {
		c.PeerKeys = map[string]*domain.PeerKeys{}
	}
	c.PeerKeys[sourceID] = &domain.PeerKeys{Announced: terms.PublicKey, AnnouncedAt: domain.NowUTC()}
	if err := appendLedger(c, "peer_key_announced", "", map[string]any{"peer_colony_id": sourceID, "fingerprint": domain.Fingerprint(sourceID, terms.PublicKey)}); err != nil {
		return false, domain.InternalErr(err.Error())
	}
	return true, nil
}

// importKeyConfirmed moves a peer to this colony's new key.
func importKeyConfirmed(c *domain.Colony, sourceID string, env *domain.Envelope) (bool, error) {
	var p domain.KeyConfirmedPayload
	if err := readPayload(env, &p); err != nil {
		return false, err
	}
	if !c.EverHadKey(p.PublicKey) {
		return false, hold("the peer took over a key that was never this colony's (fingerprint " + domain.Fingerprint(c.ID, p.PublicKey) + "); someone may be posing as this colony, so warn the peer")
	}
	if p.PublicKey == c.PublicKey {
		delete(c.MissedKey, sourceID)
	}
	if p.PublicKey != c.PublicKey || c.PreviousKey == nil || !c.PreviousKey.Peers[sourceID] {
		return false, nil
	}
	delete(c.PreviousKey.Peers, sourceID)
	if len(c.PreviousKey.Peers) == 0 {
		dropPreviousKey(c)
	}
	if err := appendLedger(c, "colony_key_confirmed", "", map[string]any{"peer_colony_id": sourceID, "old_key_destroyed": c.PreviousKey == nil}); err != nil {
		return false, domain.InternalErr(err.Error())
	}
	return true, nil
}

// sourceKeys checks signatures of one bundle's source.
type sourceKeys struct {
	current, former string
	currentUsed     bool
}

func (k *sourceKeys) check(verify func(key string) error) error {
	err := verify(k.current)
	if err == nil {
		k.currentUsed = true
		return nil
	}
	if k.former != "" && verify(k.former) == nil {
		return nil
	}
	return err
}

func readPayload(env *domain.Envelope, out any) error {
	if err := json.Unmarshal(env.Payload, out); err != nil {
		return domain.BadRequest("invalid " + env.Type + " payload")
	}
	return nil
}

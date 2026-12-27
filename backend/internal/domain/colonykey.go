package domain

// Replacing a colony's signing key. The colony creates a new key and announces it
// to its peers in a message signed with both. It keeps signing with the old key
// for each peer until that peer confirms the new one, so trading never stops. The
// last confirmation destroys the old key. See docs/signing-keys-design.md.

// PreviousKey is the colony's old key while peers still rely on it.
type PreviousKey struct {
	PublicKey  string `json:"public_key"`
	PrivateKey string `json:"private_key"`
	// Peers do not know the new key yet, as far as this colony can tell.
	Peers map[string]bool `json:"peers"`
}

// FormerKey is a key that this colony no longer signs with.
type FormerKey struct {
	PublicKey   string `json:"public_key"`
	ReplacedAt  string `json:"replaced_at"`
	Compromised bool   `json:"compromised,omitempty"`
}

// PeerKeys is what a colony knows about a peer's change of key.
type PeerKeys struct {
	// Announced was signed with the key this colony holds, and waits for an
	// administrator: whoever stole that key could have announced it too.
	Announced   string `json:"announced,omitempty"`
	AnnouncedAt string `json:"announced_at,omitempty"`
	// Former is still accepted, for messages on their way, until the first one
	// arrives that is signed with the new key.
	Former string `json:"former,omitempty"`
}

// KeyChangePayload announces a new colony key. The envelope is signed with the
// old key, the text with the new one.
type KeyChangePayload struct {
	Signed *SignedText `json:"signed"`
}

// KeyConfirmedPayload tells a colony which of its keys the sender now holds.
type KeyConfirmedPayload struct {
	PublicKey string `json:"public_key"`
}

// KeyChangeTerms are signed with the new key.
type KeyChangeTerms struct {
	ColonyID          string
	PreviousPublicKey string
	PublicKey         string
}

func (p *KeyChangeTerms) signedAs() (string, []signedField) {
	return "itp/colony-key/v1", []signedField{
		{name: "colony_id", text: &p.ColonyID},
		{name: "previous_public_key", text: &p.PreviousPublicKey},
		{name: "public_key", text: &p.PublicKey},
	}
}

// SignFor signs a message to a peer with the key that this peer knows.
func (c *Colony) SignFor(peerID string, signable any) (string, error) {
	if p := c.PreviousKey; p != nil && p.Peers[peerID] {
		return signAs(c.KeyOwner(), p.PrivateKey, signable)
	}
	return signAs(c.KeyOwner(), c.PrivateKey, signable)
}

// SignTerms signs terms with the colony's current key.
func (c *Colony) SignTerms(t SignedTerms) (*SignedText, error) {
	return signTerms(c.KeyOwner(), c.PrivateKey, c.PublicKey, t)
}

// EverHadKey reports whether a public key is or was the colony's own.
func (c *Colony) EverHadKey(publicKey string) bool {
	for _, k := range c.FormerKeys {
		if k.PublicKey == publicKey {
			return true
		}
	}
	return publicKey == c.PublicKey
}

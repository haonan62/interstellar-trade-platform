package domain

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"strings"
)

// ColonyCard introduces a colony to an administrator of another one. The name
// is only a label: identity is the ID and key, which the fingerprint covers.
type ColonyCard struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	PublicKey   string `json:"public_key"`
	Fingerprint string `json:"fingerprint"`
	// ConfirmKey asks whoever trusts this card to say so. The colony has replaced
	// its key and signs with the old one for peers it has not heard from.
	ConfirmKey bool `json:"confirm_key,omitempty"`
}

// Fingerprint is a short form of a colony's ID and key for people to compare
// over another channel: 128 bits of SHA-256 in groups of four hex digits.
func Fingerprint(colonyID, publicKey string) string {
	sum := sha256.Sum256([]byte(colonyID + "\n" + publicKey))
	h := hex.EncodeToString(sum[:16])
	groups := make([]string, 0, 8)
	for i := 0; i < len(h); i += 4 {
		groups = append(groups, h[i:i+4])
	}
	return strings.Join(groups, "-")
}

// Validate checks that the card is complete and matches its fingerprint. It
// cannot tell whether the card is genuine; comparing the fingerprint does.
func (c ColonyCard) Validate() error {
	if c.ID == "" || len(c.ID) > 100 || c.Name == "" || len(c.Name) > 400 {
		return fmt.Errorf("card needs a colony id and name")
	}
	key, err := base64.StdEncoding.DecodeString(c.PublicKey)
	if err != nil || len(key) != ed25519.PublicKeySize {
		return fmt.Errorf("card has an invalid public key")
	}
	if !strings.EqualFold(c.Fingerprint, Fingerprint(c.ID, c.PublicKey)) {
		return fmt.Errorf("card does not match its fingerprint; it was changed or copied incompletely")
	}
	return nil
}

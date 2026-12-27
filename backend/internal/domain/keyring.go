package domain

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
)

// Signing keys are stored encrypted ("sealed") with a master key that is kept
// outside the data. They stay sealed in memory and in every store, and are opened
// only to sign. A copy of the database or a backup is then not enough to sign as a
// colony or a user. It does not protect against someone who controls the server.

const sealedPrefix = "sealed:v1:"

// Keyring holds the master keys. New keys are sealed with the current one; the
// others only open keys that were sealed before it was changed.
type Keyring struct {
	current string
	keys    map[string]cipher.AEAD
}

var keyring atomic.Pointer[Keyring]

// SetKeyring installs the master keys for this process; nil stores signing keys
// in plain text.
func SetKeyring(k *Keyring) { keyring.Store(k) }

// NewKeyring reads base64-encoded 32-byte master keys.
func NewKeyring(current string, previous ...string) (*Keyring, error) {
	k := &Keyring{keys: map[string]cipher.AEAD{}}
	for i, s := range append([]string{current}, previous...) {
		raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(s))
		if err != nil || len(raw) != 32 {
			return nil, errors.New("a master key must be 32 bytes in base64, for example from: openssl rand -base64 32")
		}
		block, err := aes.NewCipher(raw)
		if err != nil {
			return nil, err
		}
		aead, err := cipher.NewGCM(block)
		if err != nil {
			return nil, err
		}
		sum := sha256.Sum256(append([]byte("itp master key id\n"), raw...))
		id := hex.EncodeToString(sum[:4])
		k.keys[id] = aead
		if i == 0 {
			k.current = id
		}
	}
	return k, nil
}

// SealKey encrypts a private key for its owner. The owner is authenticated, so a
// sealed key copied to another colony or user does not open there.
func SealKey(owner, privateKey string) (string, error) {
	k := keyring.Load()
	if k == nil {
		return privateKey, nil
	}
	aead := k.keys[k.current]
	nonce := make([]byte, aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return "", err
	}
	return sealedPrefix + k.current + ":" + base64.StdEncoding.EncodeToString(aead.Seal(nonce, nonce, []byte(privateKey), []byte(owner))), nil
}

func openKey(owner, stored string) (string, error) {
	rest, sealed := strings.CutPrefix(stored, sealedPrefix)
	if !sealed {
		return stored, nil
	}
	id, data, _ := strings.Cut(rest, ":")
	k := keyring.Load()
	if k == nil {
		return "", errors.New("signing keys are encrypted, but no master key is configured")
	}
	aead := k.keys[id]
	if aead == nil {
		return "", fmt.Errorf("signing key is encrypted with master key %s, which is not configured", id)
	}
	raw, err := base64.StdEncoding.DecodeString(data)
	if err != nil || len(raw) < aead.NonceSize() {
		return "", errors.New("encrypted signing key is damaged")
	}
	plain, err := aead.Open(nil, raw[:aead.NonceSize()], raw[aead.NonceSize():], []byte(owner))
	if err != nil {
		return "", errors.New("encrypted signing key is damaged or belongs to someone else")
	}
	return string(plain), nil
}

// ResealKey returns stored sealed with the current master key, and whether that
// changed it. It fails if the key cannot be opened or does not match publicKey.
func ResealKey(owner, stored, publicKey string) (string, bool, error) {
	plain, err := openKey(owner, stored)
	if err != nil {
		return "", false, err
	}
	raw, err := base64.StdEncoding.DecodeString(plain)
	if err != nil || len(raw) != ed25519.PrivateKeySize {
		return "", false, errors.New("signing key is not valid")
	}
	if pub := ed25519.PrivateKey(raw).Public().(ed25519.PublicKey); base64.StdEncoding.EncodeToString(pub) != publicKey {
		return "", false, errors.New("signing key does not match the public key")
	}
	k := keyring.Load()
	if k == nil || strings.HasPrefix(stored, sealedPrefix+k.current+":") {
		return stored, false, nil
	}
	out, err := SealKey(owner, plain)
	return out, err == nil, err
}

// KeyOwner names the owner that a sealed key is bound to.
func (c *Colony) KeyOwner() string { return "colony/" + c.ID }

// KeyOwner names the owner that a sealed key is bound to.
func (u *User) KeyOwner() string { return "user/" + u.ID }

// Sign signs for the colony.
func (c *Colony) Sign(signable any) (string, error) {
	return signAs(c.KeyOwner(), c.PrivateKey, signable)
}

func signAs(owner, stored string, signable any) (string, error) {
	payload, err := json.Marshal(signable)
	if err != nil {
		return "", err
	}
	return signBytes(owner, stored, payload)
}

func signBytes(owner, stored string, message []byte) (string, error) {
	key, err := openKey(owner, stored)
	if err != nil {
		return "", err
	}
	raw, err := base64.StdEncoding.DecodeString(key)
	if err != nil || len(raw) != ed25519.PrivateKeySize { // ed25519.Sign panics on these
		return "", errors.New("invalid private key")
	}
	return base64.StdEncoding.EncodeToString(ed25519.Sign(raw, message)), nil
}

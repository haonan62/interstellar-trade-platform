package domain

import (
	"crypto/ed25519"
	"encoding/base64"
)

// Device is a signing key that a user keeps on one device; this server only has
// the public half. A revoked device stays in the list: it shows whose key signed
// older trades, and the server never signs for a user who ever had a device.
type Device struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	PublicKey string `json:"public_key"`
	CreatedAt string `json:"created_at"`
	RevokedAt string `json:"revoked_at,omitempty"`
}

// DeviceTerms are signed with a new key to register it. This proves that the
// device can sign before the server stops signing for the user.
type DeviceTerms struct {
	UserID string
	Name   string
}

func (p *DeviceTerms) signedAs() (string, []signedField) {
	return "itp/device/v1", []signedField{
		{name: "user_id", text: &p.UserID},
		{name: "name", text: &p.Name},
	}
}

// SignsOnDevice reports whether only the user's own devices may sign for them.
func (u *User) SignsOnDevice() bool { return len(u.Devices) > 0 }

// ActiveDevice returns the user's device with this key, unless it was revoked.
func (u *User) ActiveDevice(publicKey string) *Device {
	for _, d := range u.Devices {
		if d.PublicKey == publicKey && d.RevokedAt == "" {
			return d
		}
	}
	return nil
}

// VerifyTerms checks that s is a valid signature over exactly these terms. The
// encoding must be canonical, because s is stored and sent on.
func (s *SignedText) VerifyTerms(t SignedTerms) error {
	want, err := RenderTerms(t)
	if err != nil {
		return err
	}
	if s.Text != want {
		return BadRequest("the signed text does not match the request; it should be:\n" + want)
	}
	if !canonicalBase64(s.PublicKey, ed25519.PublicKeySize) || !canonicalBase64(s.Signature, ed25519.SignatureSize) || s.Verify() != nil {
		return BadRequest("invalid signature")
	}
	return nil
}

func canonicalBase64(s string, size int) bool {
	raw, err := base64.StdEncoding.DecodeString(s)
	return err == nil && len(raw) == size && base64.StdEncoding.EncodeToString(raw) == s
}

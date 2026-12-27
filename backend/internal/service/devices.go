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

const (
	maxDevices       = 10 // that can sign
	maxDeviceRecords = 50 // including revoked ones
	maxDeviceName    = 60

	// signingWindow is how old a user's signature may be when it is submitted.
	signingWindow = 10 * time.Minute
	// clockSkew is how far ahead the clock of a signing script may be.
	clockSkew = time.Minute
)

type RegisterDeviceRequest struct {
	Password string `json:"password"`
	TOTPCode string `json:"totp_code,omitempty"`
	Name     string `json:"name"`
	// Signed is the text itp/device/v1, signed with the new key.
	Signed *domain.SignedText `json:"signed"`
}

// SignRequest is the body of a request that a user may sign on their device.
type SignRequest struct {
	Signed *domain.SignedText `json:"signed,omitempty"`
}

// DraftText is a text for the user to check and sign.
type DraftText struct {
	Text string `json:"text"`
}

func draft(t domain.SignedTerms) (DraftText, error) {
	text, err := domain.RenderTerms(t)
	return DraftText{Text: text}, err
}

// userSignature returns the signature of owner over terms: the one they made on
// a device, or the server's own for users who never registered a device.
func userSignature(actor, owner *domain.User, terms domain.SignedTerms, signed *domain.SignedText) (*domain.SignedText, error) {
	if signed == nil {
		switch {
		case !owner.SignsOnDevice():
			return owner.SignTerms(terms)
		case actor.ID != owner.ID:
			return nil, domain.Forbidden("this user signs on their own devices; nobody can sign for them")
		}
		e := domain.Conflict("this must be signed on one of your devices")
		e.Code = "signature_required"
		return nil, e
	}
	if actor.ID != owner.ID {
		return nil, domain.Forbidden("only the user who signed can submit this")
	}
	if owner.ActiveDevice(signed.PublicKey) == nil {
		return nil, domain.Forbidden("this device is not registered or was revoked; add it to your signing devices first")
	}
	if err := signed.VerifyTerms(terms); err != nil {
		return nil, err
	}
	return signed, nil
}

// signingTime reads the time in a signed text. It must be recent, so that a
// signature cannot be kept and submitted much later.
func signingTime(value string) (time.Time, error) {
	at, err := time.Parse(time.RFC3339, value)
	now := domain.NowFn()
	if err != nil || at.Before(now.Add(-signingWindow)) || at.After(now.Add(clockSkew)) {
		return time.Time{}, domain.BadRequest(fmt.Sprintf("the time in the signed text must be within the last %d minutes", int(signingWindow/time.Minute)))
	}
	return at.UTC(), nil
}

// ListDevices returns the actor's devices, revoked ones included.
func (s *Service) ListDevices(token string) ([]domain.Device, error) {
	return storage.StoreReadScoped(s.store, storage.Scope{Tokens: []string{token}}, func(state *domain.AppState) ([]domain.Device, error) {
		actor, err := actorFromToken(state, token)
		if err != nil {
			return nil, err
		}
		out := []domain.Device{}
		for _, d := range actor.Devices {
			out = append(out, *d)
		}
		return out, nil
	})
}

// RegisterDevice adds a device key for the actor. It asks for the password (and
// one-time code) again, so that a stolen session cannot add a key. All failures
// are 403: to the UI, 401 means that the session is gone.
func (s *Service) RegisterDevice(token string, req RegisterDeviceRequest) (domain.Device, error) {
	name := strings.TrimSpace(req.Name)
	if name == "" || utf8.RuneCountInString(name) > maxDeviceName || !domain.OneLine(name) {
		return domain.Device{}, domain.BadRequest(fmt.Sprintf("the device needs a name of at most %d characters", maxDeviceName))
	}
	if req.Signed == nil {
		return domain.Device{}, domain.BadRequest("signed is required")
	}
	if len(req.Password) > domain.MaxPasswordLen {
		return domain.Device{}, domain.Forbidden("wrong password")
	}
	c, err := storage.StoreReadScoped(s.store, storage.Scope{Tokens: []string{token}}, func(state *domain.AppState) (domain.User, error) {
		u, err := actorFromToken(state, token)
		if err != nil {
			return domain.User{}, err
		}
		if domain.IsLocked(u) {
			return domain.User{}, domain.Forbidden("too many failed attempts; try again later")
		}
		return *u, nil
	})
	if err != nil {
		return domain.Device{}, err
	}
	if err := req.Signed.VerifyTerms(&domain.DeviceTerms{UserID: c.ID, Name: name}); err != nil {
		return domain.Device{}, err
	}
	if ok, _ := domain.VerifyPassword(req.Password, c.PasswordSalt, c.PasswordHash); !ok {
		s.noteLoginFailure(c.ID)
		return domain.Device{}, domain.Forbidden("wrong password")
	}
	badCode := domain.Forbidden("the one-time code is wrong or was already used; wait for the next one")
	if c.MFAEnabled && domain.VerifyTOTP(c.MFASecret, req.TOTPCode, c.MFALastStep) == 0 {
		if strings.TrimSpace(req.TOTPCode) != "" {
			s.noteLoginFailure(c.ID)
		}
		return domain.Device{}, badCode
	}
	return storage.StoreUpdateScoped(s.store, storage.Scope{Tokens: []string{token}}, func(state *domain.AppState) (domain.Device, error) {
		u, err := actorFromToken(state, token)
		if err != nil {
			return domain.Device{}, err
		}
		if u.PasswordHash != c.PasswordHash || domain.IsLocked(u) {
			return domain.Device{}, domain.Conflict("the account changed meanwhile; retry")
		}
		active := 0
		for _, d := range u.Devices {
			if d.PublicKey == req.Signed.PublicKey {
				return domain.Device{}, domain.Conflict("this key is or was registered already")
			}
			if d.RevokedAt == "" {
				active++
			}
		}
		if active >= maxDevices {
			return domain.Device{}, domain.Conflict(fmt.Sprintf("at most %d devices; revoke one first", maxDevices))
		}
		if u.MFAEnabled {
			step := domain.VerifyTOTP(u.MFASecret, req.TOTPCode, u.MFALastStep)
			if step == 0 {
				return domain.Device{}, badCode
			}
			u.MFALastStep = step
		}
		id, err := domain.NewID("dev")
		if err != nil {
			return domain.Device{}, domain.InternalErr(err.Error())
		}
		d := &domain.Device{ID: id, Name: name, PublicKey: req.Signed.PublicKey, CreatedAt: domain.NowUTC()}
		if len(u.Devices) >= maxDeviceRecords { // forget the oldest revoked one
			oldest := slices.IndexFunc(u.Devices, func(d *domain.Device) bool { return d.RevokedAt != "" })
			u.Devices = slices.Delete(u.Devices, oldest, oldest+1)
		}
		u.Devices = append(u.Devices, d)
		return *d, nil
	})
}

// RevokeDevice stops one of the actor's devices from signing. What it signed
// before stays valid.
func (s *Service) RevokeDevice(token, deviceID string) (domain.Device, error) {
	return storage.StoreUpdateScoped(s.store, storage.Scope{Tokens: []string{token}}, func(state *domain.AppState) (domain.Device, error) {
		actor, err := actorFromToken(state, token)
		if err != nil {
			return domain.Device{}, err
		}
		for _, d := range actor.Devices {
			if d.ID == deviceID {
				if d.RevokedAt == "" {
					d.RevokedAt = domain.NowUTC()
				}
				return *d, nil
			}
		}
		return domain.Device{}, domain.NotFound("device not found")
	})
}

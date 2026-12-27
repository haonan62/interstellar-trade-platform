package service

import (
	"fmt"

	"interstellar-trade-platform/backend/internal/domain"
	"interstellar-trade-platform/backend/internal/storage"
)

// ProtectKeys runs at start-up, before the first request. It fails if any signing
// key cannot be used with the configured master keys, and seals those that are in
// plain text or use an older master key. It returns how many it sealed.
func (s *Service) ProtectKeys() (int, error) {
	n, err := storage.StoreRead(s.store, resealKeys(false))
	if err != nil || n == 0 {
		return 0, err
	}
	return storage.StoreUpdate(s.store, resealKeys(true))
}

func resealKeys(write bool) func(*domain.AppState) (int, error) {
	return func(state *domain.AppState) (int, error) {
		n := 0
		reseal := func(owner string, key *string, publicKey string) error {
			sealed, changed, err := domain.ResealKey(owner, *key, publicKey)
			if err != nil {
				return fmt.Errorf("%s: %w", owner, err)
			}
			if changed {
				n++
				if write {
					*key = sealed
				}
			}
			return nil
		}
		for _, c := range state.Colonies {
			if err := reseal(c.KeyOwner(), &c.PrivateKey, c.PublicKey); err != nil {
				return 0, err
			}
			if p := c.PreviousKey; p != nil {
				if err := reseal(c.KeyOwner(), &p.PrivateKey, p.PublicKey); err != nil {
					return 0, err
				}
			}
		}
		for _, u := range state.Users {
			if err := reseal(u.KeyOwner(), &u.PrivateKey, u.PublicKey); err != nil {
				return 0, err
			}
		}
		return n, nil
	}
}

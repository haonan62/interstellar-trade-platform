package service

import (
	"context"

	"interstellar-trade-platform/backend/internal/domain"
	"interstellar-trade-platform/backend/internal/storage"
)

// RunIntegrityCheck verifies all ledgers and the money supply and keeps the
// report for LastIntegrity. The server calls it at start-up and on a timer.
func (s *Service) RunIntegrityCheck(ctx context.Context) (domain.IntegrityReport, error) {
	r, err := s.store.CheckIntegrity(ctx)
	if err != nil {
		return domain.IntegrityReport{}, err
	}
	s.lastIntegrity.Store(&r)
	return r, nil
}

// LastIntegrity returns this process's latest report. Users see their own
// colony; the platform-wide money totals are for super_admin.
func (s *Service) LastIntegrity(token string) (domain.IntegrityReport, error) {
	return storage.StoreReadScoped(s.store, storage.Scope{Tokens: []string{token}}, func(state *domain.AppState) (domain.IntegrityReport, error) {
		actor, err := actorFromToken(state, token)
		if err != nil {
			return domain.IntegrityReport{}, err
		}
		last := s.lastIntegrity.Load()
		if last == nil {
			return domain.IntegrityReport{}, domain.NotFound("no integrity check has completed yet")
		}
		if domain.HasRole(actor, "super_admin") {
			return *last, nil
		}
		out := domain.IntegrityReport{CheckedAt: last.CheckedAt, Colonies: []domain.ColonyIntegrity{}}
		for _, c := range last.Colonies {
			if c.ColonyID == actor.ColonyID {
				out.Colonies = append(out.Colonies, c)
			}
		}
		out.Finish()
		return out, nil
	})
}

package integration

import (
	"testing"

	"interstellar-trade-platform/backend/internal/domain"
)

// books returns Earth's claim on Mars and Mars's obligation to Earth.
func (f *fixture) books(t *testing.T) (claim, obligation int64) {
	t.Helper()
	f.read(t, func(s *domain.AppState) {
		claim, obligation = s.Colonies[f.earth].NetClaims[f.mars], s.Colonies[f.mars].NetObligations[f.earth]
	})
	return claim, obligation
}

// checkPairs: between two colonies, claims minus obligations is exactly what is
// credited but whose settlement has not been imported yet.
func (f *fixture) checkPairs(t *testing.T) {
	t.Helper()
	f.read(t, func(s *domain.AppState) {
		for sid, sc := range s.Colonies {
			for bid, bc := range s.Colonies {
				transit := int64(0)
				for _, tr := range s.Trades {
					if o := s.Trade(sid, tr.ID); tr.ColonyID == bid && tr.SellerColonyID == sid && tr.InEscrow() && o.Status == domain.StatusCredited {
						transit += tr.Price
					}
				}
				if got := sc.NetClaims[bid] - bc.NetObligations[sid]; got != transit {
					t.Errorf("%s on %s: claims - obligations = %d, in transit %d", sc.Name, bc.Name, got, transit)
				}
			}
		}
	})
}

func (f *fixture) wantBooks(t *testing.T, when string, claim, obligation int64) {
	t.Helper()
	if c, o := f.books(t); c != claim || o != obligation {
		t.Errorf("%s: claim %d obligation %d, want %d and %d", when, c, o, claim, obligation)
	}
	if r := f.integrity(t); !r.OK {
		t.Errorf("%s: %v", when, r.Err())
	}
}

func TestEachColonyWritesOnlyItsOwnBooks(t *testing.T) {
	f := newFixture(t)
	f.acceptedTrade(t, 100)
	f.wantBooks(t, "accepted", 0, 0)
	if _, err := f.importInto(f.earth, f.export(t, f.mars, f.earth)); err != nil {
		t.Fatal(err)
	}
	f.wantBooks(t, "credited", 100, 0)
	settlement := f.export(t, f.earth, f.mars)
	for _, when := range []string{"settled", "settlement delivered twice"} {
		if _, err := f.importInto(f.mars, settlement); err != nil {
			t.Fatal(err)
		}
		f.wantBooks(t, when, 100, 100)
	}
}

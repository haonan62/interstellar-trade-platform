package integration

import (
	"context"
	"os"
	"strings"
	"testing"

	"interstellar-trade-platform/backend/internal/domain"
	"interstellar-trade-platform/backend/internal/service"
	"interstellar-trade-platform/backend/internal/storage"
)

// books returns Earth's claim on Mars and Mars's obligation to Earth.
func (f *fixture) books(t *testing.T) (claim, obligation int64) {
	t.Helper()
	v, err := storage.StoreRead(f.svc.Store(), func(s *domain.AppState) ([2]int64, error) {
		return [2]int64{s.Colonies[f.earth].NetClaims[f.mars], s.Colonies[f.mars].NetObligations[f.earth]}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return v[0], v[1]
}

// checkPairs: between two colonies, claims minus obligations is exactly what is
// credited but whose settlement has not been imported yet.
func (f *fixture) checkPairs(t *testing.T) {
	t.Helper()
	_, _ = storage.StoreRead(f.svc.Store(), func(s *domain.AppState) (struct{}, error) {
		for sid, sc := range s.Colonies {
			for bid, bc := range s.Colonies {
				transit := int64(0)
				for _, tr := range s.Trades {
					if tr.SellerColonyID == sid && tr.BuyerColonyID == bid && tr.Status == domain.StatusSettlementPendingExport {
						transit += tr.Price
					}
				}
				if got := sc.NetClaims[bid] - bc.NetObligations[sid]; got != transit {
					t.Errorf("%s on %s: claims - obligations = %d, in transit %d", sc.Name, bc.Name, got, transit)
				}
			}
		}
		return struct{}{}, nil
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

// inTransit returns a fixture whose data looks as an older version left it: one
// settled trade (100) and one credited trade (40) already counted as a debt.
func inTransit(t *testing.T) (*fixture, domain.Bundle) {
	t.Helper()
	f := newFixture(t)
	_, _ = f.completeTrade(t, 100)
	f.acceptedTrade(t, 40)
	if _, err := f.importInto(f.earth, f.export(t, f.mars, f.earth)); err != nil {
		t.Fatal(err)
	}
	settlement := f.export(t, f.earth, f.mars)
	if _, err := storage.StoreUpdate(f.svc.Store(), func(s *domain.AppState) (struct{}, error) {
		s.Colonies[f.mars].NetObligations[f.earth] += 40
		return struct{}{}, nil
	}); err != nil {
		t.Fatal(err)
	}
	if f.integrity(t).OK {
		t.Fatal("test setup: old books should not balance before the upgrade")
	}
	return f, settlement
}

func (f *fixture) finishTransit(t *testing.T, settlement domain.Bundle) {
	t.Helper()
	f.wantBooks(t, "upgraded", 140, 100)
	if _, err := f.importInto(f.mars, settlement); err != nil {
		t.Fatal(err)
	}
	f.wantBooks(t, "settled after the upgrade", 140, 140)
}

func TestUpgradeCorrectsBooksInStateFile(t *testing.T) {
	skipOnPG(t, "state-file upgrade")
	f, settlement := inTransit(t)
	b, err := os.ReadFile(f.statePath)
	if err != nil {
		t.Fatal(err)
	}
	old := strings.Replace(string(b), `"books_version": 1`, `"books_version": 0`, 1)
	if old == string(b) {
		t.Fatal("books_version not found in the state file")
	}
	if err := os.WriteFile(f.statePath, []byte(old), 0o600); err != nil {
		t.Fatal(err)
	}
	reopen := func() {
		st, err := storage.NewStore(f.statePath)
		if err != nil {
			t.Fatal(err)
		}
		f.svc = service.NewService(st)
	}
	reopen()
	if _, err := f.svc.Mint(f.admin, service.MintRequest{ColonyID: f.mars, UserID: f.buyer, Amount: 1}); err != nil { // saves the file
		t.Fatal(err)
	}
	reopen() // must not be corrected twice
	f.finishTransit(t, settlement)
}

func TestUpgradeCorrectsBooksInPostgres(t *testing.T) {
	onlyOnPG(t)
	f, settlement := inTransit(t)
	sql, err := os.ReadFile("../../internal/storage/migrations/003_local_books.sql")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.Store().DB().ExecContext(context.Background(), string(sql)); err != nil {
		t.Fatal(err)
	}
	f.finishTransit(t, settlement)
}

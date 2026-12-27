package integration

import (
	"context"
	"net/http"
	"os"
	"strings"
	"testing"

	"interstellar-trade-platform/backend/internal/domain"
	"interstellar-trade-platform/backend/internal/service"
	"interstellar-trade-platform/backend/internal/storage"
)

func (f *fixture) integrity(t *testing.T) domain.IntegrityReport {
	t.Helper()
	r, err := f.svc.RunIntegrityCheck(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func TestIntegrityPassesOnHealthyState(t *testing.T) {
	f := newFixture(t)
	_, _ = f.completeTrade(t, 100)
	f.acceptedTrade(t, 50) // leaves money in escrow
	r := f.integrity(t)
	if !r.OK || r.Err() != nil {
		t.Fatalf("healthy state reported as broken: %+v", r)
	}
	if r.Money.Escrow != 50 || r.Money.Minted != 1000 || len(r.Colonies) != 2 || r.Colonies[0].Entries == 0 {
		t.Fatalf("report %+v money %+v", r, r.Money)
	}
}

// corrupt edits the data behind the application's back.
func (f *fixture) corrupt(t *testing.T, fileFrom, fileTo, sql string, args ...any) {
	t.Helper()
	if usingPG() {
		if err := f.exec(t, sql, args...); err != nil {
			t.Fatal(err)
		}
		return
	}
	b, err := os.ReadFile(f.statePath)
	if err != nil {
		t.Fatal(err)
	}
	out := strings.Replace(string(b), fileFrom, fileTo, 1)
	if out == string(b) {
		t.Fatalf("%q not found in the state file", fileFrom)
	}
	if err := os.WriteFile(f.statePath, []byte(out), 0o600); err != nil {
		t.Fatal(err)
	}
	st, err := storage.NewStore(f.statePath)
	if err != nil {
		t.Fatal(err)
	}
	f.svc = service.NewService(st)
}

func TestIntegrityFindsEditedLedgerEntry(t *testing.T) {
	f := newFixture(t)
	f.corrupt(t, `"amount": 1000`, `"amount": 9999`,
		`UPDATE ledger_entries SET doc = replace(doc::text, '"amount":1000', '"amount":9999')::json WHERE colony_id = $1`, f.mars)
	r := f.integrity(t)
	if r.OK {
		t.Fatal("edited ledger entry not detected")
	}
	for _, c := range r.Colonies {
		if (c.Problem != "") != (c.ColonyID == f.mars) {
			t.Fatalf("wrong colony blamed: %+v", r.Colonies)
		}
	}
}

func TestIntegrityFindsEditedBalance(t *testing.T) {
	f := newFixture(t)
	f.corrupt(t, `"balance": 1000`, `"balance": 1001`,
		`UPDATE accounts SET balance = balance + 1 WHERE colony_id = $1 AND user_id = $2`, f.mars, f.buyer)
	r := f.integrity(t)
	if r.OK || r.Money.Problem == "" {
		t.Fatalf("money from nowhere not detected: %+v", r.Money)
	}
	for _, c := range r.Colonies {
		if (c.Books.Problem != "") != (c.ColonyID == f.mars) {
			t.Fatalf("wrong colony's books blamed: %+v", r.Colonies)
		}
	}
}

func TestIntegrityFindsMissingLastEntry(t *testing.T) {
	onlyOnPG(t)
	f := newFixture(t)
	if err := f.exec(t, `DELETE FROM ledger_entries WHERE colony_id = $1 AND seq = (SELECT max(seq) FROM ledger_entries WHERE colony_id = $1)`, f.mars); err != nil {
		t.Fatal(err)
	}
	if f.integrity(t).OK {
		t.Fatal("truncated ledger not detected")
	}
}

func TestIntegrityReportIsScoped(t *testing.T) {
	f := newFixture(t)
	_, err := f.svc.LastIntegrity(f.admin)
	wantStatus(t, err, http.StatusNotFound, "before the first check")
	f.integrity(t)
	if r, err := f.svc.LastIntegrity(f.admin); err != nil || r.Money == nil || len(r.Colonies) != 2 {
		t.Fatalf("super_admin: %+v %v", r, err)
	}
	r, err := f.svc.LastIntegrity(f.login(t, "seller"))
	if err != nil || !r.OK || r.Money != nil || len(r.Colonies) != 1 || r.Colonies[0].ColonyID != f.earth {
		t.Fatalf("trader: %+v %v", r, err)
	}
}

// ---- trust revocation ----

func (f *fixture) revoke(t *testing.T, colony, peer string) {
	t.Helper()
	if _, err := f.svc.RevokeTrust(f.admin, colony, service.RevokeTrustRequest{PeerColonyID: peer}); err != nil {
		t.Fatal(err)
	}
}

func TestRevokeTrustRules(t *testing.T) {
	f := newFixture(t)
	marsAdmin, _ := f.secondAdmin(t, f.mars, "marsadmin")
	_, err := f.svc.RevokeTrust(marsAdmin, f.earth, service.RevokeTrustRequest{PeerColonyID: f.mars})
	wantStatus(t, err, http.StatusForbidden, "another colony's admin")
	_, err = f.svc.RevokeTrust(f.admin, f.earth, service.RevokeTrustRequest{PeerColonyID: f.earth})
	wantStatus(t, err, http.StatusBadRequest, "self")
	f.revoke(t, f.earth, f.mars)
	_, err = f.svc.RevokeTrust(f.admin, f.earth, service.RevokeTrustRequest{PeerColonyID: f.mars})
	wantStatus(t, err, http.StatusConflict, "twice")
	_, err = f.svc.CreateOffer(f.admin, service.CreateOfferRequest{SellerUserID: f.seller, BuyerUserID: f.buyer, Asset: "ore", Price: 1})
	wantStatus(t, err, http.StatusConflict, "offer after revocation")
	if _, err := f.svc.TrustPeer(f.admin, f.earth, service.TrustPeerRequest{PeerColonyID: f.mars, CreditLimit: plenty()}); err != nil {
		t.Fatal(err)
	}
	f.offer(t, 1)
}

func TestRevocationRefundsAnAcceptanceInFlight(t *testing.T) {
	f := newFixture(t)
	tr := f.acceptedTrade(t, 100)
	acceptance := f.export(t, f.mars, f.earth)
	f.revoke(t, f.earth, f.mars)
	f.revoke(t, f.mars, f.earth) // both sides: the refund must still get home
	if _, err := f.importInto(f.earth, acceptance); err != nil {
		t.Fatal(err)
	}
	if got := f.balance(t, f.earth, f.seller); got != 0 {
		t.Fatalf("seller credited %d by a revoked peer", got)
	}
	if _, err := f.importInto(f.mars, f.export(t, f.earth, f.mars)); err != nil {
		t.Fatal(err)
	}
	if got := f.balance(t, f.mars, f.buyer); got != 1000 || f.status(t, tr.ID) != "refund_decided/refunded" {
		t.Fatalf("buyer %d, status %s", got, f.status(t, tr.ID))
	}
}

func TestRevocationLetsACreditedTradeSettle(t *testing.T) {
	f := newFixture(t)
	tr := f.acceptedTrade(t, 100)
	if _, err := f.importInto(f.earth, f.export(t, f.mars, f.earth)); err != nil {
		t.Fatal(err)
	}
	f.revoke(t, f.mars, f.earth)
	if _, err := f.importInto(f.mars, f.export(t, f.earth, f.mars)); err != nil {
		t.Fatal(err)
	}
	if got := f.status(t, tr.ID); got != "credited/settled" {
		t.Fatalf("status %s", got)
	}
}

func TestRevocationSkipsOffersWithoutBlockingTheBundle(t *testing.T) {
	f := newFixture(t)
	settled := f.acceptedTrade(t, 100)
	if _, err := f.importInto(f.earth, f.export(t, f.mars, f.earth)); err != nil {
		t.Fatal(err)
	}
	offered := f.offer(t, 10)
	b := f.export(t, f.earth, f.mars) // settlement + new offer
	f.revoke(t, f.mars, f.earth)
	res, err := f.importInto(f.mars, b)
	if err != nil || res.RefusedOffers != 1 || res.ImportedCount != 1 {
		t.Fatalf("%+v %v", res, err)
	}
	if f.status(t, settled.ID) != "credited/settled" || f.status(t, offered.ID) != "offered/-" {
		t.Fatal("wrong trade states after a partly refused bundle")
	}
	// Once trust returns, the same bundle delivers the offer.
	if _, err := f.svc.TrustPeer(f.admin, f.mars, service.TrustPeerRequest{PeerColonyID: f.earth, CreditLimit: plenty()}); err != nil {
		t.Fatal(err)
	}
	if res, err = f.importInto(f.mars, b); err != nil || res.ImportedCount != 1 {
		t.Fatalf("%+v %v", res, err)
	}
}

func TestNeverTrustedPeerIsStillRefused(t *testing.T) {
	f := newFixture(t)
	tr := f.acceptedTrade(t, 100)
	b := f.export(t, f.mars, f.earth)
	f.removeTrust(t, f.earth, f.mars) // no record that trust ever existed
	_, err := f.importInto(f.earth, b)
	wantStatus(t, err, http.StatusForbidden, "never trusted")
	if got := f.status(t, tr.ID); got != "offered/accepted" {
		t.Fatalf("status %s", got)
	}
}

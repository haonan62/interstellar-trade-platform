package integration

import (
	"net/http"
	"path/filepath"
	"testing"
	"time"

	"interstellar-trade-platform/backend/internal/domain"
	"interstellar-trade-platform/backend/internal/service"
	"interstellar-trade-platform/backend/internal/storage"
)

// newTwoServers is newFixture with Earth and Mars on separate servers and
// databases. They exchange colony cards once, then only bundles.
func newTwoServers(t *testing.T) *fixture {
	t.Helper()
	f := newServer(t, "Earth", "seller")
	m := newServer(t, "Mars", "buyer")
	f.earth, f.seller = f.mars, f.buyer // newServer fills in mars and buyer
	f.mars, f.buyer = m.mars, m.buyer
	m.earth, m.seller = f.earth, f.seller
	if _, err := m.svc.Mint(m.admin, service.MintRequest{ColonyID: m.mars, UserID: m.buyer, Amount: 1000}); err != nil {
		t.Fatal(err)
	}
	earthCard, marsCard := f.card(t, f.earth), m.card(t, m.mars)
	if _, err := f.svc.TrustPeer(f.admin, f.earth, service.TrustPeerRequest{Card: &marsCard, CreditLimit: plenty()}); err != nil {
		t.Fatal(err)
	}
	if _, err := m.svc.TrustPeer(m.admin, m.mars, service.TrustPeerRequest{Card: &earthCard, CreditLimit: plenty()}); err != nil {
		t.Fatal(err)
	}
	f.marsServer = m
	f.dropStatements(t)
	m.dropStatements(t)
	return f
}

func newServer(t *testing.T, colony, trader string) *fixture {
	t.Helper()
	path := filepath.Join(t.TempDir(), "state.json")
	f := &fixture{svc: service.NewService(newTestStore(t, path)), statePath: path}
	auth, err := f.svc.Bootstrap(service.BootstrapRequest{Username: "root", Password: "password-root"})
	if err != nil {
		t.Fatal(err)
	}
	f.admin = auth.Token
	c, err := f.svc.CreateColony(f.admin, service.CreateColonyRequest{Name: colony})
	if err != nil {
		t.Fatal(err)
	}
	u, err := f.svc.CreateUser(f.admin, service.CreateUserRequest{Username: trader, Password: "password-" + trader, ColonyID: c.ID, Roles: []string{"trader"}})
	if err != nil {
		t.Fatal(err)
	}
	f.mars, f.buyer = c.ID, u.ID
	return f
}

func (f *fixture) wantOutcome(t *testing.T, tradeID, status string, seller, buyer int64) {
	t.Helper()
	if got := f.status(t, tradeID); got != status {
		t.Errorf("status %s, want %s", got, status)
	}
	if s, b := f.balance(t, f.earth, f.seller), f.balance(t, f.mars, f.buyer); s != seller || b != buyer {
		t.Errorf("seller %d buyer %d, want %d and %d", s, b, seller, buyer)
	}
	for _, srv := range []*fixture{f, f.at(f.mars)} {
		if r := srv.integrity(t); !r.OK {
			t.Error(r.Err())
		}
	}
	f.checkPairs(t)
}

func TestTwoServersCompleteATrade(t *testing.T) {
	f := newTwoServers(t)
	tr, acceptance := f.completeTrade(t, 100)
	f.wantOutcome(t, tr.ID, "credited/settled", 100, 900)
	if _, err := f.importInto(f.earth, acceptance); err != nil { // delivered again
		t.Fatal(err)
	}
	f.wantOutcome(t, tr.ID, "credited/settled", 100, 900)
	// Neither server learned about the other's users or books.
	for _, srv := range []*fixture{f, f.marsServer} {
		if us, err := srv.svc.ListUsers(srv.admin); err != nil || len(us) != 2 {
			t.Errorf("users %+v %v", us, err)
		}
		if cs, err := srv.svc.ListColonies(srv.admin); err != nil || len(cs) != 1 {
			t.Errorf("colonies %+v %v", cs, err)
		}
	}
	if r := f.record(t, f.earth, tr.ID); r.BuyerUserID != f.buyer || r.BuyerName != "buyer" || r.BuyerColonyName != "Mars" {
		t.Errorf("seller's record of the buyer: %+v", r)
	}
}

func TestTwoServersRefundACancelledTrade(t *testing.T) {
	f := newTwoServers(t)
	tr := f.acceptedTrade(t, 100)
	f.export(t, f.mars, f.earth) // the acceptance is lost
	f.requestCancel(t, tr.ID)
	f.deliver(t, f.mars, f.earth)
	f.wantOutcome(t, tr.ID, "refund_decided/accepted", 0, 900)
	f.deliver(t, f.earth, f.mars)
	f.wantOutcome(t, tr.ID, "refund_decided/refunded", 0, 1000)
}

func TestTwoServersWithdrawalCrossesAcceptance(t *testing.T) {
	f := newTwoServers(t)
	open := f.offer(t, 30)
	crossed := f.acceptedTrade(t, 100) // delivers both offers
	f.withdraw(t, open.ID)
	f.withdraw(t, crossed.ID)
	f.deliver(t, f.earth, f.mars)
	f.wantOutcome(t, crossed.ID, "withdrawn/accepted", 0, 900)
	f.deliver(t, f.mars, f.earth)
	f.deliver(t, f.earth, f.mars)
	f.wantOutcome(t, crossed.ID, "refund_decided/refunded", 0, 1000)
	f.wantOutcome(t, open.ID, "withdrawn/withdrawn", 0, 1000)
}

func TestTwoServersRejectAnUnknownBuyer(t *testing.T) {
	f := newTwoServers(t)
	req := f.offerRequest(10)
	req.BuyerAddress = "nobody@Mars"
	tr, err := f.svc.CreateOffer(f.admin, req)
	if err != nil {
		t.Fatal(err)
	}
	f.deliver(t, f.earth, f.mars)
	f.deliver(t, f.mars, f.earth)
	f.wantOutcome(t, tr.ID, "rejected/rejected", 0, 1000)
}

func TestTwoServersExpire(t *testing.T) {
	advance := useClock(t)
	f := newTwoServers(t)
	tr := f.offer(t, 10)
	f.deliver(t, f.earth, f.mars)
	advance(service.DefaultOfferTTL + time.Hour)
	for _, srv := range []*fixture{f, f.marsServer} {
		if n, err := srv.svc.SweepExpired(); err != nil || n != 1 {
			t.Fatalf("swept %d %v", n, err)
		}
	}
	f.wantOutcome(t, tr.ID, "expired/expired", 0, 1000)
}

// ---- the scope that keeps colonies apart on one server ----

func TestColonyScopeHidesOtherColonies(t *testing.T) {
	f := newFixture(t)
	tr, _ := f.completeTrade(t, 100)
	pa, err := func() (domain.PendingAction, error) {
		accepted := f.acceptedTrade(t, 10)
		admin, _ := f.secondAdmin(t, f.mars, "marsadmin")
		return f.svc.ProposeForceRefund(admin, accepted.ID)
	}()
	if err != nil {
		t.Fatal(err)
	}
	marsLogin, err := f.svc.Login(service.LoginRequest{Username: "buyer", Password: "password-buyer"})
	if err != nil {
		t.Fatal(err)
	}
	// Ask for everything of Mars while acting for Earth.
	sc := storage.Scope{Colony: f.earth, Tokens: []string{f.admin}, Users: []string{f.seller, f.buyer}, Usernames: []string{"buyer"}, Trades: []string{tr.ID}, Actions: []string{pa.ID}}
	look := func(s *domain.AppState) (struct{}, error) {
		if len(s.Colonies) != 1 || s.Colonies[f.earth] == nil || s.Users[f.seller] == nil || s.Trade(f.earth, tr.ID) == nil {
			t.Errorf("Earth's own data is missing")
		}
		if s.Users[f.buyer] != nil || s.Trade(f.mars, tr.ID) != nil || s.PendingActions[pa.ID] != nil {
			t.Errorf("Mars's data is visible")
		}
		return struct{}{}, nil
	}
	if _, err := storage.StoreReadScoped(f.svc.Store(), sc, look); err != nil {
		t.Fatal(err)
	}
	if _, err := storage.StoreUpdateScoped(f.svc.Store(), sc, look); err != nil {
		t.Fatal(err)
	}
	// Nothing hidden was lost by the write.
	if f.status(t, tr.ID) != "credited/settled" || f.balance(t, f.mars, f.buyer) != 890 {
		t.Error("Mars's data changed")
	}

	before := f.snapshot(t)
	_, err = storage.StoreUpdateScoped(f.svc.Store(), storage.Scope{Colony: f.earth}, func(s *domain.AppState) (struct{}, error) {
		s.AddTrade(&domain.Trade{ID: "trd_x", ColonyID: f.mars})
		return struct{}{}, nil
	})
	wantStatus(t, err, http.StatusInternalServerError, "writing another colony's trade")
	_, err = storage.StoreReadScoped(f.svc.Store(), storage.Scope{Colony: f.earth, AllUsers: true}, look)
	wantStatus(t, err, http.StatusInternalServerError, "a colony scope with a wider option")
	if f.snapshot(t) != before {
		t.Error("a refused write changed the state")
	}

	// Users of one colony cannot act for another, whatever they ask for.
	_, err = f.svc.ExportBundle(marsLogin.Token, service.ExportBundleRequest{ColonyID: f.earth, ToColonyID: f.mars})
	wantStatus(t, err, http.StatusForbidden, "export for another colony")
	_, err = f.svc.ListHeld(marsLogin.Token, "")
	wantStatus(t, err, http.StatusBadRequest, "no colony")
}

func TestPG_ImportLocksOnlyTheReceivingColony(t *testing.T) {
	onlyOnPG(t)
	f := newFixture(t)
	tr := f.offer(t, 100)
	b := f.export(t, f.earth, f.mars)
	started, release, held := make(chan struct{}), make(chan struct{}), make(chan error, 1)
	go func() { // a long transaction that owns Earth and its record of the trade
		_, err := storage.StoreUpdateScoped(f.svc.Store(), storage.Scope{Colony: f.earth, Trades: []string{tr.ID}}, func(*domain.AppState) (struct{}, error) {
			close(started)
			<-release
			return struct{}{}, nil
		})
		held <- err
	}()
	<-started
	done := make(chan error, 1)
	go func() {
		_, err := f.importInto(f.mars, b)
		if err == nil {
			_, err = f.svc.AcceptTrade(f.admin, tr.ID, nil)
		}
		done <- err
	}()
	select {
	case err := <-done:
		if err != nil {
			t.Error(err)
		}
	case <-time.After(5 * time.Second):
		t.Error("Mars waited for a transaction that holds only Earth")
	}
	close(release)
	if err := <-held; err != nil {
		t.Fatal(err)
	}
}

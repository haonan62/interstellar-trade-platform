package integration

import (
	"net/http"
	"sync"
	"testing"

	"interstellar-trade-platform/backend/internal/domain"
	"interstellar-trade-platform/backend/internal/service"
	"interstellar-trade-platform/backend/internal/storage"
)

func (f *fixture) setLimit(t *testing.T, colony, peer string, limit int64) {
	t.Helper()
	srv := f.at(colony)
	out, err := srv.svc.SetCreditLimit(srv.admin, colony, service.CreditLimitRequest{PeerColonyID: peer, CreditLimit: &limit})
	if err != nil || out.Colony == nil || out.Colony.CreditLimits[peer] != limit {
		t.Fatalf("limit %d: %+v %v", limit, out, err)
	}
}

func (f *fixture) wantPosition(t *testing.T, colony, peer string, want int64) {
	t.Helper()
	if got := f.at(colony).view(t, colony).Positions[peer]; got != want {
		t.Fatalf("position %d, want %d", got, want)
	}
}

func TestCreditLimitIsNeverExceeded(t *testing.T) {
	for name, setup := range map[string]func(*testing.T) *fixture{"one server": newFixture, "two servers": newTwoServers} {
		t.Run(name, func(t *testing.T) {
			f := setup(t)
			f.setLimit(t, f.earth, f.mars, 100)
			// Each offer fits alone, and exactly at the limit is allowed.
			a, b, c := f.offer(t, 60), f.offer(t, 60), f.offer(t, 40)
			f.deliver(t, f.earth, f.mars)
			for _, tr := range []domain.TradeView{a, b, c} {
				f.accept(t, tr.ID)
			}
			f.deliver(t, f.mars, f.earth)
			f.deliver(t, f.earth, f.mars)
			f.wantOutcome(t, a.ID, "credited/settled", 100, 900)
			f.wantOutcome(t, b.ID, "refund_decided/refunded", 100, 900)
			f.wantOutcome(t, c.ID, "credited/settled", 100, 900)
			f.wantPosition(t, f.earth, f.mars, 100)
			f.wantPosition(t, f.mars, f.earth, -100)

			_, err := f.svc.CreateOffer(f.admin, f.offerRequest(1))
			wantStatus(t, err, http.StatusConflict, "offer beyond the limit")
			_, err = f.svc.DraftOffer(f.admin, f.offerRequest(1))
			wantStatus(t, err, http.StatusConflict, "draft beyond the limit")
			f.setLimit(t, f.earth, f.mars, 150)
			f.completeTrade(t, 50)
		})
	}
}

func TestSellingBackFreesCredit(t *testing.T) {
	f := newFixture(t)
	f.setLimit(t, f.earth, f.mars, 100)
	f.completeTrade(t, 100)
	_, err := f.svc.CreateOffer(f.admin, f.offerRequest(1))
	wantStatus(t, err, http.StatusConflict, "limit used up")

	// Mars sells to Earth for 30.
	back, err := f.svc.CreateOffer(f.admin, service.CreateOfferRequest{SellerUserID: f.buyer, BuyerUserID: f.seller, Asset: "ice", Price: 30})
	if err != nil {
		t.Fatal(err)
	}
	f.deliver(t, f.mars, f.earth)
	f.accept(t, back.ID)
	f.wantPosition(t, f.earth, f.mars, 100) // not before the settlement
	f.deliver(t, f.earth, f.mars)
	f.deliver(t, f.mars, f.earth)
	f.wantPosition(t, f.earth, f.mars, 70)
	f.completeTrade(t, 30)
	_, err = f.svc.CreateOffer(f.admin, f.offerRequest(1))
	wantStatus(t, err, http.StatusConflict, "limit used up again")
	if r := f.integrity(t); !r.OK {
		t.Fatal(r.Err())
	}
}

func TestLoweringALimitStopsNewCreditOnly(t *testing.T) {
	f := newTwoServers(t)
	f.completeTrade(t, 100)
	tr := f.acceptedTrade(t, 50)
	f.setLimit(t, f.earth, f.mars, 0) // below the position
	f.deliver(t, f.mars, f.earth)
	f.deliver(t, f.earth, f.mars)
	f.wantOutcome(t, tr.ID, "refund_decided/refunded", 100, 900)
	f.wantPosition(t, f.earth, f.mars, 100)
}

// Two imports at once must not both use the last of the limit.
func TestConcurrentAcceptancesShareOneLimit(t *testing.T) {
	f := newFixture(t)
	f.setLimit(t, f.earth, f.mars, 100)
	var bundles []domain.Bundle
	var ids []string
	for range 6 {
		tr := f.offer(t, 60)
		ids = append(ids, tr.ID)
	}
	f.deliver(t, f.earth, f.mars)
	for _, id := range ids {
		f.accept(t, id)
	}
	all := f.export(t, f.mars, f.earth)
	for _, e := range all.Messages {
		if e.Type == "acceptance" {
			bundles = append(bundles, bundleOf(f.mars, f.earth, e))
		}
	}
	var wg sync.WaitGroup
	for _, b := range bundles {
		wg.Go(func() {
			if _, err := f.importInto(f.earth, b); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	f.wantPosition(t, f.earth, f.mars, 60)
	f.deliver(t, f.earth, f.mars)
	if got := f.balance(t, f.mars, f.buyer); got != 940 {
		t.Fatalf("buyer has %d, want one payment and five refunds", got)
	}
}

func TestCreditLimitRules(t *testing.T) {
	f := newFixture(t)
	set := func(token, peer string, limit *int64) error {
		_, err := f.svc.SetCreditLimit(token, f.earth, service.CreditLimitRequest{PeerColonyID: peer, CreditLimit: limit})
		return err
	}
	neg, huge, ten := int64(-1), domain.DefaultMintCap+1, int64(10)
	marsAdmin, _ := f.secondAdmin(t, f.mars, "marta")
	wantStatus(t, set(f.admin, f.mars, nil), http.StatusBadRequest, "no limit given")
	wantStatus(t, set(f.admin, f.mars, &neg), http.StatusBadRequest, "negative")
	wantStatus(t, set(f.admin, f.mars, &huge), http.StatusBadRequest, "too large")
	wantStatus(t, set(f.admin, f.earth, &ten), http.StatusBadRequest, "itself")
	wantStatus(t, set(f.admin, "col_unknown", &ten), http.StatusConflict, "not trusted")
	wantStatus(t, set(marsAdmin, f.mars, &ten), http.StatusForbidden, "admin of another colony")
	wantStatus(t, set(f.login(t, "seller"), f.mars, &ten), http.StatusForbidden, "trader")

	card := remoteCard('x')
	_, err := f.svc.TrustPeer(f.admin, f.earth, service.TrustPeerRequest{Card: &card})
	wantStatus(t, err, http.StatusBadRequest, "new link without a limit")
	v, err := f.svc.TrustPeer(f.admin, f.earth, service.TrustPeerRequest{Card: &card, CreditLimit: &ten})
	if err != nil || v.CreditLimits[card.ID] != 10 {
		t.Fatalf("%+v %v", v, err)
	}
	if _, err := f.svc.TrustPeer(f.admin, f.earth, service.TrustPeerRequest{Card: &card}); err != nil {
		t.Fatalf("an existing link needs no new limit: %v", err)
	}
}

func TestRaisingALimitNeedsTwoAdmins(t *testing.T) {
	f := newFixture(t)
	f.setLimit(t, f.earth, f.mars, 100)
	on := true
	if _, err := f.svc.SetPolicy(f.admin, f.earth, service.PolicyRequest{RequireDualControl: &on}); err != nil {
		t.Fatal(err)
	}
	second, _ := f.secondAdmin(t, f.earth, "erin")
	limit := func() int64 { return f.view(t, f.earth).CreditLimits[f.mars] }
	propose := func(to int64) *domain.PendingAction {
		t.Helper()
		out, err := f.svc.SetCreditLimit(f.admin, f.earth, service.CreditLimitRequest{PeerColonyID: f.mars, CreditLimit: &to})
		if err != nil || out.Pending == nil {
			t.Fatalf("%+v %v", out, err)
		}
		return out.Pending
	}

	pa := propose(500)
	if limit() != 100 {
		t.Fatal("raised without approval")
	}
	_, err := f.svc.DecideApproval(f.admin, pa.ID, true)
	wantStatus(t, err, http.StatusForbidden, "own proposal")
	if _, err := f.svc.DecideApproval(second, pa.ID, true); err != nil || limit() != 500 {
		t.Fatalf("limit %d, %v", limit(), err)
	}

	stale := propose(900)
	f.setLimit(t, f.earth, f.mars, 50) // lowering needs one admin
	_, err = f.svc.DecideApproval(second, stale.ID, true)
	wantStatus(t, err, http.StatusConflict, "proposal from before the limit was lowered")

	// Revoking and trusting again must not raise it either, nor a first limit.
	if _, err := f.svc.RevokeTrust(f.admin, f.earth, service.RevokeTrustRequest{PeerColonyID: f.mars}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.TrustPeer(f.admin, f.earth, service.TrustPeerRequest{PeerColonyID: f.mars, CreditLimit: plenty()}); err != nil || limit() != 50 {
		t.Fatalf("limit %d, %v", limit(), err)
	}
	card := remoteCard('x')
	v, err := f.svc.TrustPeer(f.admin, f.earth, service.TrustPeerRequest{Card: &card, CreditLimit: plenty()})
	if err != nil || v.CreditLimits[card.ID] != 0 {
		t.Fatalf("%+v %v", v.CreditLimits, err)
	}
	for _, a := range f.approvals(t) {
		if a.Status == "pending" && a.PeerColonyID == card.ID {
			if _, err := f.svc.DecideApproval(second, a.ID, true); err != nil || f.view(t, f.earth).CreditLimits[card.ID] != *plenty() {
				t.Fatalf("first limit not applied: %v", err)
			}
			return
		}
	}
	t.Fatal("the first limit was not proposed")
}

func (f *fixture) approvals(t *testing.T) []domain.PendingAction {
	t.Helper()
	list, err := f.svc.ListApprovals(f.admin)
	if err != nil {
		t.Fatal(err)
	}
	return list
}

// Links from before limits existed keep trading until someone sets one.
func TestOldLinksHaveNoLimit(t *testing.T) {
	f := newFixture(t)
	if _, err := storage.StoreUpdate(f.svc.Store(), func(s *domain.AppState) (struct{}, error) {
		s.Colonies[f.earth].CreditLimits = nil
		return struct{}{}, nil
	}); err != nil {
		t.Fatal(err)
	}
	f.completeTrade(t, 500)
	if _, limited := f.view(t, f.earth).CreditLimits[f.mars]; limited {
		t.Fatal("a limit appeared")
	}
	f.setLimit(t, f.earth, f.mars, 500)
	_, err := f.svc.CreateOffer(f.admin, f.offerRequest(1))
	wantStatus(t, err, http.StatusConflict, "limit used up")
}

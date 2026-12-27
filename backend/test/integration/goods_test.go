package integration

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"interstellar-trade-platform/backend/internal/domain"
	"interstellar-trade-platform/backend/internal/service"
)

// withOre is newTwoServers where the seller holds ore.
func withOre(t *testing.T, quantity int64) *fixture {
	t.Helper()
	f := newTwoServers(t)
	f.defineOre(t)
	f.addOre(t, quantity)
	return f
}

func (f *fixture) oreRequest(quantity, price int64) service.CreateOfferRequest {
	req := f.offerRequest(price)
	req.Asset, req.Goods = "", &service.GoodsRequest{Code: "ORE", Quantity: quantity}
	return req
}

func (f *fixture) offerOre(t *testing.T, quantity, price int64) domain.TradeView {
	t.Helper()
	tr, err := f.svc.CreateOffer(f.admin, f.oreRequest(quantity, price))
	if err != nil {
		t.Fatal(err)
	}
	return tr
}

// acceptOre delivers the offers and accepts this one.
func (f *fixture) acceptOre(t *testing.T, id string) {
	t.Helper()
	f.deliver(t, f.earth, f.mars)
	if _, err := f.at(f.mars).svc.AcceptTrade(f.at(f.mars).admin, id, nil); err != nil {
		t.Fatal(err)
	}
}

// wantGoods checks Earth's ore: what the seller holds and what is locked for
// offers on Earth, and what the buyer and the colony hold on Mars.
func (f *fixture) wantGoods(t *testing.T, when string, seller, locked, buyer, colony int64) {
	t.Helper()
	f.read(t, func(s *domain.AppState) {
		key, e, m := f.earth+"/ORE", s.Colonies[f.earth], s.Colonies[f.mars]
		at := domain.AssetType{}
		if a := m.Assets[key]; a != nil {
			at = *a
		}
		got := [4]int64{e.StockOf(f.seller, key), e.Assets[key].Locked, m.StockOf(f.buyer, key), at.ColonyHeld}
		if want := [4]int64{seller, locked, buyer, colony}; got != want {
			t.Fatalf("%s: seller, locked, buyer, colony = %v, want %v", when, got, want)
		}
	})
	for _, srv := range []*fixture{f, f.at(f.mars)} {
		if r := srv.integrity(t); !r.OK {
			t.Fatalf("%s: %v", when, r.Err())
		}
	}
}

func TestGoodsMoveWithThePayment(t *testing.T) {
	f := withOre(t, 500)
	tr := f.offerOre(t, 120, 300)
	if g := tr.Goods; g == nil || g.Name != "Iron ore" || g.Quantity != 120 || g.OriginName != "Earth" || !tr.GoodsLocked || tr.Asset != "120 kg Iron ore (ORE)" {
		t.Fatalf("%+v", tr)
	}
	f.wantGoods(t, "offered", 380, 120, 0, 0)
	f.acceptOre(t, tr.ID)
	if got := f.record(t, f.mars, tr.ID); !domain.SameGoods(got.Goods, f.record(t, f.earth, tr.ID).Goods) || got.Asset != tr.Asset || got.GoodsLocked {
		t.Fatalf("%+v", got)
	}
	f.wantGoods(t, "accepted", 380, 120, 0, 0)
	f.deliver(t, f.mars, f.earth)
	f.wantGoods(t, "credited", 380, 0, 0, 0) // on the way, like the payment
	f.deliver(t, f.earth, f.mars)
	f.wantGoods(t, "settled", 380, 0, 120, 0)
	f.wantOutcome(t, tr.ID, "credited/settled", 300, 700)

	// The buyer sells some of it back: it is still Earth's ore.
	m := f.at(f.mars)
	back, err := m.svc.CreateOffer(m.admin, service.CreateOfferRequest{SellerUserID: f.buyer, BuyerAddress: "seller@Earth", Price: 100, Goods: &service.GoodsRequest{OriginColonyID: f.earth, Code: "ore", Quantity: 20}})
	if err != nil {
		t.Fatal(err)
	}
	f.deliver(t, f.mars, f.earth)
	if _, err := f.svc.AcceptTrade(f.admin, back.ID, nil); err != nil {
		t.Fatal(err)
	}
	f.deliver(t, f.earth, f.mars)
	f.deliver(t, f.mars, f.earth)
	f.wantGoods(t, "sold back", 400, 0, 100, 0)
}

func TestLockedGoodsCannotBeUsedTwice(t *testing.T) {
	f := withOre(t, 100)
	f.offerOre(t, 80, 10)
	_, err := f.svc.CreateOffer(f.admin, f.oreRequest(21, 10))
	wantStatus(t, err, http.StatusConflict, "sold twice")
	_, err = f.svc.RemoveStock(f.admin, f.ore(21))
	wantStatus(t, err, http.StatusConflict, "removed although offered")
	f.offerOre(t, 20, 10)
	f.wantGoods(t, "all offered", 0, 100, 0, 0)

	for what, edit := range map[string]func(*service.CreateOfferRequest){
		"asset and goods": func(r *service.CreateOfferRequest) { r.Asset = "ore" },
		"neither":         func(r *service.CreateOfferRequest) { r.Goods = nil },
		"no quantity":     func(r *service.CreateOfferRequest) { r.Goods.Quantity = 0 },
		"negative":        func(r *service.CreateOfferRequest) { r.Goods.Quantity = -1 },
	} {
		req := f.oreRequest(1, 10)
		edit(&req)
		_, err := f.svc.CreateOffer(f.admin, req)
		wantStatus(t, err, http.StatusBadRequest, what)
	}
	req := f.oreRequest(1, 10)
	req.Goods.Code = "ICE"
	_, err = f.svc.CreateOffer(f.admin, req)
	wantStatus(t, err, http.StatusNotFound, "unknown type")
}

func TestGoodsReturnWhenNothingIsSold(t *testing.T) {
	for name, c := range map[string]struct {
		status string
		run    func(t *testing.T, f *fixture, advance func(time.Duration)) string
	}{
		"withdrawn": {"withdrawn/withdrawn", func(t *testing.T, f *fixture, _ func(time.Duration)) string {
			tr := f.offerOre(t, 60, 10)
			f.deliver(t, f.earth, f.mars)
			f.withdraw(t, tr.ID)
			f.wantGoods(t, "withdrawn", 100, 0, 0, 0)
			return tr.ID
		}},
		"withdrawn while accepted": {"refund_decided/refunded", func(t *testing.T, f *fixture, _ func(time.Duration)) string {
			tr := f.offerOre(t, 60, 10)
			f.acceptOre(t, tr.ID)
			f.withdraw(t, tr.ID)
			f.offerOre(t, 100, 10) // free again at once
			f.deliver(t, f.mars, f.earth)
			f.wantGoods(t, "refund decided", 0, 100, 0, 0)
			return tr.ID
		}},
		"cancelled by the buyer": {"refund_decided/refunded", func(t *testing.T, f *fixture, _ func(time.Duration)) string {
			tr := f.offerOre(t, 60, 10)
			f.acceptOre(t, tr.ID)
			f.at(f.mars).requestCancel(t, tr.ID)
			f.deliver(t, f.mars, f.earth)
			f.wantGoods(t, "cancelled", 100, 0, 0, 0)
			return tr.ID
		}},
		"over the credit limit": {"refund_decided/refunded", func(t *testing.T, f *fixture, _ func(time.Duration)) string {
			tr := f.offerOre(t, 60, 10)
			f.acceptOre(t, tr.ID)
			f.setLimit(t, f.earth, f.mars, 9)
			f.deliver(t, f.mars, f.earth)
			f.wantGoods(t, "refund decided", 100, 0, 0, 0)
			return tr.ID
		}},
		"expired and past the settle-by date": {"expired/expired", func(t *testing.T, f *fixture, advance func(time.Duration)) string {
			tr := f.offerOre(t, 60, 10)
			f.deliver(t, f.earth, f.mars)
			advance(service.DefaultOfferTTL + time.Hour)
			f.sweep(t)
			f.wantGoods(t, "expired", 40, 60, 0, 0) // an acceptance may still be on its way
			advance(service.DefaultSettleWindow)
			f.sweep(t)
			f.wantGoods(t, "past the settle-by date", 100, 0, 0, 0)
			if n, err := f.svc.SweepExpired(); err != nil || n != 0 {
				t.Fatalf("swept %d again, %v", n, err)
			}
			return tr.ID
		}},
	} {
		t.Run(name, func(t *testing.T) {
			advance := useClock(t)
			f := withOre(t, 100)
			id := c.run(t, f, advance)
			for range 2 {
				f.deliver(t, f.earth, f.mars)
				f.deliver(t, f.mars, f.earth)
			}
			f.wantOutcome(t, id, c.status, 0, 1000)
		})
	}
}

func (f *fixture) sweep(t *testing.T) {
	t.Helper()
	for _, srv := range []*fixture{f, f.at(f.mars)} {
		if _, err := srv.svc.SweepExpired(); err != nil {
			t.Fatal(err)
		}
	}
}

// An acceptance signed in time still gets its goods after the offer expired,
// unless the seller released them; then the buyer is refunded.
func TestReleasingAnExpiredOfferCrossesAnAcceptance(t *testing.T) {
	for _, released := range []bool{false, true} {
		advance := useClock(t)
		f := withOre(t, 100)
		tr := f.offerOre(t, 60, 10)
		f.acceptOre(t, tr.ID)
		advance(service.DefaultOfferTTL + time.Hour)
		f.sweep(t)
		if released {
			v, err := f.svc.CancelTrade(f.admin, tr.ID, "", nil)
			if err != nil || v.Status != domain.StatusWithdrawn || v.GoodsLocked {
				t.Fatalf("%+v %v", v, err)
			}
			if out := f.outbox(t, f.earth); strings.Contains(out, "offer_withdrawn") {
				t.Fatalf("a message nobody needs: %s", out)
			}
			_, err = f.svc.CancelTrade(f.admin, tr.ID, "", nil)
			wantStatus(t, err, http.StatusConflict, "released twice")
		}
		f.deliver(t, f.mars, f.earth)
		f.deliver(t, f.earth, f.mars)
		if released {
			f.wantOutcome(t, tr.ID, "refund_decided/refunded", 0, 1000)
			f.wantGoods(t, "released", 100, 0, 0, 0)
		} else {
			f.wantOutcome(t, tr.ID, "credited/settled", 10, 990)
			f.wantGoods(t, "kept", 40, 0, 60, 0)
		}
	}
}

func TestExpiredUnlistedOfferHasNothingToRelease(t *testing.T) {
	advance := useClock(t)
	f := newFixture(t)
	tr := f.offer(t, 10)
	advance(service.DefaultOfferTTL + time.Hour)
	f.sweep(t)
	_, err := f.svc.CancelTrade(f.admin, tr.ID, f.earth, nil)
	wantStatus(t, err, http.StatusConflict, "nothing to release")
}

func TestGoodsAfterAForceRefundBelongToTheColony(t *testing.T) {
	for _, dual := range []bool{false, true} {
		f := withOre(t, 100)
		m := f.at(f.mars)
		if dual {
			if _, err := m.svc.SetPolicy(m.admin, m.mars, service.PolicyRequest{RequireDualControl: &dual}); err != nil {
				t.Fatal(err)
			}
		}
		tr := f.offerOre(t, 60, 10)
		f.acceptOre(t, tr.ID)
		if err := m.forceRefund(t, tr.ID); err != nil {
			t.Fatal(err)
		}
		f.deliver(t, f.mars, f.earth)
		f.deliver(t, f.earth, f.mars)
		f.wantOutcome(t, tr.ID, "credited/settled", 10, 1000)
		f.wantGoods(t, "settled after a force refund", 40, 0, 0, 60)

		assign := service.StockRequest{ColonyID: f.mars, UserID: f.buyer, OriginColonyID: f.earth, Code: "ORE", Quantity: 61, Reason: "buyer pays outside"}
		_, err := m.svc.AssignStock(m.admin, assign)
		wantStatus(t, err, http.StatusConflict, "more than the colony holds")
		_, err = m.svc.RemoveStock(m.admin, assign)
		wantStatus(t, err, http.StatusConflict, "the buyer does not hold it")
		assign.Quantity = 45
		out, err := m.svc.AssignStock(m.admin, assign)
		if err != nil || (out.Pending != nil) != dual {
			t.Fatalf("%+v %v", out, err)
		}
		if dual {
			f.wantGoods(t, "proposed", 40, 0, 0, 60)
			if _, err := m.svc.DecideApproval(m.login(t, "marsadmin"), out.Pending.ID, true); err != nil {
				t.Fatal(err)
			}
		}
		f.wantGoods(t, "assigned", 40, 0, 45, 15)
	}
}

// The refund of a force-refunded trade cancels the new money; no goods move.
func TestForceRefundThenRefundMovesNoGoods(t *testing.T) {
	f := withOre(t, 100)
	tr := f.offerOre(t, 60, 10)
	f.acceptOre(t, tr.ID)
	if err := f.at(f.mars).forceRefund(t, tr.ID); err != nil {
		t.Fatal(err)
	}
	f.withdraw(t, tr.ID)
	f.deliver(t, f.mars, f.earth)
	f.deliver(t, f.earth, f.mars)
	f.wantOutcome(t, tr.ID, "refund_decided/refunded", 0, 1000)
	f.wantGoods(t, "refunded", 100, 0, 0, 0)
}

// What a peer says about an asset cannot replace what the colony knows.
func TestOffersOfMisdescribedGoodsAreRejected(t *testing.T) {
	f := withOre(t, 100)
	m := f.at(f.mars)
	sold := f.offerOre(t, 10, 10) // Mars learns the type when its buyer accepts
	f.acceptOre(t, sold.ID)

	forge := func(id string, asset domain.Asset) string {
		t.Helper()
		var env *domain.Envelope
		f.read(t, func(s *domain.AppState) {
			tr := s.Trade(f.earth, sold.ID)
			p := domain.OfferPayload{TradeID: id, Price: 5, SellerUserID: f.seller, SellerColonyID: f.earth, BuyerUsername: "buyer", BuyerColonyID: f.mars, CreatedAt: tr.CreatedAt, ExpiresAt: tr.ExpiresAt, SettleBy: tr.SettleBy, Goods: &domain.Goods{Asset: asset, Quantity: 1}}
			signed, err := s.Users[f.seller].SignTerms(&p)
			if err != nil {
				t.Fatal(err)
			}
			env = f.signedEnvelope(t, f.earth, f.mars, "offer", domain.OfferPayload{TradeID: id, Asset: "something else", Signed: signed})
		})
		if _, err := f.importInto(f.mars, bundleOf(f.earth, f.mars, env)); err != nil {
			t.Fatal(err)
		}
		held, err := m.svc.ListHeld(m.admin, f.mars)
		if err != nil {
			t.Fatal(err)
		}
		if len(held) > 0 {
			if _, err := m.svc.ResolveHeld(m.admin, f.mars, held[0].Envelope.ID, true); err != nil {
				t.Fatal(err)
			}
			return "held: " + held[0].Reason
		}
		r := f.record(t, f.mars, id)
		return r.Status + ": " + r.Reason
	}
	ore := domain.Asset{OriginColonyID: f.earth, Code: "ORE", Name: "Iron ore", Unit: "kg"}
	gold, tons, marsOwn, bad := ore, ore, ore, ore
	gold.Name, tons.Unit, marsOwn.OriginColonyID, bad.Code = "Gold", "t", f.mars, "o/re"
	for id, c := range map[string]struct {
		asset domain.Asset
		want  string
	}{
		"trd_a": {ore, "received: "},
		"trd_b": {gold, "rejected: Mars knows ORE as Iron ore in kg"},
		"trd_c": {tons, "rejected: Mars knows ORE as Iron ore in kg"},
		"trd_d": {marsOwn, "rejected: Mars has no asset type ORE of its own"},
		"trd_e": {bad, "held: code must be"},
	} {
		if got := forge(id, c.asset); !strings.HasPrefix(got, c.want) {
			t.Errorf("%s: %q, want %q", id, got, c.want)
		}
	}
	// The text decides, not what stands next to it.
	if r := f.record(t, f.mars, "trd_a"); r.Asset != "1 kg Iron ore (ORE)" {
		t.Errorf("%+v", r)
	}
}

func TestSellerWithADeviceSignsTheGoods(t *testing.T) {
	f := withOre(t, 100)
	seller, d := f.login(t, "seller"), newDevice()
	if _, err := f.svc.RegisterDevice(seller, deviceRequest(d, f.seller, "seller", "laptop")); err != nil {
		t.Fatal(err)
	}
	draft, err := f.svc.DraftOffer(seller, f.oreRequest(60, 10))
	if err != nil || !strings.HasPrefix(draft.Text, "itp/offer/v3\n") {
		t.Fatalf("%+v %v", draft, err)
	}
	f.wantGoods(t, "only a draft", 100, 0, 0, 0)
	for what, text := range map[string]string{
		"another name": strings.Replace(draft.Text, "Iron ore", "Gold", 1),
		"another unit": strings.Replace(draft.Text, "asset_unit=kg", "asset_unit=t", 1),
	} {
		_, err := f.svc.CreateOffer(seller, service.CreateOfferRequest{Signed: d.text(text)})
		if err == nil {
			t.Fatalf("%s: accepted", what)
		}
	}
	tr, err := f.svc.CreateOffer(seller, service.CreateOfferRequest{Signed: d.text(draft.Text)})
	if err != nil {
		t.Fatal(err)
	}
	f.acceptOre(t, tr.ID)
	f.deliver(t, f.mars, f.earth)
	f.deliver(t, f.earth, f.mars)
	f.wantGoods(t, "settled", 40, 0, 60, 0)
}

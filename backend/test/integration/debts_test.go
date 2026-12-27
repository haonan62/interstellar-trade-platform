package integration

import (
	"net/http"
	"strings"
	"testing"

	"interstellar-trade-platform/backend/internal/domain"
	"interstellar-trade-platform/backend/internal/service"
	"interstellar-trade-platform/backend/internal/storage"
)

func (f *fixture) pay(t *testing.T, creditor, debtor string, amount int64) {
	t.Helper()
	srv := f.at(creditor)
	out, err := srv.svc.RecordPayment(srv.admin, creditor, service.PaymentRequest{PeerColonyID: debtor, Amount: amount, Kind: domain.PaymentPaid, Reference: "shipment 7"})
	if err != nil || out.Colony == nil {
		t.Fatalf("payment of %d: %+v %v", amount, out, err)
	}
}

// messages returns those of one type from an export.
func (f *fixture) messages(t *testing.T, from, to, typ string) []*domain.Envelope {
	t.Helper()
	var out []*domain.Envelope
	for _, e := range f.export(t, from, to).Messages {
		if e.Type == typ {
			out = append(out, e)
		}
	}
	return out
}

func TestAPaymentReducesTheDebtOnBothSides(t *testing.T) {
	for name, setup := range map[string]func(*testing.T) *fixture{"one server": newFixture, "two servers": newTwoServers} {
		t.Run(name, func(t *testing.T) {
			f := setup(t)
			f.setLimit(t, f.earth, f.mars, 100)
			f.completeTrade(t, 100)
			_, err := f.svc.CreateOffer(f.admin, f.offerRequest(1))
			wantStatus(t, err, http.StatusConflict, "limit used up")

			f.pay(t, f.earth, f.mars, 60)
			f.wantPosition(t, f.earth, f.mars, 40)
			f.wantPosition(t, f.mars, f.earth, -100) // not told yet
			b := f.export(t, f.earth, f.mars)
			for range 2 { // the second delivery changes nothing
				if _, err := f.importInto(f.mars, b); err != nil {
					t.Fatal(err)
				}
				f.wantPosition(t, f.mars, f.earth, -40)
			}
			f.wantStatement(t, f.mars, f.earth, domain.StatementAgrees) // sent with the payment
			tr, _ := f.completeTrade(t, 60)                             // room again
			f.wantOutcome(t, tr.ID, "credited/settled", 160, 840)
			f.exchangeStatements(t)
		})
	}
}

func TestAPaymentMayOvertakeASettlement(t *testing.T) {
	f := newTwoServers(t)
	tr := f.acceptedTrade(t, 100)
	f.deliver(t, f.mars, f.earth)
	settlement := f.export(t, f.earth, f.mars)
	f.pay(t, f.earth, f.mars, 100)
	for _, typ := range []string{"statement", "payment_recorded"} {
		if _, err := f.importInto(f.mars, bundleOf(f.earth, f.mars, f.messages(t, f.earth, f.mars, typ)...)); err != nil {
			t.Fatal(err)
		}
	}
	f.wantPosition(t, f.mars, f.earth, 100) // for a moment Mars seems to be the creditor
	f.wantStatement(t, f.mars, f.earth, domain.StatementIncomplete)
	if _, err := f.importInto(f.mars, settlement); err != nil {
		t.Fatal(err)
	}
	f.wantPosition(t, f.mars, f.earth, 0)
	f.wantOutcome(t, tr.ID, "credited/settled", 100, 900)
	f.exchangeStatements(t)
}

// Each colony owes the other its whole limit, which offsets to nothing.
func TestBothColoniesAtTheirLimit(t *testing.T) {
	f := newFixture(t)
	f.setLimit(t, f.earth, f.mars, 100)
	f.setLimit(t, f.mars, f.earth, 100)
	f.completeTrade(t, 100)
	back, err := f.svc.CreateOffer(f.admin, service.CreateOfferRequest{SellerUserID: f.buyer, BuyerUserID: f.seller, Asset: "ice", Price: 100})
	if err != nil {
		t.Fatal(err)
	}
	f.deliver(t, f.mars, f.earth)
	f.accept(t, back.ID)
	f.pay(t, f.earth, f.mars, 30) // crosses the acceptance
	for range 3 {
		f.deliver(t, f.earth, f.mars)
		f.deliver(t, f.mars, f.earth)
	}
	f.wantPosition(t, f.earth, f.mars, -30)
	f.wantPosition(t, f.mars, f.earth, 30)
	f.pay(t, f.mars, f.earth, 30)
	f.exchangeStatements(t)
	f.wantPosition(t, f.earth, f.mars, 0)
	if r := f.integrity(t); !r.OK {
		t.Fatal(r.Err())
	}
}

func TestPaymentRules(t *testing.T) {
	f := newFixture(t)
	f.completeTrade(t, 100)
	marsAdmin, _ := f.secondAdmin(t, f.mars, "marta")
	pay := func(token, colony, peer string, amount int64, kind, ref string) error {
		_, err := f.svc.RecordPayment(token, colony, service.PaymentRequest{PeerColonyID: peer, Amount: amount, Kind: kind, Reference: ref})
		return err
	}
	wantStatus(t, pay(f.admin, f.earth, f.mars, 101, "paid", "x"), http.StatusConflict, "more than the debt")
	wantStatus(t, pay(marsAdmin, f.mars, f.earth, 10, "paid", "x"), http.StatusConflict, "by the debtor")
	wantStatus(t, pay(marsAdmin, f.earth, f.mars, 10, "paid", "x"), http.StatusForbidden, "admin of another colony")
	wantStatus(t, pay(f.login(t, "seller"), f.earth, f.mars, 10, "paid", "x"), http.StatusForbidden, "trader")
	wantStatus(t, pay(f.admin, f.earth, "col_unknown", 10, "paid", "x"), http.StatusConflict, "unknown peer")
	wantStatus(t, pay(f.admin, f.earth, f.mars, 0, "paid", "x"), http.StatusBadRequest, "nothing")
	wantStatus(t, pay(f.admin, f.earth, f.mars, -5, "paid", "x"), http.StatusBadRequest, "negative")
	wantStatus(t, pay(f.admin, f.earth, f.mars, 10, "lost", "x"), http.StatusBadRequest, "other kind")
	wantStatus(t, pay(f.admin, f.earth, f.mars, 10, "paid", " "), http.StatusBadRequest, "no reference")
	wantStatus(t, pay(f.admin, f.earth, f.mars, 10, "paid", strings.Repeat("x", 201)), http.StatusBadRequest, "long reference")
	f.wantPosition(t, f.earth, f.mars, 100)
	if err := pay(f.admin, f.earth, f.mars, 100, "forgiven", "crop failure"); err != nil {
		t.Fatal(err)
	}
	f.wantPosition(t, f.earth, f.mars, 0)

	_, err := f.svc.SendStatement(f.admin, f.earth, service.StatementRequest{PeerColonyID: "col_unknown"})
	wantStatus(t, err, http.StatusConflict, "statement to a stranger")
	_, err = f.svc.SendStatement(marsAdmin, f.earth, service.StatementRequest{PeerColonyID: f.mars})
	wantStatus(t, err, http.StatusForbidden, "statement by another colony")
}

func TestPaymentNeedsTwoAdmins(t *testing.T) {
	f := newFixture(t)
	f.completeTrade(t, 100)
	on := true
	if _, err := f.svc.SetPolicy(f.admin, f.earth, service.PolicyRequest{RequireDualControl: &on}); err != nil {
		t.Fatal(err)
	}
	second, _ := f.secondAdmin(t, f.earth, "erin")
	propose := func() *domain.PendingAction {
		t.Helper()
		out, err := f.svc.RecordPayment(f.admin, f.earth, service.PaymentRequest{PeerColonyID: f.mars, Amount: 70, Kind: domain.PaymentPaid, Reference: "gold"})
		if err != nil || out.Pending == nil {
			t.Fatalf("%+v %v", out, err)
		}
		return out.Pending
	}
	a, b := propose(), propose()
	f.wantPosition(t, f.earth, f.mars, 100)
	_, err := f.svc.DecideApproval(f.admin, a.ID, true)
	wantStatus(t, err, http.StatusForbidden, "own proposal")
	if _, err := f.svc.DecideApproval(second, a.ID, true); err != nil {
		t.Fatal(err)
	}
	f.wantPosition(t, f.earth, f.mars, 30)
	_, err = f.svc.DecideApproval(second, b.ID, true)
	wantStatus(t, err, http.StatusConflict, "more than is still owed")
	f.wantPosition(t, f.earth, f.mars, 30)
}

func TestStatementsReplaceEachOther(t *testing.T) {
	advance := useClock(t)
	f := newTwoServers(t)
	f.sendStatement(t, f.earth, f.mars)
	old := f.messages(t, f.earth, f.mars, "statement")
	advance(1e9)
	f.setLimit(t, f.earth, f.mars, 70) // sends one too
	latest := f.messages(t, f.earth, f.mars, "statement")
	if len(old) != 1 || len(latest) != 1 || old[0].ID == latest[0].ID {
		t.Fatalf("%d and %d statements waiting, want one each", len(old), len(latest))
	}
	for _, e := range [][]*domain.Envelope{latest, old} { // the old one arrives last
		if _, err := f.importInto(f.mars, bundleOf(f.earth, f.mars, e...)); err != nil {
			t.Fatal(err)
		}
	}
	if s := f.at(f.mars).view(t, f.mars).Statements[f.earth]; s.CreditLimit == nil || *s.CreditLimit != 70 {
		t.Fatalf("an old statement replaced a newer one: %s", domain.MustJSON(s))
	}
}

// Both administrators see that the books differ, whichever side is wrong.
func TestStatementsShowADisagreement(t *testing.T) {
	for name, change := range map[string]func(earth, mars *domain.Colony){
		"other sum":                   func(e, m *domain.Colony) { m.NetObligations[e.ID]++ },
		"payment the creditor misses": func(e, m *domain.Colony) { m.Dealings(e.ID).Made = domain.Tally{Count: 1, Sum: 5} },
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			f.completeTrade(t, 100)
			if _, err := storage.StoreUpdate(f.svc.Store(), func(s *domain.AppState) (struct{}, error) {
				e, m := s.Colonies[f.earth], s.Colonies[f.mars]
				change(e, m)
				return struct{}{}, nil
			}); err != nil {
				t.Fatal(err)
			}
			f.sendStatement(t, f.mars, f.earth)
			f.deliver(t, f.mars, f.earth)
			f.wantStatement(t, f.earth, f.mars, domain.StatementDiffers)
			if name == "other sum" { // a debtor cannot tell a missing payment from an old statement
				f.sendStatement(t, f.earth, f.mars)
				f.deliver(t, f.earth, f.mars)
				f.wantStatement(t, f.mars, f.earth, domain.StatementDiffers)
			}
			if r := f.integrity(t); r.OK || !strings.Contains(r.Money.Problem, "do not match") {
				t.Fatalf("the integrity check misses it: %v", r.Err())
			}
		})
	}
}

func TestNonsenseFromAPeerIsHeld(t *testing.T) {
	f := newFixture(t)
	huge := domain.PaymentPayload{PaymentID: "pay_1", Amount: domain.MaxAmount + 1, Kind: "paid", Reference: "x"}
	negative := domain.PaymentPayload{PaymentID: "pay_2", Amount: -5, Kind: "paid", Reference: "x"}
	minus := int64(-1)
	envs := []*domain.Envelope{
		f.signedEnvelope(t, f.earth, f.mars, "payment_recorded", huge),
		f.signedEnvelope(t, f.earth, f.mars, "payment_recorded", negative),
		f.signedEnvelope(t, f.earth, f.mars, "statement", domain.StatementPayload{Claims: domain.Tally{Count: -1}, StatedAt: domain.NowUTC()}),
		f.signedEnvelope(t, f.earth, f.mars, "statement", domain.StatementPayload{CreditLimit: &minus, StatedAt: domain.NowUTC()}),
		f.signedEnvelope(t, f.earth, f.mars, "statement", domain.StatementPayload{StatedAt: "zzz"}), // would outlast every other
	}
	res, err := f.importInto(f.mars, bundleOf(f.earth, f.mars, envs...))
	if err != nil || res.Held != len(envs) {
		t.Fatalf("%+v %v", res, err)
	}
	f.wantPosition(t, f.mars, f.earth, 0)
	if len(f.view(t, f.mars).Statements) != 0 {
		t.Fatal("kept a statement that makes no sense")
	}
}

func TestBuyerIsWarnedBeforeTheLimitIsReached(t *testing.T) {
	f := newTwoServers(t)
	mars := f.at(f.mars)
	a, b := f.offer(t, 60), f.offer(t, 60)
	f.deliver(t, f.earth, f.mars)
	warning := func(id string) *domain.CreditWarning {
		t.Helper()
		v, err := mars.svc.GetTrade(mars.login(t, "buyer"), id, f.mars)
		if err != nil {
			t.Fatal(err)
		}
		return v.CreditWarning
	}
	if w := warning(a.ID); w != nil {
		t.Fatalf("warned without knowing a limit: %+v", w)
	}
	f.setLimit(t, f.earth, f.mars, 100)
	f.deliver(t, f.earth, f.mars)
	if w := warning(a.ID); w != nil {
		t.Fatalf("warned although it fits: %+v", w)
	}
	f.accept(t, a.ID) // in escrow, not owed yet
	if w := warning(b.ID); w == nil || w.Limit != 100 || w.Owed != 60 {
		t.Fatalf("%+v", w)
	}
	if w := warning(a.ID); w != nil {
		t.Fatalf("warned about an accepted trade: %+v", w)
	}
	f.accept(t, b.ID) // a warning, not a refusal
	f.deliver(t, f.mars, f.earth)
	f.deliver(t, f.earth, f.mars)
	f.wantOutcome(t, b.ID, "refund_decided/refunded", 60, 940)

	c := f.offer(t, 40)
	f.pay(t, f.earth, f.mars, 60)
	f.deliver(t, f.earth, f.mars)
	if w := warning(c.ID); w != nil {
		t.Fatalf("the payment is not counted: %+v", w)
	}
}

// Trusting a peer tells it the limit, without anyone sending a statement.
func TestTrustSharesTheLimit(t *testing.T) {
	f := newFixture(t)
	f.setLimit(t, f.earth, f.mars, 40)
	f.deliver(t, f.earth, f.mars)
	if s := f.view(t, f.mars).Statements[f.earth]; s.CreditLimit == nil || *s.CreditLimit != 40 {
		t.Fatalf("%+v", s)
	}
	card := remoteCard('x')
	if _, err := f.svc.TrustPeer(f.admin, f.earth, service.TrustPeerRequest{Card: &card, CreditLimit: plenty()}); err != nil {
		t.Fatal(err)
	}
	if got := f.messages(t, f.earth, card.ID, "statement"); len(got) != 1 {
		t.Fatalf("%d statements for a new peer", len(got))
	}
}

package integration

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"interstellar-trade-platform/backend/internal/domain"
	"interstellar-trade-platform/backend/internal/httpapi"
	"interstellar-trade-platform/backend/internal/service"
	"interstellar-trade-platform/backend/internal/storage"
)

// outbox lists the types of a colony's unconfirmed messages.
func (f *fixture) outbox(t *testing.T, colony string) string {
	t.Helper()
	var types []string
	f.read(t, func(s *domain.AppState) {
		for _, e := range s.Colonies[colony].Outbox {
			types = append(types, e.Type)
		}
	})
	return strings.Join(types, ",")
}

// wantNothingOpen: every message is confirmed and no payment is in escrow.
func (f *fixture) wantNothingOpen(t *testing.T) {
	t.Helper()
	f.read(t, func(s *domain.AppState) {
		for _, c := range s.Colonies {
			if len(c.Outbox)+len(c.ReceiptsDue)+len(c.ExportedUpTo)+len(c.Held) != 0 {
				t.Errorf("%s: %d unconfirmed, receipts due %v, continue at %v, %d held", c.Name, len(c.Outbox), c.ReceiptsDue, c.ExportedUpTo, len(c.Held))
			}
		}
		for _, tr := range s.Trades {
			if tr.InEscrow() {
				t.Errorf("payment for %s is still in escrow (seller side: %s)", tr.ID, s.Trade(tr.SellerColonyID, tr.ID).Status)
			}
		}
	})
}

// Every bundle of a trade is lost once; exporting again is all it takes.
func TestEveryLostBundleIsRepairedByTheNextExport(t *testing.T) {
	for name, setup := range map[string]func(*testing.T) *fixture{"one server": newFixture, "two servers": newTwoServers} {
		t.Run(name, func(t *testing.T) {
			f := setup(t)
			lossy := func(from, to string) {
				t.Helper()
				f.export(t, from, to) // lost
				f.deliver(t, from, to)
			}
			tr := f.offer(t, 100)
			lossy(f.earth, f.mars) // offer
			f.accept(t, tr.ID)
			lossy(f.mars, f.earth) // acceptance, and the receipt for the offer
			if got := f.outbox(t, f.earth); got != "settlement" {
				t.Fatalf("Earth waits for confirmation of %s", got)
			}
			lossy(f.earth, f.mars) // settlement
			if got := f.status(t, tr.ID); got != "credited/settled" {
				t.Fatalf("status %s", got)
			}
			for range 2 {
				lossy(f.mars, f.earth)
				lossy(f.earth, f.mars)
			}
			f.wantNothingOpen(t)
			if got := f.balance(t, f.earth, f.seller); got != 100 {
				t.Fatalf("seller has %d", got)
			}
		})
	}
}

func TestConfirmedMessagesAreNotSentAgain(t *testing.T) {
	f := newFixture(t)
	f.acceptedTrade(t, 100)
	b := f.export(t, f.mars, f.earth)
	if b.Receipt == nil || len(b.Receipt.EnvelopeIDs) != 1 {
		t.Fatalf("receipt %+v", b.Receipt)
	}
	for i, want := range []int{1, 0} { // delivering the receipt twice is harmless
		if res, err := f.importInto(f.earth, b); err != nil || res.Confirmed != want {
			t.Fatalf("delivery %d: %+v %v", i, res, err)
		}
	}
	if b := f.export(t, f.earth, f.mars); len(b.Messages) != 1 || b.Messages[0].Type != "settlement" {
		t.Fatalf("exported %+v", b.Messages)
	}
}

func TestOnlyThePeerCanConfirm(t *testing.T) {
	f := newFixture(t)
	f.acceptedTrade(t, 100)
	good := f.export(t, f.mars, f.earth)
	offerID := good.Receipt.EnvelopeIDs[0]
	forge := func(edit func(*domain.Receipt)) domain.Bundle {
		b := deepCopy(t, good)
		b.Messages = nil
		edit(b.Receipt)
		return b
	}
	venus, err := f.svc.CreateColony(f.admin, service.CreateColonyRequest{Name: "Venus"})
	if err != nil {
		t.Fatal(err)
	}
	for name, b := range map[string]domain.Bundle{
		"changed IDs":   forge(func(r *domain.Receipt) { r.EnvelopeIDs = append(r.EnvelopeIDs, "env_other") }),
		"no signature":  forge(func(r *domain.Receipt) { r.ColonySignature = "" }),
		"wrong sender":  forge(func(r *domain.Receipt) { r.FromColonyID = venus.ID }),
		"wrong address": forge(func(r *domain.Receipt) { r.ToColonyID = venus.ID }),
	} {
		_, err := f.importInto(f.earth, b)
		wantStatus(t, err, http.StatusBadRequest, name)
	}
	// Venus signs a receipt of its own, for a message that went to Mars.
	card := f.card(t, venus.ID)
	if _, err := f.svc.TrustPeer(f.admin, f.earth, service.TrustPeerRequest{Card: &card, CreditLimit: plenty()}); err != nil {
		t.Fatal(err)
	}
	f.dropStatements(t)
	r := &domain.Receipt{FromColonyID: venus.ID, ToColonyID: f.earth, EnvelopeIDs: []string{offerID}, IssuedAt: domain.NowUTC()}
	if _, err := storage.StoreRead(f.svc.Store(), func(s *domain.AppState) (struct{}, error) {
		r.ColonySignature, err = s.Colonies[venus.ID].SignFor(f.earth, r.Signable())
		return struct{}{}, err
	}); err != nil {
		t.Fatal(err)
	}
	res, err := f.importInto(f.earth, domain.Bundle{ID: "bdl_x", FromColonyID: venus.ID, ToColonyID: f.earth, Receipt: r})
	if err != nil || res.Confirmed != 0 || f.outbox(t, f.earth) != "offer" {
		t.Fatalf("Venus confirmed a message to Mars: %+v %v, left: %s", res, err, f.outbox(t, f.earth))
	}
}

func TestABadMessageDoesNotBlockTheOnesBehindIt(t *testing.T) {
	f := newFixture(t)
	bad := f.signedEnvelope(t, f.earth, f.mars, "nonsense", map[string]int{"trade_id": 7})
	if _, err := storage.StoreUpdate(f.svc.Store(), func(s *domain.AppState) (struct{}, error) {
		s.Colonies[f.earth].Outbox = append(s.Colonies[f.earth].Outbox, bad)
		return struct{}{}, nil
	}); err != nil {
		t.Fatal(err)
	}
	tr := f.offer(t, 100)
	if res := f.deliver(t, f.earth, f.mars); res.Held != 1 || res.ImportedCount != 1 {
		t.Fatalf("%+v", res)
	}
	if got := f.status(t, tr.ID); got != "offered/received" {
		t.Fatalf("status %s", got)
	}
	if f.deliver(t, f.mars, f.earth); f.outbox(t, f.earth) != "" {
		t.Fatalf("still unconfirmed: %s", f.outbox(t, f.earth))
	}
	if r, err := f.svc.ResolveHeld(f.admin, f.mars, bad.ID, true); err != nil || !r.Resolved {
		t.Fatalf("discard: %+v %v", r, err)
	}
}

// An export too large for one bundle continues with the next, and starts over
// with whatever is still unconfirmed.
func TestLargeOutboxIsExportedInTurns(t *testing.T) {
	f := newFixture(t)
	var envs []*domain.Envelope
	for range 9 {
		envs = append(envs, f.signedEnvelope(t, f.earth, f.mars, "offer", map[string]string{"pad": strings.Repeat("x", 1_000_000)}))
	}
	if _, err := storage.StoreUpdate(f.svc.Store(), func(s *domain.AppState) (struct{}, error) {
		s.Colonies[f.earth].Outbox = envs
		return struct{}{}, nil
	}); err != nil {
		t.Fatal(err)
	}
	first := f.export(t, f.earth, f.mars) // lost
	f.deliver(t, f.earth, f.mars)
	f.deliver(t, f.earth, f.mars)
	if again := f.export(t, f.earth, f.mars); again.Messages[0].ID != first.Messages[0].ID {
		t.Fatal("did not start over after the last message")
	}
	f.deliver(t, f.mars, f.earth) // confirms everything but the first bundle
	last := f.export(t, f.earth, f.mars)
	if len(last.Messages) != len(first.Messages) || last.Messages[0].ID != first.Messages[0].ID {
		t.Fatalf("%d messages left, want the %d of the lost bundle", len(last.Messages), len(first.Messages))
	}
}

func TestRefusedOfferIsSentAgainWhenTrustReturns(t *testing.T) {
	f := newFixture(t)
	kept, withdrawn := f.offer(t, 100), f.offer(t, 50)
	f.revoke(t, f.mars, f.earth)
	if res := f.deliver(t, f.earth, f.mars); res.RefusedOffers != 2 {
		t.Fatalf("%+v", res)
	}
	f.withdraw(t, withdrawn.ID)
	f.deliver(t, f.earth, f.mars)
	f.deliver(t, f.mars, f.earth)
	if got := f.outbox(t, f.earth); got != "offer" { // the withdrawn one is dropped
		t.Fatalf("left: %s", got)
	}
	card := f.card(t, f.earth)
	if _, err := f.svc.TrustPeer(f.admin, f.mars, service.TrustPeerRequest{Card: &card, CreditLimit: plenty()}); err != nil {
		t.Fatal(err)
	}
	f.deliver(t, f.earth, f.mars)
	if a, b := f.status(t, kept.ID), f.status(t, withdrawn.ID); a != "offered/received" || b != "withdrawn/-" {
		t.Fatalf("status %s and %s", a, b)
	}
}

func TestExpiredOfferIsNoLongerSent(t *testing.T) {
	advance := useClock(t)
	f := newFixture(t)
	f.offer(t, 100)
	advance(30 * 24 * time.Hour)
	if _, err := f.svc.SweepExpired(); err != nil {
		t.Fatal(err)
	}
	f.wantNothingOpen(t)
}

func TestDeliveryStatus(t *testing.T) {
	f := newFixture(t)
	f.acceptedTrade(t, 100)
	marsAdmin, _ := f.secondAdmin(t, f.mars, "marsadmin")
	got, err := f.svc.ListDelivery(marsAdmin, f.mars)
	if err != nil || len(got) != 1 || got[0].PeerName != "Earth" || got[0].Unconfirmed != 1 || got[0].ReceiptsDue != 1 || got[0].OldestCreatedAt == "" {
		t.Fatalf("%+v %v", got, err)
	}
	for who, token := range map[string]string{"another colony": marsAdmin, "trader": f.login(t, "seller")} {
		_, err := f.svc.ListDelivery(token, f.earth)
		wantStatus(t, err, http.StatusForbidden, who)
	}
	r := httptest.NewRequest("GET", "/api/v1/colonies/"+f.mars+"/delivery", nil)
	r.Header.Set("Authorization", "Bearer "+marsAdmin)
	w := httptest.NewRecorder()
	httpapi.NewAPI(f.svc, nil, "").Handler().ServeHTTP(w, r)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"unconfirmed":1`) {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
}

// Mars confirmed the settlement and is then restored from an older backup.
func TestPeerRestoredFromABackupGetsConfirmedMessagesAgain(t *testing.T) {
	skipOnPG(t, "restores a state file")
	f := newTwoServers(t)
	tr := f.acceptedTrade(t, 100)
	backup, err := os.ReadFile(f.marsServer.statePath)
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		f.deliver(t, f.mars, f.earth)
		f.deliver(t, f.earth, f.mars)
	}
	f.deliver(t, f.mars, f.earth)
	f.wantNothingOpen(t)

	if err := os.WriteFile(f.marsServer.statePath, backup, 0o600); err != nil {
		t.Fatal(err)
	}
	st, err := storage.NewStore(f.marsServer.statePath)
	if err != nil {
		t.Fatal(err)
	}
	f.marsServer.svc = service.NewService(st)
	if got := f.status(t, tr.ID); got != "credited/accepted" {
		t.Fatalf("status %s", got)
	}
	list, err := f.svc.ListExportedBundles(f.admin, f.earth)
	if err != nil || len(list) != 2 { // offer, settlement
		t.Fatalf("%+v %v", list, err)
	}
	for _, b := range list {
		stored, err := f.svc.GetExportedBundle(f.admin, b.ID)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := f.importInto(f.mars, deepCopy(t, stored)); err != nil {
			t.Fatal(err)
		}
	}
	for range 2 {
		f.deliver(t, f.mars, f.earth)
		f.deliver(t, f.earth, f.mars)
	}
	f.wantNothingOpen(t)
	f.checkPairs(t)
	if got := f.status(t, tr.ID); got != "credited/settled" || f.balance(t, f.earth, f.seller) != 100 {
		t.Fatalf("status %s, seller %d", got, f.balance(t, f.earth, f.seller))
	}
}

// More messages than one receipt names are confirmed in turns.
func TestManyMessagesAreConfirmedInTurns(t *testing.T) {
	f := newFixture(t)
	if _, err := storage.StoreUpdate(f.svc.Store(), func(s *domain.AppState) (struct{}, error) {
		earth := s.Colonies[f.earth]
		for i := range 1500 { // answers to nothing: Mars has already processed them
			env := &domain.Envelope{ID: fmt.Sprintf("env_%d", i), Type: "offer", FromColonyID: f.earth, ToColonyID: f.mars, Payload: []byte("{}")}
			earth.Outbox = append(earth.Outbox, env)
			s.Colonies[f.mars].ProcessedEnvelopes[env.ID] = true
		}
		return struct{}{}, nil
	}); err != nil {
		t.Fatal(err)
	}
	for _, want := range []int{1000, 500} {
		f.deliver(t, f.earth, f.mars)
		if res := f.deliver(t, f.mars, f.earth); res.Confirmed != want {
			t.Fatalf("confirmed %d, want %d", res.Confirmed, want)
		}
	}
	f.wantNothingOpen(t)
}

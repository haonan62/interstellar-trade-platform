package integration

import (
	"net/http"
	"testing"
	"time"

	"interstellar-trade-platform/backend/internal/domain"
	"interstellar-trade-platform/backend/internal/service"
	"interstellar-trade-platform/backend/internal/storage"
)

func TestExpiredOfferCannotBeAcceptedAndIsSwept(t *testing.T) {
	advance := useClock(t)
	f := newFixture(t)
	tr, err := f.svc.CreateOffer(f.admin, service.CreateOfferRequest{SellerUserID: f.seller, BuyerUserID: f.buyer, Asset: "ore", Price: 100, TTLSeconds: 60})
	if err != nil {
		t.Fatal(err)
	}
	if tr.ExpiresAt == "" {
		t.Fatal("offer has no expiry")
	}
	offerBundle := f.export(t, f.earth, f.mars)
	if _, err := f.importInto(f.mars, offerBundle); err != nil {
		t.Fatal(err)
	}
	advance(2 * time.Minute)
	if _, err := f.svc.AcceptTrade(f.admin, tr.ID, nil); err == nil {
		t.Fatal("accepted an expired offer")
	}
	if got := f.balance(t, f.mars, f.buyer); got != 1000 {
		t.Fatalf("buyer debited: %d", got)
	}
	if n, err := f.svc.SweepExpired(); err != nil || n != 2 { // each side's own record
		t.Fatalf("sweep n=%d err=%v", n, err)
	}
	if got := f.status(t, tr.ID); got != "expired/expired" {
		t.Fatalf("status %s", got)
	}
	if n, _ := f.svc.SweepExpired(); n != 0 {
		t.Fatal("sweep not idempotent")
	}
	// A late-delivered duplicate offer must not resurrect it.
	replay := f.signedEnvelope(t, f.earth, f.mars, "offer", offerPayloadOf(t, f, tr.ID))
	_, _ = f.importInto(f.mars, bundleOf(f.earth, f.mars, replay))
	if got := f.status(t, tr.ID); got != "expired/expired" {
		t.Fatalf("expired offer resurrected: %s", got)
	}
}

func TestSweepNeverTouchesEscrow(t *testing.T) {
	advance := useClock(t)
	f := newFixture(t)
	tr, err := f.svc.CreateOffer(f.admin, service.CreateOfferRequest{SellerUserID: f.seller, BuyerUserID: f.buyer, Asset: "ore", Price: 100, TTLSeconds: 60})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.importInto(f.mars, f.export(t, f.earth, f.mars)); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.AcceptTrade(f.admin, tr.ID, nil); err != nil {
		t.Fatal(err)
	}
	advance(24 * time.Hour)
	if n, _ := f.svc.SweepExpired(); n != 1 { // the seller colony does not know yet
		t.Fatalf("swept %d records", n)
	}
	if got := f.status(t, tr.ID); got != "expired/accepted" {
		t.Fatalf("status %s", got)
	}
}

func TestWithdrawnOfferReachesTheBuyerColonyByMessage(t *testing.T) {
	f := newFixture(t)
	tr := f.offer(t, 100)
	f.deliver(t, f.earth, f.mars)
	f.withdraw(t, tr.ID)
	if got := f.status(t, tr.ID); got != "withdrawn/received" {
		t.Fatalf("status %s: the buyer colony cannot know yet", got)
	}
	f.deliver(t, f.earth, f.mars)
	if got := f.status(t, tr.ID); got != "withdrawn/withdrawn" {
		t.Fatalf("status %s", got)
	}
	if _, err := f.svc.AcceptTrade(f.admin, tr.ID, nil); err == nil {
		t.Fatal("accepted a withdrawn offer")
	}
}

// The buyer accepts before the withdrawal arrives: the payment comes back.
func TestAcceptanceCrossingAWithdrawalIsRefunded(t *testing.T) {
	f := newFixture(t)
	tr := f.acceptedTrade(t, 100)
	f.withdraw(t, tr.ID)
	f.deliver(t, f.earth, f.mars)
	if got := f.status(t, tr.ID); got != "withdrawn/accepted" {
		t.Fatalf("status %s", got)
	}
	f.deliver(t, f.mars, f.earth)
	f.deliver(t, f.earth, f.mars)
	if got := f.status(t, tr.ID); got != "refund_decided/refunded" {
		t.Fatalf("status %s", got)
	}
	if b, s := f.balance(t, f.mars, f.buyer), f.balance(t, f.earth, f.seller); b != 1000 || s != 0 {
		t.Fatalf("buyer %d seller %d", b, s)
	}
}

// Same, but the acceptance is lost and only the buyer's cancel request arrives.
func TestCancelRequestForAWithdrawnOfferIsRefunded(t *testing.T) {
	f := newFixture(t)
	tr := f.acceptedTrade(t, 100)
	f.withdraw(t, tr.ID)
	f.export(t, f.mars, f.earth) // lost
	f.requestCancel(t, tr.ID)
	f.deliver(t, f.mars, f.earth)
	f.deliver(t, f.earth, f.mars)
	if got := f.status(t, tr.ID); got != "refund_decided/refunded" || f.balance(t, f.mars, f.buyer) != 1000 {
		t.Fatalf("status %s, buyer %d", got, f.balance(t, f.mars, f.buyer))
	}
}

// Lost acceptance + cancel: the buyer is refunded ONLY through the seller
// colony's signed decision, and a late copy of the acceptance cannot credit the
// seller afterwards (no double spend).
func TestCancelRequestRefundsAndLateAcceptanceIsIgnored(t *testing.T) {
	f := newFixture(t)
	tr := f.acceptedTrade(t, 100)
	if got := f.balance(t, f.mars, f.buyer); got != 900 {
		t.Fatalf("buyer balance %d", got)
	}
	late := f.export(t, f.mars, f.earth) // carries the acceptance, arrives last
	f.requestCancel(t, tr.ID)
	if got := f.balance(t, f.mars, f.buyer); got != 900 {
		t.Fatalf("buyer refunded locally before seller decision: %d", got)
	}
	cancel := f.export(t, f.mars, f.earth)
	if len(cancel.Messages) != 1 || cancel.Messages[0].Type != "cancel_request" {
		t.Fatalf("the request must replace the unconfirmed acceptance: %+v", cancel.Messages)
	}
	if _, err := f.importInto(f.earth, cancel); err != nil {
		t.Fatal(err)
	}
	if got := f.status(t, tr.ID); got != "refund_decided/accepted" {
		t.Fatalf("status %s", got)
	}
	if got := f.balance(t, f.earth, f.seller); got != 0 {
		t.Fatalf("seller credited %d", got)
	}
	// Refund travels back.
	if _, err := f.importInto(f.mars, f.export(t, f.earth, f.mars)); err != nil {
		t.Fatal(err)
	}
	if got := f.status(t, tr.ID); got != "refund_decided/refunded" {
		t.Fatalf("status %s", got)
	}
	if got := f.balance(t, f.mars, f.buyer); got != 1000 {
		t.Fatalf("buyer balance after refund %d", got)
	}
	// Now the delayed acceptance finally arrives.
	res, err := f.importInto(f.earth, late)
	if err != nil || res.ImportedCount != 0 {
		t.Fatalf("late acceptance applied: %+v %v", res, err)
	}
	if got := f.balance(t, f.earth, f.seller); got != 0 {
		t.Fatalf("seller credited %d after refund (double spend)", got)
	}
}

// Acceptance wins the race: the seller colony credits, the cancel is moot and
// the buyer is NOT refunded.
func TestCancelAfterSellerCreditedIsMoot(t *testing.T) {
	f := newFixture(t)
	tr := f.acceptedTrade(t, 100)
	acceptance := f.export(t, f.mars, f.earth)
	f.requestCancel(t, tr.ID)
	if _, err := f.importInto(f.earth, acceptance); err != nil {
		t.Fatal(err)
	}
	f.deliver(t, f.mars, f.earth) // the cancel request
	if got := f.balance(t, f.earth, f.seller); got != 100 {
		t.Fatalf("seller balance %d", got)
	}
	if got := f.status(t, tr.ID); got != "credited/accepted" {
		t.Fatalf("status %s", got)
	}
	if got := f.balance(t, f.mars, f.buyer); got != 900 {
		t.Fatalf("buyer wrongly refunded: %d", got)
	}
}

func TestLateAcceptanceIsRefundedNotCredited(t *testing.T) {
	f := newFixture(t)
	tr := f.acceptedTrade(t, 100)
	// Mars claims an acceptance time after Earth's expiry.
	f.editRecord(t, f.earth, tr.ID, func(r *domain.Trade) {
		r.ExpiresAt = time.Now().Add(-48 * time.Hour).UTC().Format(time.RFC3339)
	})
	if _, err := f.importInto(f.earth, f.export(t, f.mars, f.earth)); err != nil {
		t.Fatal(err)
	}
	if got := f.status(t, tr.ID); got != "refund_decided/accepted" {
		t.Fatalf("status %s", got)
	}
	if got := f.balance(t, f.earth, f.seller); got != 0 {
		t.Fatalf("seller credited %d", got)
	}
	if _, err := f.importInto(f.mars, f.export(t, f.earth, f.mars)); err != nil {
		t.Fatal(err)
	}
	if got := f.balance(t, f.mars, f.buyer); got != 1000 {
		t.Fatalf("buyer balance %d", got)
	}
}

// Signed in time, but slow: still credited until the settle-by date.
func TestTimelyAcceptanceIsCreditedUntilTheSettleByDate(t *testing.T) {
	for _, c := range []struct {
		name     string
		delay    time.Duration
		oldOffer bool // from before the settle-by date existed
		status   string
		seller   int64
		custom   int64
	}{
		{name: "after expiry", delay: 10 * 24 * time.Hour, status: "credited/settled", seller: 100},
		{name: "after settle-by", delay: 40 * 24 * time.Hour, status: "refund_decided/refunded"},
		{name: "old offer after expiry", delay: 10 * 24 * time.Hour, oldOffer: true, status: "credited/settled", seller: 100},
		{name: "old offer after the default", delay: 40 * 24 * time.Hour, oldOffer: true, status: "refund_decided/refunded"},
		{name: "chosen window", delay: 40 * 24 * time.Hour, custom: 60 * 86400, status: "credited/settled", seller: 100},
	} {
		t.Run(c.name, func(t *testing.T) {
			advance := useClock(t)
			f := newFixture(t)
			tr, err := f.svc.CreateOffer(f.admin, service.CreateOfferRequest{SellerUserID: f.seller, BuyerUserID: f.buyer, Asset: "ore", Price: 100, TTLSeconds: 60, SettleWithinSeconds: c.custom})
			if err != nil {
				t.Fatal(err)
			}
			f.deliver(t, f.earth, f.mars)
			if _, err := f.svc.AcceptTrade(f.admin, tr.ID, nil); err != nil {
				t.Fatal(err)
			}
			if c.oldOffer {
				f.editRecord(t, f.earth, tr.ID, func(r *domain.Trade) { r.SettleBy = "" })
			}
			advance(c.delay)
			if _, err := f.svc.SweepExpired(); err != nil {
				t.Fatal(err)
			}
			if got := f.status(t, tr.ID); got != "expired/accepted" {
				t.Fatalf("status %s", got)
			}
			f.deliver(t, f.mars, f.earth)
			f.deliver(t, f.earth, f.mars)
			if got := f.status(t, tr.ID); got != c.status || f.balance(t, f.earth, f.seller) != c.seller || f.balance(t, f.mars, f.buyer) != 1000-c.seller {
				t.Fatalf("status %s, seller %d, buyer %d", got, f.balance(t, f.earth, f.seller), f.balance(t, f.mars, f.buyer))
			}
			if r := f.integrity(t); !r.OK {
				t.Fatal(r.Err())
			}
		})
	}
}

// A refund or settlement for something the buyer colony never paid moves no
// money and does not block the bundle; an administrator has to look at it.
func TestMessagesThatContradictTheBuyersRecordAreHeld(t *testing.T) {
	f := newFixture(t)
	tr := f.offer(t, 100)
	f.deliver(t, f.earth, f.mars)
	refund := f.signedEnvelope(t, f.earth, f.mars, "refund", domain.RefundPayload{TradeID: tr.ID, BuyerUserID: f.buyer, BuyerColonyID: f.mars, SellerColonyID: f.earth, RefundAmount: 100, DecidedAt: domain.NowUTC()})
	settle := f.signedEnvelope(t, f.earth, f.mars, "settlement", domain.SettlementPayload{TradeID: tr.ID, SellerUserID: f.seller, SellerColonyID: f.earth, CreditAmount: 100, AcceptedFromColony: f.mars, SettledAt: domain.NowUTC()})
	res, err := f.importInto(f.mars, bundleOf(f.earth, f.mars, refund, settle))
	if err != nil || res.Held != 2 || res.ImportedCount != 0 {
		t.Fatalf("%+v %v", res, err)
	}
	if got := f.status(t, tr.ID); got != "offered/received" || f.balance(t, f.mars, f.buyer) != 1000 {
		t.Fatalf("status %s, buyer %d", got, f.balance(t, f.mars, f.buyer))
	}
	if r := f.integrity(t); !r.OK {
		t.Fatal(r.Err())
	}
}

func TestReplayedRefundDoesNotDoubleCredit(t *testing.T) {
	f := newFixture(t)
	tr := f.acceptedTrade(t, 100)
	f.requestCancel(t, tr.ID)
	all := f.export(t, f.mars, f.earth)
	if _, err := f.importInto(f.earth, onlyType(all, "cancel_request")); err != nil {
		t.Fatal(err)
	}
	refundBundle := f.export(t, f.earth, f.mars)
	if _, err := f.importInto(f.mars, refundBundle); err != nil {
		t.Fatal(err)
	}
	rewrapped := f.signedEnvelope(t, f.earth, f.mars, "refund", refundBundle.Messages[0].Payload)
	_, _ = f.importInto(f.mars, bundleOf(f.earth, f.mars, rewrapped))
	if got := f.balance(t, f.mars, f.buyer); got != 1000 {
		t.Fatalf("buyer balance %d, want 1000", got)
	}
}

func TestForceRefundNeedsSecondAdmin(t *testing.T) {
	f := newFixture(t)
	marsAdmin, _ := f.secondAdmin(t, f.mars, "marsadmin")
	tr := f.acceptedTrade(t, 100)
	pa, err := f.svc.ProposeForceRefund(marsAdmin, tr.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got := f.balance(t, f.mars, f.buyer); got != 900 {
		t.Fatalf("proposal changed balance: %d", got)
	}
	if _, err := f.svc.DecideApproval(marsAdmin, pa.ID, true); err == nil {
		t.Fatal("proposer approved their own proposal")
	}
	if _, err := f.svc.DecideApproval(f.admin, pa.ID, true); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.DecideApproval(f.admin, pa.ID, true); err == nil {
		t.Fatal("approval executed twice")
	}
	f.wantForceRefunded(t, tr.ID, 1100)
	_, err = f.svc.ProposeForceRefund(marsAdmin, tr.ID)
	wantStatus(t, err, http.StatusConflict, "second force refund")
}

// wantForceRefunded: the buyer has the money back as a mint, and the payment is
// still in escrow.
func (f *fixture) wantForceRefunded(t *testing.T, tradeID string, minted int64) {
	t.Helper()
	if got := f.balance(t, f.mars, f.buyer); got != 1000 {
		t.Fatalf("buyer balance %d", got)
	}
	if r := f.record(t, f.mars, tradeID); r.Status != domain.StatusAccepted || r.ForceRefundedAt == "" {
		t.Fatalf("buyer record %+v", r)
	}
	f.wantMinted(t, minted)
}

func (f *fixture) wantMinted(t *testing.T, want int64) {
	t.Helper()
	got, _ := storage.StoreRead(f.svc.Store(), func(s *domain.AppState) (int64, error) { return s.Colonies[f.mars].MintedTotal, nil })
	if got != want {
		t.Fatalf("minted %d, want %d", got, want)
	}
	if r := f.integrity(t); !r.OK {
		t.Fatal(r.Err())
	}
}

func (f *fixture) forceRefund(t *testing.T, tradeID string) error {
	t.Helper()
	marsAdmin, _ := f.secondAdmin(t, f.mars, "marsadmin")
	pa, err := f.svc.ProposeForceRefund(marsAdmin, tradeID)
	if err != nil {
		t.Fatal(err)
	}
	_, err = f.svc.DecideApproval(f.admin, pa.ID, true)
	return err
}

// The seller colony cannot know about the force refund, so it credits a late
// acceptance: the new money stays counted as minted.
func TestForceRefundThenSettlementKeepsTheMint(t *testing.T) {
	f := newFixture(t)
	tr := f.acceptedTrade(t, 100)
	if err := f.forceRefund(t, tr.ID); err != nil {
		t.Fatal(err)
	}
	f.deliver(t, f.mars, f.earth)
	f.deliver(t, f.earth, f.mars)
	if got := f.status(t, tr.ID); got != "credited/settled" || f.balance(t, f.earth, f.seller) != 100 || f.balance(t, f.mars, f.buyer) != 1000 {
		t.Fatalf("status %s, seller %d, buyer %d", got, f.balance(t, f.earth, f.seller), f.balance(t, f.mars, f.buyer))
	}
	f.wantMinted(t, 1100)
}

func TestForceRefundThenRefundCancelsTheMint(t *testing.T) {
	f := newFixture(t)
	tr := f.acceptedTrade(t, 100)
	if err := f.forceRefund(t, tr.ID); err != nil {
		t.Fatal(err)
	}
	f.export(t, f.mars, f.earth) // acceptance lost
	f.requestCancel(t, tr.ID)
	f.deliver(t, f.mars, f.earth)
	refund := f.export(t, f.earth, f.mars)
	for range 2 { // delivered twice
		if _, err := f.importInto(f.mars, refund); err != nil {
			t.Fatal(err)
		}
		if got := f.status(t, tr.ID); got != "refund_decided/refunded" || f.balance(t, f.mars, f.buyer) != 1000 {
			t.Fatalf("status %s, buyer %d: must not be paid twice", got, f.balance(t, f.mars, f.buyer))
		}
		f.wantMinted(t, 1000)
	}
}

func TestForceRefundCountsAgainstTheMintCap(t *testing.T) {
	f := newFixture(t)
	capv := int64(1050)
	if _, err := f.svc.SetPolicy(f.admin, f.mars, service.PolicyRequest{MintCap: &capv}); err != nil {
		t.Fatal(err)
	}
	tr := f.acceptedTrade(t, 100)
	wantStatus(t, f.forceRefund(t, tr.ID), http.StatusConflict, "beyond the cap")
	if got := f.balance(t, f.mars, f.buyer); got != 900 {
		t.Fatalf("buyer %d", got)
	}
	f.wantMinted(t, 1000)
}

func TestMintDualControlAndCap(t *testing.T) {
	advance := useClock(t)
	f := newFixture(t)
	marsAdmin, _ := f.secondAdmin(t, f.mars, "marsadmin")
	on := true
	if _, err := f.svc.SetPolicy(f.admin, f.mars, service.PolicyRequest{RequireDualControl: &on}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.Mint(f.admin, service.MintRequest{ColonyID: f.mars, UserID: f.buyer, Amount: 10}); err == nil {
		t.Fatal("direct mint allowed under dual control")
	}
	out, err := f.svc.MintOrPropose(f.admin, service.MintRequest{ColonyID: f.mars, UserID: f.buyer, Amount: 10})
	if err != nil || out.Pending == nil {
		t.Fatalf("want pending, got %+v %v", out, err)
	}
	if got := f.balance(t, f.mars, f.buyer); got != 1000 {
		t.Fatalf("proposal minted: %d", got)
	}
	if _, err := f.svc.DecideApproval(f.admin, out.Pending.ID, true); err == nil {
		t.Fatal("self-approval allowed")
	}
	if _, err := f.svc.DecideApproval(marsAdmin, out.Pending.ID, true); err != nil {
		t.Fatal(err)
	}
	if got := f.balance(t, f.mars, f.buyer); got != 1010 {
		t.Fatalf("balance %d", got)
	}
	// Expired proposals cannot be approved.
	out2, err := f.svc.MintOrPropose(f.admin, service.MintRequest{ColonyID: f.mars, UserID: f.buyer, Amount: 5})
	if err != nil || out2.Pending == nil {
		t.Fatal("no pending")
	}
	advance(service.PendingActionTTL + time.Hour)
	if _, err := f.svc.DecideApproval(marsAdmin, out2.Pending.ID, true); err == nil {
		t.Fatal("expired approval executed")
	}
	// Policy changes are themselves dual-controlled while enabled.
	off := false
	pol, err := f.svc.SetPolicy(f.admin, f.mars, service.PolicyRequest{RequireDualControl: &off})
	if err != nil || pol.Pending == nil {
		t.Fatalf("policy change not proposed: %+v %v", pol, err)
	}
}

func TestMintCapEnforced(t *testing.T) {
	f := newFixture(t) // 1000 already minted on Mars
	low := int64(500)
	if _, err := f.svc.SetPolicy(f.admin, f.mars, service.PolicyRequest{MintCap: &low}); err == nil {
		t.Fatal("cap below already-minted supply accepted")
	}
	capv := int64(1500)
	if _, err := f.svc.SetPolicy(f.admin, f.mars, service.PolicyRequest{MintCap: &capv}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.Mint(f.admin, service.MintRequest{ColonyID: f.mars, UserID: f.buyer, Amount: 600}); err == nil {
		t.Fatal("mint beyond cap accepted")
	}
	if _, err := f.svc.Mint(f.admin, service.MintRequest{ColonyID: f.mars, UserID: f.buyer, Amount: 500}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.Mint(f.admin, service.MintRequest{ColonyID: f.mars, UserID: f.buyer, Amount: 1}); err == nil {
		t.Fatal("mint beyond cap accepted")
	}
}

func TestMintedTotalBackfillFromLedger(t *testing.T) {
	skipOnPG(t, "backfill applies to state files")
	f := newFixture(t)
	_, _ = storage.StoreUpdate(f.svc.Store(), func(s *domain.AppState) (struct{}, error) {
		s.Colonies[f.mars].MintedTotal = 0
		return struct{}{}, nil
	})
	store, err := storage.NewStore(f.statePath)
	if err != nil {
		t.Fatal(err)
	}
	got, _ := storage.StoreRead(store, func(s *domain.AppState) (int64, error) { return s.Colonies[f.mars].MintedTotal, nil })
	if got != 1000 {
		t.Fatalf("backfilled %d, want 1000", got)
	}
}

func TestOldOfferWithoutExpiryStillVerifies(t *testing.T) {
	// omitempty must keep pre-expiry signatures valid.
	with := domain.OfferUserSignable{TradeID: "t", Asset: "a", Price: 1}
	b1 := string(domain.MustJSON(with))
	if want := `{"trade_id":"t","asset":"a","price":1,"seller_user_id":"","seller_colony_id":"","buyer_user_id":"","buyer_colony_id":"","created_at":""}`; b1 != want {
		t.Fatalf("signable bytes changed for legacy offers:\n%s", b1)
	}
}

// offerPayloadOf rebuilds the offer exactly as the seller colony signed it.
func offerPayloadOf(t *testing.T, f *fixture, tradeID string) domain.OfferPayload {
	t.Helper()
	var p domain.OfferPayload
	_, _ = storage.StoreRead(f.svc.Store(), func(s *domain.AppState) (struct{}, error) {
		tr := s.Trade(f.earth, tradeID)
		p = domain.OfferPayload{TradeID: tr.ID, Asset: tr.Asset, Price: tr.Price, SellerUserID: tr.SellerUserID, SellerName: s.Users[tr.SellerUserID].DisplayName, SellerColonyID: tr.SellerColonyID, BuyerUserID: tr.BuyerUserID, BuyerName: s.Users[tr.BuyerUserID].DisplayName, BuyerColonyID: tr.BuyerColonyID, CreatedAt: tr.CreatedAt, ExpiresAt: tr.ExpiresAt, SellerSignature: tr.SellerSignature, SettleBy: tr.SettleBy, BuyerUsername: tr.BuyerUsername}
		return struct{}{}, nil
	})
	return p
}

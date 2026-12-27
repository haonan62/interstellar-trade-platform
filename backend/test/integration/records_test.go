package integration

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"strings"
	"testing"

	"interstellar-trade-platform/backend/internal/domain"
	"interstellar-trade-platform/backend/internal/httpapi"
	"interstellar-trade-platform/backend/internal/service"
	"interstellar-trade-platform/backend/internal/storage"
)

func (f *fixture) held(t *testing.T, colony string) []domain.HeldMessage {
	t.Helper()
	h, err := f.svc.ListHeld(f.admin, colony)
	if err != nil {
		t.Fatal(err)
	}
	return h
}

// ---- each side sees only its own record ----

func TestUsersSeeOnlyTheirOwnColonysRecord(t *testing.T) {
	f := newFixture(t)
	tr := f.acceptedTrade(t, 100)
	for _, c := range []struct{ user, colony, side, status string }{
		{"seller", f.earth, "seller", "offered"}, // Earth has not heard of the acceptance
		{"buyer", f.mars, "buyer", "accepted"},
	} {
		tok := f.login(t, c.user)
		list, err := f.svc.ListTrades(tok)
		if err != nil || len(list) != 1 || list[0].ColonyID != c.colony || list[0].Side != c.side || list[0].Status != c.status {
			t.Fatalf("%s lists %+v %v", c.user, list, err)
		}
		got, err := f.svc.GetTrade(tok, tr.ID, "")
		if err != nil || got.ColonyID != c.colony || got.SellerColonyName != "Earth" || got.BuyerColonyName != "Mars" {
			t.Fatalf("%s gets %+v %v", c.user, got, err)
		}
	}
	_, err := f.svc.GetTrade(f.login(t, "seller"), tr.ID, f.mars)
	wantStatus(t, err, http.StatusNotFound, "the other colony's record")

	list, err := f.svc.ListTrades(f.admin)
	if err != nil || len(list) != 2 {
		t.Fatalf("super_admin lists %+v %v", list, err)
	}
	d, err := f.svc.Dashboard(f.admin)
	if err != nil || d.Counts.Trades != 1 {
		t.Fatalf("one trade counted as %d (%v)", d.Counts.Trades, err)
	}
	_, err = f.svc.GetTrade(f.admin, tr.ID, "")
	wantStatus(t, err, http.StatusBadRequest, "ambiguous for super_admin")
	_, err = f.svc.CancelTrade(f.admin, tr.ID, "", nil)
	wantStatus(t, err, http.StatusBadRequest, "withdraw or cancel request?")
}

// ---- held messages ----

func TestWithdrawalOvertakingItsOfferIsHeldThenApplied(t *testing.T) {
	f := newFixture(t)
	other := f.acceptedTrade(t, 50)
	tr := f.offer(t, 100)
	offer := onlyType(f.export(t, f.earth, f.mars), "offer")
	f.withdraw(t, tr.ID)
	withdrawal := onlyType(f.export(t, f.earth, f.mars), "offer_withdrawn")
	f.deliver(t, f.mars, f.earth)
	withdrawal.Messages = append(withdrawal.Messages, onlyType(f.export(t, f.earth, f.mars), "settlement").Messages...)

	res, err := f.importInto(f.mars, withdrawal)
	if err != nil || res.Held != 1 || res.ImportedCount != 1 {
		t.Fatalf("%+v %v", res, err)
	}
	if got := f.status(t, other.ID); got != "credited/settled" {
		t.Fatalf("a held message blocked the rest of the bundle: %s", got)
	}
	if h := f.held(t, f.mars); len(h) != 1 || h[0].TradeID != tr.ID || h[0].Reason == "" {
		t.Fatalf("held %+v", h)
	}
	if res, err = f.importInto(f.mars, withdrawal); err != nil || res.Held != 0 || res.SkippedDuplicates != 2 {
		t.Fatalf("second delivery: %+v %v", res, err)
	}
	if res, err = f.importInto(f.mars, offer); err != nil || res.ImportedCount != 2 {
		t.Fatalf("offer: %+v %v", res, err)
	}
	if got := f.status(t, tr.ID); got != "withdrawn/withdrawn" || len(f.held(t, f.mars)) != 0 {
		t.Fatalf("status %s, still held: %+v", got, f.held(t, f.mars))
	}
}

func TestAdminResolvesHeldMessages(t *testing.T) {
	f := newFixture(t)
	tr := f.acceptedTrade(t, 100)
	f.deliver(t, f.mars, f.earth)
	settlement := f.export(t, f.earth, f.mars)
	// As if Mars had been restored from a backup without this record.
	var lost domain.Trade
	f.editRecord(t, f.mars, tr.ID, func(r *domain.Trade) { lost = *r; r.Status = domain.StatusReceived })
	if res, err := f.importInto(f.mars, settlement); err != nil || res.Held != 1 {
		t.Fatalf("%+v %v", res, err)
	}
	env := settlement.Messages[0].ID

	marsAdmin, _ := f.secondAdmin(t, f.mars, "marsadmin")
	earthAdmin, _ := f.secondAdmin(t, f.earth, "earthadmin")
	_, err := f.svc.ListHeld(earthAdmin, f.mars)
	wantStatus(t, err, http.StatusForbidden, "another colony's list")
	_, err = f.svc.ResolveHeld(earthAdmin, f.mars, env, true)
	wantStatus(t, err, http.StatusForbidden, "another colony's admin")
	_, err = f.svc.ResolveHeld(marsAdmin, f.mars, "env_x", false)
	wantStatus(t, err, http.StatusNotFound, "unknown message")

	r, err := f.svc.ResolveHeld(marsAdmin, f.mars, env, false)
	if err != nil || r.Resolved || r.Reason == "" || len(f.held(t, f.mars)) != 1 {
		t.Fatalf("retry too early: %+v %v", r, err)
	}
	f.editRecord(t, f.mars, tr.ID, func(r *domain.Trade) { *r = lost })
	r, err = f.svc.ResolveHeld(marsAdmin, f.mars, env, false)
	if err != nil || !r.Resolved || len(f.held(t, f.mars)) != 0 {
		t.Fatalf("retry: %+v %v", r, err)
	}
	if got := f.status(t, tr.ID); got != "credited/settled" {
		t.Fatalf("status %s", got)
	}

	// Discarding is final and changes no money.
	stray := f.signedEnvelope(t, f.earth, f.mars, "offer_withdrawn", domain.OfferWithdrawnPayload{TradeID: "trd_x", SellerColonyID: f.earth, BuyerColonyID: f.mars})
	if _, err := f.importInto(f.mars, bundleOf(f.earth, f.mars, stray)); err != nil {
		t.Fatal(err)
	}
	if r, err = f.svc.ResolveHeld(marsAdmin, f.mars, stray.ID, true); err != nil || !r.Resolved || len(f.held(t, f.mars)) != 0 {
		t.Fatalf("discard: %+v %v", r, err)
	}
	if r := f.integrity(t); !r.OK {
		t.Fatal(r.Err())
	}
}

func TestHeldMessagesAreLimited(t *testing.T) {
	f := newFixture(t)
	if _, err := storage.StoreUpdateScoped(f.svc.Store(), storage.Scope{Colonies: []string{f.mars}}, func(s *domain.AppState) (struct{}, error) {
		for range service.MaxHeldMessages {
			id, _ := domain.NewID("env")
			s.Colonies[f.mars].Held = append(s.Colonies[f.mars].Held, &domain.HeldMessage{Envelope: &domain.Envelope{ID: id, Payload: json.RawMessage("{}")}})
		}
		return struct{}{}, nil
	}); err != nil {
		t.Fatal(err)
	}
	stray := f.signedEnvelope(t, f.earth, f.mars, "offer_withdrawn", domain.OfferWithdrawnPayload{TradeID: "trd_x", SellerColonyID: f.earth, BuyerColonyID: f.mars})
	_, err := f.importInto(f.mars, bundleOf(f.earth, f.mars, stray))
	wantStatus(t, err, http.StatusConflict, "too many held messages")
}

func TestHeldAndCancelEndpoints(t *testing.T) {
	f := newFixture(t)
	tr := f.acceptedTrade(t, 100)
	stray := f.signedEnvelope(t, f.earth, f.mars, "offer_withdrawn", domain.OfferWithdrawnPayload{TradeID: "trd_x", SellerColonyID: f.earth, BuyerColonyID: f.mars})
	if _, err := f.importInto(f.mars, bundleOf(f.earth, f.mars, stray)); err != nil {
		t.Fatal(err)
	}
	h := httpapi.NewAPI(f.svc, nil, "").Handler()
	call := func(method, path, want string) {
		t.Helper()
		r := httptest.NewRequest(method, path, nil)
		r.Header.Set("Authorization", "Bearer "+f.admin)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), want) {
			t.Fatalf("%s %s: %d %s", method, path, w.Code, w.Body)
		}
	}
	base := "/api/v1/colonies/" + f.mars + "/held"
	call("GET", base, stray.ID)
	call("POST", base+"/"+stray.ID+"/retry", `"resolved":false`)
	call("POST", base+"/"+stray.ID+"/discard", `"resolved":true`)
	call("GET", "/api/v1/trades/"+tr.ID+"?colony_id="+f.mars, `"side":"buyer"`)
	call("POST", "/api/v1/trades/"+tr.ID+"/cancel?colony_id="+f.earth, `"status":"withdrawn"`)
}

// ---- username@colony ----

func (f *fixture) offerTo(address string) (domain.TradeView, error) {
	return f.svc.CreateOffer(f.admin, service.CreateOfferRequest{SellerUserID: f.seller, BuyerAddress: address, Asset: "ore", Price: 100})
}

func TestOfferToAnAddress(t *testing.T) {
	f := newFixture(t)
	for _, address := range []string{"buyer@Mars", " BUYER @ mars", "buyer@" + f.mars} {
		tr, err := f.offerTo(address)
		if err != nil {
			t.Fatalf("%q: %v", address, err)
		}
		if tr.BuyerUserID != "" || tr.BuyerName != "buyer" || tr.BuyerColonyID != f.mars {
			t.Fatalf("%q: Earth should not know the buyer: %+v", address, tr)
		}
		f.deliver(t, f.earth, f.mars)
		if r := f.record(t, f.mars, tr.ID); r.Status != "received" || r.BuyerUserID != f.buyer {
			t.Fatalf("%q: %+v", address, r)
		}
		if _, err := f.svc.AcceptTrade(f.login(t, "buyer"), tr.ID, nil); err != nil {
			t.Fatal(err)
		}
		f.deliver(t, f.mars, f.earth)
		f.deliver(t, f.earth, f.mars)
		if got := f.status(t, tr.ID); got != "credited/settled" || f.record(t, f.earth, tr.ID).BuyerUserID != f.buyer {
			t.Fatalf("%q: status %s", address, got)
		}
	}
	if got := f.balance(t, f.earth, f.seller); got != 300 {
		t.Fatalf("seller %d", got)
	}
}

func TestOfferToAnUnknownBuyerIsRejectedByTheirColony(t *testing.T) {
	f := newFixture(t)
	_, inactive := f.secondAdmin(t, f.mars, "gone")
	if _, err := f.svc.SetUserActive(f.admin, inactive, false); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"nobody", "gone", "seller"} { // "seller" lives on Earth
		tr, err := f.offerTo(name + "@Mars")
		if err != nil {
			t.Fatal(err)
		}
		offer := f.export(t, f.earth, f.mars)
		for range 2 { // delivering it twice sends one answer
			if _, err := f.importInto(f.mars, offer); err != nil {
				t.Fatal(err)
			}
		}
		answer := f.export(t, f.mars, f.earth)
		if len(answer.Messages) != 1 || answer.Messages[0].Type != "offer_rejected" {
			t.Fatalf("answer %+v", answer.Messages)
		}
		if _, err := f.importInto(f.earth, answer); err != nil {
			t.Fatal(err)
		}
		if got := f.status(t, tr.ID); got != "rejected/rejected" || f.record(t, f.earth, tr.ID).Reason == "" {
			t.Fatalf("%s: status %s", name, got)
		}
	}
}

func TestBadAddresses(t *testing.T) {
	f := newFixture(t)
	for address, status := range map[string]int{
		"buyer": 400, "@Mars": 400, "buyer@": 400, "buyer@Venus": 404, "someone@Earth": 400,
		strings.Repeat("x", 101) + "@Mars": 400,
	} {
		_, err := f.offerTo(address)
		wantStatus(t, err, status, address)
	}
	for what, req := range map[string]service.CreateOfferRequest{
		"no buyer":   {SellerUserID: f.seller, Asset: "ore", Price: 1},
		"two buyers": {SellerUserID: f.seller, BuyerUserID: f.buyer, BuyerAddress: "buyer@Mars", Asset: "ore", Price: 1},
	} {
		_, err := f.svc.CreateOffer(f.admin, req)
		wantStatus(t, err, http.StatusBadRequest, what)
	}
	// A colony elsewhere may have the same name as one we already trust.
	twin := remoteCard('a')
	twin.Name = "MARS"
	if _, err := f.svc.TrustPeer(f.admin, f.earth, service.TrustPeerRequest{Card: &twin, CreditLimit: plenty()}); err != nil {
		t.Fatal(err)
	}
	_, err := f.offerTo("buyer@Mars")
	wantStatus(t, err, http.StatusConflict, "ambiguous colony name")
	if tr, err := f.offerTo("buyer@" + twin.ID); err != nil || tr.BuyerColonyID != twin.ID {
		t.Fatalf("%+v %v", tr, err)
	}
	f.revoke(t, f.earth, f.mars)
	_, err = f.offerTo("buyer@" + f.mars)
	wantStatus(t, err, http.StatusNotFound, "revoked peer")
}

// ---- upgrade from shared trades ----

// sharedTrades returns one trade per old status, with every field that the old
// version would have set by then, and the records they must become.
func sharedTrades(f *fixture) (old map[string]*domain.Trade, want map[string]string) {
	old, want = map[string]*domain.Trade{}, map[string]string{}
	accepted := func(t *domain.Trade) {
		t.AcceptedAt, t.AcceptanceEnvelopeID, t.BuyerSignature = "acc", "env_acc", "sig"
	}
	for _, c := range []struct {
		name, status, want string
		set                func(*domain.Trade)
	}{
		{"new", "offer_pending_export", "offered/-", nil},
		{"delivered", "offer_received", "offered/received", nil},
		{"accepted", "acceptance_pending_export", "offered/accepted", func(t *domain.Trade) { accepted(t); t.CancelEnvelopeID = "env_can" }},
		{"credited", "settlement_pending_export", "credited/accepted", func(t *domain.Trade) { accepted(t); t.SettledAt, t.SettlementEnvelopeID = "set", "env_set" }},
		{"completed", "completed", "credited/settled", func(t *domain.Trade) {
			accepted(t)
			t.SettledAt, t.SettlementEnvelopeID, t.CompletedAt = "set", "env_set", "com"
		}},
		{"refunding", "refund_pending_export", "refund_decided/accepted", func(t *domain.Trade) { accepted(t); t.RefundEnvelopeID = "env_ref" }},
		{"refunded", "refunded", "refund_decided/refunded", func(t *domain.Trade) { accepted(t); t.RefundEnvelopeID, t.RefundedAt = "env_ref", "ref" }},
		{"cancelled", "cancelled", "withdrawn/-", nil},
		{"cancelled-delivered", "cancelled", "withdrawn/withdrawn", nil},
		{"expired", "expired", "expired/-", nil},
		{"expired-delivered", "expired", "expired/expired", nil},
	} {
		id := "trd_" + c.name
		t := &domain.Trade{ID: id, Asset: "ore", Price: 10, SellerUserID: f.seller, BuyerUserID: f.buyer, SellerColonyID: f.earth, BuyerColonyID: f.mars, Status: c.status, OfferEnvelopeID: "env_" + c.name, SellerSignature: "sig", CreatedAt: "2026-01-01T00:00:00Z", ExpiresAt: "2026-01-08T00:00:00Z"}
		if c.set != nil {
			c.set(t)
		}
		old[id], want[id] = t, c.want
	}
	// An offer from a colony on another server: only our side gets a record.
	far := *old["trd_delivered"]
	far.ID, far.SellerColonyID, far.SellerUserID = "trd_far", "col_far_away", "usr_far"
	old[far.ID], want[far.ID] = &far, "-/received"
	return old, want
}

func TestUpgradeSplitsSharedTrades(t *testing.T) {
	f := newFixture(t)
	old, want := sharedTrades(f)
	// The state as the previous version left it: PostgreSQL gets the same rows.
	st, err := storage.StoreRead(f.svc.Store(), func(s *domain.AppState) (*domain.AppState, error) { return domain.CloneJSON(s) })
	if err != nil {
		t.Fatal(err)
	}
	st.Trades, st.Meta.BooksVersion = old, 1
	for _, c := range st.Colonies {
		c.PeerNames, c.PeerDealings = nil, nil
	}
	for _, id := range []string{"env_cancelled-delivered", "env_expired-delivered"} {
		st.Colonies[f.mars].ProcessedEnvelopes[id] = true
	}
	path := t.TempDir() + "/state.json"
	if err := domain.SaveJSONAtomic(path, st); err != nil {
		t.Fatal(err)
	}
	up, err := storage.LoadStateFile(path)
	if err != nil {
		t.Fatal(err)
	}
	status := func(colony, id string) string {
		if r := up.Trade(colony, id); r != nil {
			return r.Status
		}
		return "-"
	}
	for id, w := range want {
		if got := status(f.earth, id) + "/" + status(f.mars, id); got != w {
			t.Errorf("%s: %s, want %s", id, got, w)
		}
	}
	// Neither side may keep what only a message could have told it.
	if r := up.Trade(f.earth, "trd_accepted"); r.AcceptedAt+r.AcceptanceEnvelopeID+r.BuyerSignature+r.CancelEnvelopeID != "" {
		t.Errorf("seller record knows the acceptance: %+v", r)
	}
	if r := up.Trade(f.mars, "trd_credited"); r.SettledAt+r.SettlementEnvelopeID != "" || r.AcceptedAt == "" {
		t.Errorf("buyer record knows the settlement: %+v", r)
	}
	if up.Colonies[f.earth].PeerNames[f.mars] != "Mars" {
		t.Errorf("peer names %v", up.Colonies[f.earth].PeerNames)
	}

	// Two sales were credited, one of them settled.
	if e, m := up.Colonies[f.earth].Dealings(f.mars), up.Colonies[f.mars].Dealings(f.earth); e.Claims != 2 || e.Obligations != 0 || m.Obligations != 1 || m.Claims != 0 {
		t.Errorf("counted %+v and %+v", e, m)
	}

	st.Trades["trd_new"].Status = "unheard_of"
	if err := domain.SaveJSONAtomic(path, st); err != nil {
		t.Fatal(err)
	}
	if _, err := storage.LoadStateFile(path); err == nil {
		t.Error("a trade with an unknown status was dropped or guessed")
	}
	st.Trades["trd_new"].Status = "offer_pending_export"
	if !usingPG() {
		return
	}

	// The SQL migration must produce exactly the same records.
	read := func(name string) string {
		b, err := os.ReadFile("../../internal/storage/migrations/" + name)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	init := read("001_init.sql")
	i := strings.Index(init, "CREATE TABLE trades")
	j := strings.Index(init, "-- NOTE: columns that carry raw")
	stmts := []string{`DROP TABLE trade_records, held_messages`, init[i:j], `UPDATE colonies SET doc = doc - 'peer_names'`}
	for _, q := range stmts {
		if err := f.exec(t, q); err != nil {
			t.Fatal(err)
		}
	}
	for id := range st.Colonies[f.mars].ProcessedEnvelopes {
		if err := f.exec(t, `INSERT INTO processed_envelopes VALUES ($1, $2) ON CONFLICT DO NOTHING`, f.mars, id); err != nil {
			t.Fatal(err)
		}
	}
	insert := func(tr *domain.Trade) {
		if err := f.exec(t, `INSERT INTO trades VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9::jsonb)`, tr.ID, tr.SellerUserID, tr.BuyerUserID, tr.SellerColonyID, tr.BuyerColonyID, tr.Status, tr.CreatedAt, tr.ExpiresAt, string(domain.MustJSON(tr))); err != nil {
			t.Fatal(err)
		}
	}
	for _, tr := range st.Trades {
		insert(tr)
	}
	if _, err := f.svc.Store().DB().ExecContext(context.Background(), read("004_trade_records.sql")); err != nil {
		t.Fatal(err)
	}
	if err := f.exec(t, read("005_count_dealings.sql")); err != nil {
		t.Fatal(err)
	}
	got, err := storage.StoreRead(f.svc.Store(), func(s *domain.AppState) (*domain.AppState, error) { return domain.CloneJSON(s) })
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got.Trades, up.Trades) {
		t.Errorf("SQL and Go upgrades differ:\n%s\n%s", domain.MustJSON(got.Trades), domain.MustJSON(up.Trades))
	}
	for id, c := range up.Colonies {
		if !reflect.DeepEqual(got.Colonies[id].PeerNames, c.PeerNames) {
			t.Errorf("%s peer names: SQL %v, Go %v", c.Name, got.Colonies[id].PeerNames, c.PeerNames)
		}
		if !reflect.DeepEqual(got.Colonies[id].PeerDealings, c.PeerDealings) {
			t.Errorf("%s dealings: SQL %s, Go %s", c.Name, domain.MustJSON(got.Colonies[id].PeerDealings), domain.MustJSON(c.PeerDealings))
		}
	}
}

func TestStateFileIsUpgradedOnlyOnce(t *testing.T) {
	skipOnPG(t, "state-file upgrade")
	f := newFixture(t)
	tr, _ := f.completeTrade(t, 100)
	for range 2 {
		st, err := storage.NewStore(f.statePath)
		if err != nil {
			t.Fatal(err)
		}
		f.svc = service.NewService(st)
		if _, err := f.svc.Mint(f.admin, service.MintRequest{ColonyID: f.mars, UserID: f.buyer, Amount: 1}); err != nil {
			t.Fatal(err)
		}
	}
	if got := f.status(t, tr.ID); got != "credited/settled" {
		t.Fatalf("status %s", got)
	}
	f.exchangeStatements(t)
}

// A file from before local books skips a version: both corrections must apply.
func TestUpgradeFromTheOldestStateFile(t *testing.T) {
	skipOnPG(t, "state-file upgrade")
	f := newFixture(t)
	tr := f.acceptedTrade(t, 40)
	f.deliver(t, f.mars, f.earth)
	settlement := f.export(t, f.earth, f.mars)
	st, err := storage.LoadStateFile(f.statePath)
	if err != nil {
		t.Fatal(err)
	}
	shared := *st.Trade(f.earth, tr.ID)
	shared.ColonyID, shared.Status = "", "settlement_pending_export"
	st.Trades = map[string]*domain.Trade{tr.ID: &shared}
	st.Colonies[f.mars].NetObligations[f.earth] = 40 // written by the seller colony back then
	st.Meta.BooksVersion = 0
	for _, c := range st.Colonies {
		c.PeerDealings = nil
	}
	if err := domain.SaveJSONAtomic(f.statePath, st); err != nil {
		t.Fatal(err)
	}
	store, err := storage.NewStore(f.statePath)
	if err != nil {
		t.Fatal(err)
	}
	f.svc = service.NewService(store)
	f.wantBooks(t, "upgraded", 40, 0)
	if _, err := f.importInto(f.mars, settlement); err != nil {
		t.Fatal(err)
	}
	f.wantBooks(t, "settled after the upgrade", 40, 40)
}

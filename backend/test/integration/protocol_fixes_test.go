package integration

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"interstellar-trade-platform/backend/internal/domain"
	"interstellar-trade-platform/backend/internal/httpapi"
	"interstellar-trade-platform/backend/internal/service"
	"interstellar-trade-platform/backend/internal/storage"
)

func wantStatus(t *testing.T, err error, status int, what string) {
	t.Helper()
	if err == nil {
		t.Fatalf("%s: succeeded, want status %d", what, status)
	}
	if got := appErr(t, err).Status; got != status {
		t.Fatalf("%s: status %d (%v), want %d", what, got, err, status)
	}
}

func (f *fixture) login(t *testing.T, username string) string {
	t.Helper()
	a, err := f.svc.Login(service.LoginRequest{Username: username, Password: "password-" + username})
	if err != nil {
		t.Fatal(err)
	}
	return a.Token
}

func (f *fixture) removeTrust(t *testing.T, colony, peer string) {
	t.Helper()
	if _, err := storage.StoreUpdateScoped(f.svc.Store(), storage.Scope{Colonies: []string{colony}}, func(s *domain.AppState) (struct{}, error) {
		delete(s.Colonies[colony].TrustedColonies, peer)
		return struct{}{}, nil
	}); err != nil {
		t.Fatal(err)
	}
}

func (f *fixture) requireDualControl(t *testing.T, colony string) {
	t.Helper()
	on := true
	if _, err := f.svc.SetPolicy(f.admin, colony, service.PolicyRequest{RequireDualControl: &on}); err != nil {
		t.Fatal(err)
	}
}

// ---- stored bundles ----

// storeExport exports the way the previous version did: the bundle is stored,
// its messages leave the outbox, and there is no receipt.
func (f *fixture) storeExport(t *testing.T, from, to string) domain.Bundle {
	t.Helper()
	b := f.export(t, from, to)
	b.Receipt = nil
	if _, err := storage.StoreUpdate(f.svc.Store(), func(s *domain.AppState) (struct{}, error) {
		s.Bundles[b.ID] = &b
		s.Colonies[from].Outbox = []*domain.Envelope{}
		return struct{}{}, nil
	}); err != nil {
		t.Fatal(err)
	}
	return deepCopy(t, b)
}

func TestLostSettlementBundleCanBeDownloadedAgain(t *testing.T) {
	f := newFixture(t)
	tr := f.acceptedTrade(t, 100)
	if _, err := f.importInto(f.earth, f.export(t, f.mars, f.earth)); err != nil {
		t.Fatal(err)
	}
	lost := f.storeExport(t, f.earth, f.mars) // the settlement; never delivered
	f.export(t, f.earth, f.mars)              // not stored

	list, err := f.svc.ListExportedBundles(f.admin, f.earth)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 2 { // the confirmed offer, the settlement
		t.Fatalf("listed %d bundles, want 2: %+v", len(list), list)
	}
	var found bool
	for _, b := range list {
		found = found || (b.ID == lost.ID && b.ToColonyID == f.mars && b.MessageCount == 1 && b.ExportedAt == lost.ExportedAt)
	}
	if !found {
		t.Fatalf("lost bundle %s not listed: %+v", lost.ID, list)
	}
	again, err := f.svc.GetExportedBundle(f.admin, lost.ID)
	if err != nil {
		t.Fatal(err)
	}
	again = deepCopy(t, again)
	if _, err := f.importInto(f.mars, again); err != nil {
		t.Fatal(err)
	}
	if got := f.status(t, tr.ID); got != "credited/settled" {
		t.Fatalf("status %s", got)
	}
	res, err := f.importInto(f.mars, again) // the "lost" copy turns up after all
	if err != nil || res.ImportedCount != 0 || res.SkippedDuplicates != 1 {
		t.Fatalf("second delivery: %+v %v", res, err)
	}
}

func TestExportedBundlesAreOnlyForTheSourceColonysRelays(t *testing.T) {
	f := newFixture(t)
	f.offer(t, 100)
	b := f.storeExport(t, f.earth, f.mars)
	marsAdmin, _ := f.secondAdmin(t, f.mars, "marsadmin")
	for who, token := range map[string]string{"other colony": marsAdmin, "trader": f.login(t, "seller")} {
		_, err := f.svc.ListExportedBundles(token, f.earth)
		wantStatus(t, err, http.StatusForbidden, who+" list")
		_, err = f.svc.GetExportedBundle(token, b.ID)
		wantStatus(t, err, http.StatusForbidden, who+" get")
	}
	_, err := f.svc.GetExportedBundle(f.admin, "bdl_missing")
	wantStatus(t, err, http.StatusNotFound, "unknown bundle")
}

func TestImportCannotReplaceOrPlantAnExportedBundle(t *testing.T) {
	f := newFixture(t)
	f.offer(t, 100)
	real := f.storeExport(t, f.earth, f.mars)
	for _, id := range []string{real.ID, "bdl_planted"} {
		if _, err := f.importInto(f.mars, domain.Bundle{ID: id, FromColonyID: f.earth, ToColonyID: f.mars}); err != nil {
			t.Fatal(err)
		}
	}
	got, err := f.svc.GetExportedBundle(f.admin, real.ID)
	if err != nil || len(got.Messages) != 1 {
		t.Fatalf("stored export was replaced: %+v %v", got, err)
	}
	_, err = f.svc.GetExportedBundle(f.admin, "bdl_planted")
	wantStatus(t, err, http.StatusNotFound, "planted bundle")
}

// ---- bundle size ----

func TestExportSplitsLargeOutboxIntoImportableBundles(t *testing.T) {
	f := newFixture(t)
	// Real offers are small now, so fill the outbox with bulky signed envelopes.
	const total = 9
	var envs []*domain.Envelope
	for i := 0; i < total; i++ {
		envs = append(envs, f.signedEnvelope(t, f.earth, f.mars, "offer", map[string]string{"pad": strings.Repeat("x", 1_000_000)}))
	}
	if _, err := storage.StoreUpdateScoped(f.svc.Store(), storage.Scope{Colonies: []string{f.earth}}, func(s *domain.AppState) (struct{}, error) {
		s.Colonies[f.earth].Outbox = append(s.Colonies[f.earth].Outbox, envs...)
		return struct{}{}, nil
	}); err != nil {
		t.Fatal(err)
	}
	var got []string
	for remaining := total; remaining > 0; {
		res, err := f.svc.ExportBundle(f.admin, service.ExportBundleRequest{ColonyID: f.earth, ToColonyID: f.mars})
		if err != nil {
			t.Fatal(err)
		}
		if n := len(domain.MustJSON(res.Bundle)); n > service.MaxBundleBytes+4096 {
			t.Fatalf("bundle is %d bytes", n)
		}
		if len(res.Bundle.Messages) == 0 {
			t.Fatal("export made no progress")
		}
		for _, m := range res.Bundle.Messages {
			got = append(got, m.ID)
		}
		if res.Remaining != total-len(got) {
			t.Fatalf("remaining %d after %d messages", res.Remaining, len(got))
		}
		remaining = res.Remaining
	}
	for i, e := range envs {
		if got[i] != e.ID {
			t.Fatalf("message %d out of order", i)
		}
	}
}

func TestOfferAndNameLengthsAreLimited(t *testing.T) {
	f := newFixture(t)
	req := service.CreateOfferRequest{SellerUserID: f.seller, BuyerUserID: f.buyer, Asset: strings.Repeat("é", service.MaxAssetLen), Price: 1}
	if _, err := f.svc.CreateOffer(f.admin, req); err != nil {
		t.Fatalf("asset at the limit refused: %v", err)
	}
	req.Asset += "x"
	_, err := f.svc.CreateOffer(f.admin, req)
	wantStatus(t, err, http.StatusBadRequest, "oversized asset")
	_, err = f.svc.CreateUser(f.admin, service.CreateUserRequest{Username: "long", Password: "password-long", ColonyID: f.earth, DisplayName: strings.Repeat("x", 101)})
	wantStatus(t, err, http.StatusBadRequest, "oversized display name")
}

func TestBundleEndpoints(t *testing.T) {
	f := newFixture(t)
	f.offer(t, 100)
	h := httpapi.NewAPI(f.svc, nil, "").Handler()
	call := func(method, path, body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		r.Header.Set("Authorization", "Bearer "+f.admin)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != http.StatusOK {
			t.Fatalf("%s %s: %d %s", method, path, w.Code, w.Body)
		}
		return w
	}
	exp := call("POST", "/api/v1/relay/export", `{"colony_id":"`+f.earth+`","to_colony_id":"`+f.mars+`"}`)
	if got := exp.Header().Get("X-Outbox-Remaining"); got != "0" {
		t.Fatalf("X-Outbox-Remaining %q", got)
	}
	id := f.storeExport(t, f.earth, f.mars).ID
	if got := f.mustOnlyBundle(t); got != id {
		t.Fatalf("listed %s, want %s", got, id)
	}
	if w := call("GET", "/api/v1/relay/bundles?colony_id="+f.earth, ""); !strings.Contains(w.Body.String(), id) {
		t.Fatalf("list: %s", w.Body)
	}
	again := call("GET", "/api/v1/relay/bundles/"+id, "")
	call("POST", "/api/v1/relay/import", `{"colony_id":"`+f.mars+`","bundle":`+again.Body.String()+`}`)
}

func (f *fixture) mustOnlyBundle(t *testing.T) string {
	t.Helper()
	list, err := f.svc.ListExportedBundles(f.admin, f.earth)
	if err != nil || len(list) != 1 {
		t.Fatalf("want one bundle: %+v %v", list, err)
	}
	return list[0].ID
}

// ---- mutual trust ----

// Each colony checks only its own trust list, and no money may be stranded.
func TestOfferNeedsSellerColonysTrust(t *testing.T) {
	f := newFixture(t)
	f.removeTrust(t, f.earth, f.mars)
	_, err := f.svc.CreateOffer(f.admin, service.CreateOfferRequest{SellerUserID: f.seller, BuyerUserID: f.buyer, Asset: "ore", Price: 100})
	wantStatus(t, err, http.StatusConflict, "offer")
}

func TestOfferToAColonyThatDoesNotTrustUsIsRefusedThere(t *testing.T) {
	f := newFixture(t)
	f.removeTrust(t, f.mars, f.earth)
	tr := f.offer(t, 100) // Earth cannot know
	_, err := f.importInto(f.mars, f.export(t, f.earth, f.mars))
	wantStatus(t, err, http.StatusForbidden, "import")
	if got := f.status(t, tr.ID); got != "offered/-" {
		t.Fatalf("status %s", got)
	}
}

func TestAcceptNeedsBuyerColonysTrustAndDoesNotDebit(t *testing.T) {
	f := newFixture(t)
	tr := f.offer(t, 100)
	if _, err := f.importInto(f.mars, f.export(t, f.earth, f.mars)); err != nil {
		t.Fatal(err)
	}
	f.revoke(t, f.mars, f.earth)
	_, err := f.svc.AcceptTrade(f.admin, tr.ID, nil)
	wantStatus(t, err, http.StatusConflict, "accept")
	if got := f.balance(t, f.mars, f.buyer); got != 1000 {
		t.Fatalf("buyer debited: %d", got)
	}
	if got := f.status(t, tr.ID); got != "offered/received" {
		t.Fatalf("status %s", got)
	}
}

func TestAcceptingAfterTheSellerColonyRevokedIsRefunded(t *testing.T) {
	f := newFixture(t)
	tr := f.offer(t, 100)
	if _, err := f.importInto(f.mars, f.export(t, f.earth, f.mars)); err != nil {
		t.Fatal(err)
	}
	f.revoke(t, f.earth, f.mars)
	if _, err := f.svc.AcceptTrade(f.admin, tr.ID, nil); err != nil { // Mars cannot know
		t.Fatal(err)
	}
	for _, r := range [][2]string{{f.mars, f.earth}, {f.earth, f.mars}} {
		if _, err := f.importInto(r[1], f.export(t, r[0], r[1])); err != nil {
			t.Fatal(err)
		}
	}
	if got := f.balance(t, f.mars, f.buyer); got != 1000 || f.status(t, tr.ID) != "refund_decided/refunded" {
		t.Fatalf("balance %d, status %s", got, f.status(t, tr.ID))
	}
}

// ---- dual control ----

func TestColonyAdminCannotGainSecondIdentityUnderDualControl(t *testing.T) {
	f := newFixture(t)
	evil, _ := f.secondAdmin(t, f.mars, "evil")
	_, other := f.secondAdmin(t, f.mars, "other")
	_, dormant := f.secondAdmin(t, f.mars, "dormant")
	if _, err := f.svc.SetUserActive(f.admin, dormant, false); err != nil {
		t.Fatal(err)
	}
	f.requireDualControl(t, f.mars)

	attempts := map[string]func(token string) error{
		"create": func(tok string) error {
			_, err := f.svc.CreateUser(tok, service.CreateUserRequest{Username: "puppet", Password: "password-puppet", ColonyID: f.mars, Roles: []string{"colony_admin"}})
			return err
		},
		"promote": func(tok string) error {
			_, err := f.svc.SetUserRoles(tok, f.buyer, service.SetRolesRequest{Roles: []string{"trader", "colony_admin"}})
			return err
		},
		"reset password": func(tok string) error { _, err := f.svc.IssueResetToken(tok, other); return err },
		"reset MFA":      func(tok string) error { _, err := f.svc.ResetMFA(tok, other); return err },
		"reactivate":     func(tok string) error { _, err := f.svc.SetUserActive(tok, dormant, true); return err },
	}
	for name, try := range attempts {
		wantStatus(t, try(evil), http.StatusForbidden, name)
		if err := try(f.admin); err != nil {
			t.Errorf("super_admin %s: %v", name, err)
		}
	}
	// Ordinary user administration still works for the colony admin.
	if _, err := f.svc.CreateUser(evil, service.CreateUserRequest{Username: "t2", Password: "password-t2", ColonyID: f.mars, Roles: []string{"trader"}}); err != nil {
		t.Error(err)
	}
}

func TestForceRefundWithoutDualControlNeedsSuperAdmin(t *testing.T) {
	f := newFixture(t)
	a, _ := f.secondAdmin(t, f.mars, "admina")
	b, _ := f.secondAdmin(t, f.mars, "adminb")
	tr := f.acceptedTrade(t, 100)
	pa, err := f.svc.ProposeForceRefund(a, tr.ID)
	if err != nil {
		t.Fatal(err)
	}
	_, err = f.svc.DecideApproval(b, pa.ID, true)
	wantStatus(t, err, http.StatusForbidden, "two colony admins without dual control")
	if got := f.balance(t, f.mars, f.buyer); got != 900 {
		t.Fatalf("buyer balance %d", got)
	}
	// With dual control on, colony admins are vetted by a super_admin.
	f.requireDualControl(t, f.mars)
	if _, err := f.svc.DecideApproval(b, pa.ID, true); err != nil {
		t.Fatal(err)
	}
}

func TestColonyAdminMayApproveSuperAdminForceRefund(t *testing.T) {
	f := newFixture(t)
	a, _ := f.secondAdmin(t, f.mars, "admina")
	tr := f.acceptedTrade(t, 100)
	pa, err := f.svc.ProposeForceRefund(f.admin, tr.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.DecideApproval(a, pa.ID, true); err != nil {
		t.Fatal(err)
	}
}

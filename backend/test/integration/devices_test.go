package integration

import (
	"crypto/ed25519"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"interstellar-trade-platform/backend/internal/domain"
	"interstellar-trade-platform/backend/internal/httpapi"
	"interstellar-trade-platform/backend/internal/service"
)

func deviceRequest(d device, userID, username, name string) service.RegisterDeviceRequest {
	return service.RegisterDeviceRequest{Password: "password-" + username, Name: name, Signed: d.text("itp/device/v1\nuser_id=" + userID + "\nname=" + name)}
}

func (f *fixture) register(t *testing.T, token, userID, username string, d device) domain.Device {
	t.Helper()
	v, err := f.svc.RegisterDevice(token, deviceRequest(d, userID, username, "laptop"))
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func (f *fixture) draftOffer(t *testing.T, token string, price int64) string {
	t.Helper()
	d, err := f.svc.DraftOffer(token, f.offerRequest(price))
	if err != nil {
		t.Fatal(err)
	}
	return d.Text
}

func TestTradeSignedOnDevices(t *testing.T) {
	f := newTwoServers(t)
	mars := f.marsServer
	seller, buyer := f.login(t, "seller"), mars.login(t, "buyer")
	sd, bd := newDevice(), newOtherDevice()
	f.register(t, seller, f.seller, "seller", sd)
	mars.register(t, buyer, f.buyer, "buyer", bd)

	text := f.draftOffer(t, seller, 100)
	tr, err := f.svc.CreateOffer(seller, service.CreateOfferRequest{Signed: sd.text(text)})
	if err != nil {
		t.Fatal(err)
	}
	f.deliver(t, f.earth, f.mars)
	got, err := mars.svc.GetTrade(buyer, tr.ID, "")
	if err != nil || got.SignedOffer == nil || got.SignedOffer.Text != text {
		t.Fatalf("the buyer cannot see what the seller signed: %+v %v", got, err)
	}
	draft, err := mars.svc.DraftAcceptance(buyer, tr.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(draft.Text, "\noffer_sha256="+got.SignedOffer.SHA256()+"\n") {
		t.Fatal(draft.Text)
	}
	if _, err := mars.svc.AcceptTrade(buyer, tr.ID, bd.text(draft.Text)); err != nil {
		t.Fatal(err)
	}
	f.deliver(t, f.mars, f.earth)
	f.deliver(t, f.earth, f.mars)
	f.wantOutcome(t, tr.ID, "credited/settled", 100, 900)
	if r := f.record(t, f.earth, tr.ID); r.SignedOffer.PublicKey != sd.publicKey() || r.SignedAcceptance.PublicKey != bd.publicKey() {
		t.Fatalf("%+v %+v", r.SignedOffer, r.SignedAcceptance)
	}

	// A cancel request, for an acceptance that is still in the outbox.
	tr2, err := f.svc.CreateOffer(seller, service.CreateOfferRequest{Signed: sd.text(f.draftOffer(t, seller, 50))})
	if err != nil {
		t.Fatal(err)
	}
	f.deliver(t, f.earth, f.mars)
	draft, _ = mars.svc.DraftAcceptance(buyer, tr2.ID)
	if _, err := mars.svc.AcceptTrade(buyer, tr2.ID, bd.text(draft.Text)); err != nil {
		t.Fatal(err)
	}
	draft, err = mars.svc.DraftCancel(buyer, tr2.ID, "")
	if err != nil {
		t.Fatal(err)
	}
	_, err = mars.svc.CancelTrade(mars.admin, tr2.ID, "", nil)
	wantStatus(t, err, http.StatusForbidden, "administrator cancels for the buyer")
	_, err = mars.svc.CancelTrade(buyer, tr2.ID, "", sd.text(draft.Text))
	wantStatus(t, err, http.StatusForbidden, "cancel with an unknown key")
	if _, err := mars.svc.CancelTrade(buyer, tr2.ID, "", bd.text(draft.Text)); err != nil {
		t.Fatal(err)
	}
	f.deliver(t, f.mars, f.earth)
	f.deliver(t, f.earth, f.mars)
	f.wantOutcome(t, tr2.ID, "refund_decided/refunded", 100, 900)
}

func TestNobodyElseSignsForADeviceUser(t *testing.T) {
	f := newFixture(t)
	tr := f.offer(t, 100)
	f.deliver(t, f.earth, f.mars)
	seller, buyer := f.login(t, "seller"), f.login(t, "buyer")
	d := newDevice()
	dev := f.register(t, seller, f.seller, "seller", d)
	f.register(t, buyer, f.buyer, "buyer", d) // the same key for another user proves nothing about them

	refused := func(what string) {
		t.Helper()
		_, err := f.svc.CreateOffer(f.admin, f.offerRequest(1))
		wantStatus(t, err, http.StatusForbidden, what+": administrator offers")
		_, err = f.svc.AcceptTrade(f.admin, tr.ID, nil)
		wantStatus(t, err, http.StatusForbidden, what+": administrator accepts")
		_, err = f.svc.CreateOffer(seller, f.offerRequest(1))
		if e := appErr(t, err); e.Code != "signature_required" || e.Status != http.StatusConflict {
			t.Fatalf("%s: unsigned offer: %+v", what, e)
		}
	}
	refused("with a device")
	signed := d.text(f.draftOffer(t, seller, 5))
	_, err := f.svc.CreateOffer(f.admin, service.CreateOfferRequest{Signed: signed})
	wantStatus(t, err, http.StatusForbidden, "administrator submits a user's signature")

	if _, err := f.svc.RevokeDevice(seller, dev.ID); err != nil {
		t.Fatal(err)
	}
	refused("after revoking the last device")
	_, err = f.svc.CreateOffer(seller, service.CreateOfferRequest{Signed: signed})
	wantStatus(t, err, http.StatusForbidden, "signed with a revoked key")
	_, err = f.svc.RegisterDevice(seller, deviceRequest(d, f.seller, "seller", "again"))
	wantStatus(t, err, http.StatusConflict, "registering a revoked key again")

	// Withdrawing is signed by the colony, so an administrator still can.
	if _, err := f.svc.CancelTrade(f.admin, tr.ID, f.earth, nil); err != nil {
		t.Fatal(err)
	}
	us, err := f.svc.ListUsers(f.admin)
	if err != nil {
		t.Fatal(err)
	}
	for _, u := range us {
		if u.SignsOnDevice != (u.ID == f.seller || u.ID == f.buyer) {
			t.Errorf("%s: signs_on_device %v", u.Username, u.SignsOnDevice)
		}
	}
}

func newOtherDevice() device {
	seed := newDevice().key.Seed()
	seed[0]++
	return device{ed25519.NewKeyFromSeed(seed)}
}

func TestSignedOfferIsCheckedLikeAnyOther(t *testing.T) {
	advance := useClock(t)
	f := newFixture(t)
	seller, d := f.login(t, "seller"), newDevice()
	f.register(t, seller, f.seller, "seller", d)
	text := f.draftOffer(t, seller, 100)
	var p domain.OfferPayload
	if err := domain.ParseTerms(text, &p); err != nil {
		t.Fatal(err)
	}
	at := func(base string, d time.Duration) string {
		b, _ := time.Parse(time.RFC3339, base)
		return b.Add(d).Format(time.RFC3339)
	}
	for name, edit := range map[string]func(*domain.OfferPayload){
		"zero price":            func(p *domain.OfferPayload) { p.Price = 0 },
		"huge price":            func(p *domain.OfferPayload) { p.Price = domain.MaxAmount + 1 },
		"untrimmed asset":       func(p *domain.OfferPayload) { p.Asset = " ore" },
		"long asset":            func(p *domain.OfferPayload) { p.Asset = strings.Repeat("x", 201) },
		"chosen trade ID":       func(p *domain.OfferPayload) { p.TradeID = "trd_mine" },
		"other seller":          func(p *domain.OfferPayload) { p.SellerUserID = f.buyer },
		"other seller colony":   func(p *domain.OfferPayload) { p.SellerColonyID = f.mars },
		"other buyer colony":    func(p *domain.OfferPayload) { p.BuyerColonyID = f.earth },
		"buyer named twice":     func(p *domain.OfferPayload) { p.BuyerUsername = "buyer" },
		"no buyer":              func(p *domain.OfferPayload) { p.BuyerUserID = "" },
		"uppercase username":    func(p *domain.OfferPayload) { p.BuyerUserID, p.BuyerUsername = "", "Buyer" },
		"colony by name":        func(p *domain.OfferPayload) { p.BuyerUserID, p.BuyerUsername, p.BuyerColonyID = "", "buyer", "Mars" },
		"old":                   func(p *domain.OfferPayload) { p.CreatedAt = at(p.CreatedAt, -11*time.Minute) },
		"in the future":         func(p *domain.OfferPayload) { p.CreatedAt = at(p.CreatedAt, 5*time.Minute) },
		"another time zone":     func(p *domain.OfferPayload) { p.CreatedAt = strings.Replace(p.CreatedAt, "Z", "+00:00", 1) },
		"no expiry":             func(p *domain.OfferPayload) { p.ExpiresAt = "" },
		"expiry = creation":     func(p *domain.OfferPayload) { p.ExpiresAt = p.CreatedAt },
		"expiry far away":       func(p *domain.OfferPayload) { p.ExpiresAt = at(p.ExpiresAt, 9000*time.Hour) },
		"no time to settle":     func(p *domain.OfferPayload) { p.SettleBy = p.ExpiresAt },
		"settles before expiry": func(p *domain.OfferPayload) { p.SettleBy = at(p.ExpiresAt, -time.Hour) },
	} {
		q := p
		edit(&q)
		changed, err := domain.RenderTerms(&q)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := f.svc.CreateOffer(seller, service.CreateOfferRequest{Signed: d.text(changed)}); err == nil || appErr(t, err).Status >= 500 {
			t.Errorf("%s: %v", name, err)
		}
	}
	bad := d.text(text)
	bad.Signature = d.sign(text + " ")
	_, err := f.svc.CreateOffer(seller, service.CreateOfferRequest{Signed: bad})
	wantStatus(t, err, http.StatusBadRequest, "wrong signature")
	bad = d.text(text)
	bad.Signature = bad.Signature[:40] + "\n" + bad.Signature[40:]
	_, err = f.svc.CreateOffer(seller, service.CreateOfferRequest{Signed: bad})
	wantStatus(t, err, http.StatusBadRequest, "signature with a line break")
	_, err = f.svc.CreateOffer(seller, service.CreateOfferRequest{Signed: d.text(text), Price: 1})
	wantStatus(t, err, http.StatusBadRequest, "other values next to the signature")

	if n := len(f.export(t, f.earth, f.mars).Messages); n != 0 {
		t.Fatalf("%d messages after refusals and drafts", n)
	}
	advance(5 * time.Minute)
	if _, err := f.svc.CreateOffer(seller, service.CreateOfferRequest{Signed: d.text(text)}); err != nil {
		t.Fatal(err)
	}
	_, err = f.svc.CreateOffer(seller, service.CreateOfferRequest{Signed: d.text(text)})
	wantStatus(t, err, http.StatusConflict, "submitted twice")
}

func TestSignedAcceptanceIsCheckedLikeAnyOther(t *testing.T) {
	advance := useClock(t)
	f := newFixture(t)
	a, b := f.offer(t, 100), f.offer(t, 100)
	f.deliver(t, f.earth, f.mars)
	buyer, d := f.login(t, "buyer"), newDevice()
	f.register(t, buyer, f.buyer, "buyer", d)
	da, err := f.svc.DraftAcceptance(buyer, a.ID)
	if err != nil {
		t.Fatal(err)
	}
	accept := func(id, text string) error {
		_, err := f.svc.AcceptTrade(buyer, id, d.text(text))
		return err
	}
	wantStatus(t, accept(b.ID, da.Text), http.StatusBadRequest, "signature for another trade")
	wantStatus(t, accept(a.ID, strings.Replace(da.Text, "price=100", "price=1", 1)), http.StatusBadRequest, "another price")
	wantStatus(t, accept(a.ID, f.record(t, f.mars, a.ID).SignedOffer.Text), http.StatusBadRequest, "the offer's text")
	advance(11 * time.Minute)
	wantStatus(t, accept(a.ID, da.Text), http.StatusBadRequest, "stale signature")
	if got := f.balance(t, f.mars, f.buyer); got != 1000 {
		t.Fatalf("balance %d", got)
	}
}

func TestRegisteringADevice(t *testing.T) {
	useClock(t)
	f := newFixture(t)
	seller, d := f.login(t, "seller"), newDevice()
	good := deviceRequest(d, f.seller, "seller", "laptop")
	for name, c := range map[string]struct {
		edit   func(*service.RegisterDeviceRequest)
		status int
	}{
		"wrong password":   {func(r *service.RegisterDeviceRequest) { r.Password = "nope" }, 403},
		"no signature":     {func(r *service.RegisterDeviceRequest) { r.Signed = nil }, 400},
		"for another user": {func(r *service.RegisterDeviceRequest) { *r = deviceRequest(d, f.buyer, "seller", "laptop") }, 400},
		"another name":     {func(r *service.RegisterDeviceRequest) { r.Name = "phone" }, 400},
		"no name":          {func(r *service.RegisterDeviceRequest) { *r = deviceRequest(d, f.seller, "seller", "") }, 400},
		"key not its own": {func(r *service.RegisterDeviceRequest) {
			s := *r.Signed
			s.PublicKey = newOtherDevice().publicKey()
			r.Signed = &s
		}, 400},
	} {
		req := good
		c.edit(&req)
		_, err := f.svc.RegisterDevice(seller, req)
		wantStatus(t, err, c.status, name)
	}
	if _, err := f.svc.CreateOffer(seller, f.offerRequest(1)); err != nil {
		t.Fatalf("a failed registration stopped the server from signing: %v", err)
	}

	// With MFA, a one-time code is needed too, and works once.
	e, err := f.svc.EnrollMFA(seller)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.ConfirmMFA(seller, service.MFAConfirmRequest{Code: totpNow(t, e.Secret)}); err != nil {
		t.Fatal(err)
	}
	_, err = f.svc.RegisterDevice(seller, good)
	wantStatus(t, err, http.StatusForbidden, "no code")
	used := good
	used.TOTPCode = totpNow(t, e.Secret)
	_, err = f.svc.RegisterDevice(seller, used)
	wantStatus(t, err, http.StatusForbidden, "used code")

	// Guessing the password here locks the account like at sign-in.
	for range domain.MaxFailedLogins {
		req := good
		req.Password = "guess"
		_, err = f.svc.RegisterDevice(seller, req)
		wantStatus(t, err, http.StatusForbidden, "guess")
	}
	_, err = f.svc.RegisterDevice(seller, good)
	wantStatus(t, err, http.StatusForbidden, "locked")
	if !strings.Contains(err.Error(), "later") {
		t.Fatal(err)
	}
}

func TestDeviceLimitAndHistory(t *testing.T) {
	f := newFixture(t)
	seller := f.login(t, "seller")
	seed := newDevice().key.Seed()
	next := func() (domain.Device, error) {
		seed[1]++
		return f.svc.RegisterDevice(seller, deviceRequest(device{ed25519.NewKeyFromSeed(seed)}, f.seller, "seller", "d"))
	}
	var ids []string
	for i := range 55 {
		d, err := next()
		if i >= 10 && err != nil { // full: revoke one and try again
			wantStatus(t, err, http.StatusConflict, "eleventh device")
			if _, err := f.svc.RevokeDevice(seller, ids[0]); err != nil {
				t.Fatal(err)
			}
			ids = ids[1:]
			d, err = next()
		}
		if err != nil {
			t.Fatal(i, err)
		}
		ids = append(ids, d.ID)
	}
	ds, err := f.svc.ListDevices(seller)
	if err != nil || len(ds) != 50 {
		t.Fatalf("%d devices %v", len(ds), err)
	}
	active := 0
	for _, d := range ds {
		if d.RevokedAt == "" {
			active++
		}
	}
	if active != 10 {
		t.Fatalf("%d active", active)
	}
	_, err = f.svc.RevokeDevice(f.login(t, "buyer"), ids[0])
	wantStatus(t, err, http.StatusNotFound, "revoking someone else's device")
}

// http returns a function that sends a request to the API and reads the answer.
func (f *fixture) http(t *testing.T) func(token, method, path string, body any, status int, out any) {
	h := httpapi.NewAPI(f.svc, nil, "").Handler()
	return func(token, method, path string, body any, status int, out any) {
		t.Helper()
		rd := strings.NewReader("")
		if body != nil {
			rd = strings.NewReader(string(domain.MustJSON(body)))
		}
		r := httptest.NewRequest(method, path, rd)
		r.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != status {
			t.Fatalf("%s %s: %d %s", method, path, w.Code, w.Body)
		}
		if out != nil {
			if err := json.Unmarshal(w.Body.Bytes(), out); err != nil {
				t.Fatal(err)
			}
		}
	}
}

func TestDeviceEndpoints(t *testing.T) {
	f := newFixture(t)
	call := f.http(t)
	seller, buyer, d := f.login(t, "seller"), f.login(t, "buyer"), newDevice()
	var dev domain.Device
	call(seller, "POST", "/api/v1/auth/devices", deviceRequest(d, f.seller, "seller", "laptop"), 201, &dev)
	var me domain.UserView
	call(seller, "GET", "/api/v1/auth/me", nil, 200, &me)
	if !me.SignsOnDevice {
		t.Fatal("signs_on_device is not set")
	}
	var text service.DraftText
	call(seller, "POST", "/api/v1/trades/offers/draft", f.offerRequest(100), 200, &text)
	var tr domain.TradeView
	call(seller, "POST", "/api/v1/trades/offers", service.CreateOfferRequest{Signed: d.text(text.Text)}, 201, &tr)
	f.deliver(t, f.earth, f.mars)
	call(buyer, "POST", "/api/v1/trades/"+tr.ID+"/accept/draft", nil, 200, &text)
	call(buyer, "POST", "/api/v1/trades/"+tr.ID+"/accept", nil, 200, nil) // no device: the server signs
	call(buyer, "POST", "/api/v1/trades/"+tr.ID+"/cancel/draft", nil, 200, &text)
	call(buyer, "POST", "/api/v1/trades/"+tr.ID+"/cancel", map[string]any{"unknown": 1}, 400, nil)
	call(seller, "POST", "/api/v1/auth/devices/"+dev.ID+"/revoke", nil, 200, &dev)
	var ds []domain.Device
	call(seller, "GET", "/api/v1/auth/devices", nil, 200, &ds)
	if len(ds) != 1 || ds[0].RevokedAt == "" {
		t.Fatalf("%+v", ds)
	}
}

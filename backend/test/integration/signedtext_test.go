package integration

import (
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"interstellar-trade-platform/backend/internal/domain"
	"interstellar-trade-platform/backend/internal/storage"
)

// device is a signing key outside the server. A colony may vouch for any key.
type device struct{ key ed25519.PrivateKey }

func newDevice() device {
	return device{ed25519.NewKeyFromSeed([]byte(strings.Repeat("d", ed25519.SeedSize)))}
}
func (d device) publicKey() string {
	return base64.StdEncoding.EncodeToString(d.key.Public().(ed25519.PublicKey))
}
func (d device) sign(message string) string {
	return base64.StdEncoding.EncodeToString(ed25519.Sign(d.key, []byte(message)))
}
func (d device) text(text string) *domain.SignedText {
	return &domain.SignedText{Text: text, Signature: d.sign(text), PublicKey: d.publicKey()}
}

func payloadOf[T any](t *testing.T, env *domain.Envelope) T {
	t.Helper()
	var p T
	if err := json.Unmarshal(env.Payload, &p); err != nil {
		t.Fatal(err)
	}
	return p
}

// The format is a contract with signers in other languages: do not change it,
// add a new version.
func TestSignedTextFormat(t *testing.T) {
	offer := domain.OfferPayload{TradeID: "trd_1", Asset: `Fe <ore> & "Ü"=1`, Price: 100, SellerUserID: "usr_s", SellerColonyID: "col_e", BuyerUsername: "bob", BuyerColonyID: "col_m", CreatedAt: "2026-01-01T00:00:00Z", ExpiresAt: "2026-01-08T00:00:00Z", SettleBy: "2026-02-07T00:00:00Z"}
	goods := offer
	goods.Asset, goods.Goods = "", &domain.Goods{Asset: domain.Asset{OriginColonyID: "col_e", Code: "ORE", Name: "Iron ore", Unit: "kg"}, Quantity: 500}
	for want, terms := range map[string]domain.SignedTerms{
		"itp/offer/v3\ntrade_id=trd_1\nasset_origin=col_e\nasset_code=ORE\nasset_name=Iron ore\nasset_unit=kg\nquantity=500\nprice=100\nseller_user_id=usr_s\nseller_colony_id=col_e\nbuyer_user_id=\nbuyer_username=bob\nbuyer_colony_id=col_m\ncreated_at=2026-01-01T00:00:00Z\nexpires_at=2026-01-08T00:00:00Z\nsettle_by=2026-02-07T00:00:00Z": &goods,
		"itp/offer/v2\ntrade_id=trd_1\nasset=Fe <ore> & \"Ü\"=1\nprice=100\nseller_user_id=usr_s\nseller_colony_id=col_e\nbuyer_user_id=\nbuyer_username=bob\nbuyer_colony_id=col_m\ncreated_at=2026-01-01T00:00:00Z\nexpires_at=2026-01-08T00:00:00Z\nsettle_by=2026-02-07T00:00:00Z":                                                             &offer,
		"itp/acceptance/v2\ntrade_id=trd_1\noffer_sha256=ab\nprice=100\nseller_colony_id=col_e\nbuyer_user_id=usr_b\nbuyer_colony_id=col_m\naccepted_at=2026-01-02T00:00:00Z":                                                                                                                                                                      &domain.AcceptancePayload{TradeID: "trd_1", OfferSHA256: "ab", DebitAmount: 100, SellerColonyID: "col_e", BuyerUserID: "usr_b", BuyerColonyID: "col_m", AcceptedAt: "2026-01-02T00:00:00Z"},
		"itp/cancel/v2\ntrade_id=trd_1\nseller_colony_id=col_e\nbuyer_user_id=usr_b\nbuyer_colony_id=col_m\nrequested_at=2026-01-03T00:00:00Z":                                                                                                                                                                                                     &domain.CancelPayload{TradeID: "trd_1", SellerColonyID: "col_e", BuyerUserID: "usr_b", BuyerColonyID: "col_m", RequestedAt: "2026-01-03T00:00:00Z"},
	} {
		if got, err := domain.RenderTerms(terms); err != nil || got != want {
			t.Errorf("got %q (%v)\nwant %q", got, err, want)
		}
	}
	text, _ := domain.RenderTerms(&offer)
	var back domain.OfferPayload
	if err := domain.ParseTerms(text, &back); err != nil || back != offer {
		t.Fatalf("%+v %v", back, err)
	}
	goodsText, _ := domain.RenderTerms(&goods)
	if err := domain.ParseTerms(goodsText, &back); err != nil || back.Asset != "" || !domain.SameGoods(back.Goods, goods.Goods) {
		t.Fatalf("%+v %v", back, err)
	}
	if err := domain.ParseTerms(text, &back); err != nil || back.Goods != nil { // nothing is left over
		t.Fatalf("%+v %v", back, err)
	}
	for name, bad := range map[string]string{
		"v3 as v2":           strings.Replace(goodsText, "/v3", "/v2", 1),
		"empty":              "",
		"another purpose":    strings.Replace(text, "itp/offer/v2", "itp/cancel/v2", 1),
		"another version":    strings.Replace(text, "/v2", "/v3", 1),
		"missing line":       strings.Replace(text, "\nbuyer_user_id=", "", 1),
		"extra line":         text + "\nprice=1",
		"trailing newline":   text + "\n",
		"swapped lines":      strings.Replace(text, "buyer_user_id=\nbuyer_username=bob", "buyer_username=bob\nbuyer_user_id=", 1),
		"number with sign":   strings.Replace(text, "price=100", "price=+100", 1),
		"number with zeros":  strings.Replace(text, "price=100", "price=0100", 1),
		"number with spaces": strings.Replace(text, "price=100", "price= 100", 1),
		"huge number":        strings.Replace(text, "price=100", "price=99999999999999999999", 1),
		"Windows newlines":   strings.ReplaceAll(text, "\n", "\r\n"),
		"invalid UTF-8":      strings.Replace(text, "Ü", "\xff", 1),
		"too long":           strings.Replace(text, "Fe", strings.Repeat("x", 9000), 1),
	} {
		if err := domain.ParseTerms(bad, &domain.OfferPayload{}); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	offer.Asset = "ore\nprice=1"
	if _, err := domain.RenderTerms(&offer); err == nil {
		t.Error("a line break in a value was signed")
	}
}

func TestAssetsMustFitOnOneLine(t *testing.T) {
	f := newFixture(t)
	for _, asset := range []string{"ore\nprice=1", "ore\rx", "ore\x00", "ore\xff"} {
		req := f.offerRequest(1)
		req.Asset = asset
		_, err := f.svc.CreateOffer(f.admin, req)
		wantStatus(t, err, http.StatusBadRequest, asset)
	}
}

func TestBothColoniesKeepWhatTheUsersSigned(t *testing.T) {
	f := newTwoServers(t)
	tr, _ := f.completeTrade(t, 100)
	s, b := f.record(t, f.earth, tr.ID), f.record(t, f.mars, tr.ID)
	if s.SignedOffer == nil || s.SignedAcceptance == nil || *s.SignedOffer != *b.SignedOffer || *s.SignedAcceptance != *b.SignedAcceptance {
		t.Fatalf("seller %+v %+v\nbuyer %+v %+v", s.SignedOffer, s.SignedAcceptance, b.SignedOffer, b.SignedAcceptance)
	}
	for _, x := range []*domain.SignedText{s.SignedOffer, s.SignedAcceptance} {
		if err := x.Verify(); err != nil {
			t.Error(err)
		}
	}
	if !strings.Contains(s.SignedAcceptance.Text, "\noffer_sha256="+s.SignedOffer.SHA256()+"\n") {
		t.Errorf("the acceptance does not name the offer:\n%s", s.SignedAcceptance.Text)
	}
}

// None of these is applied. They are held, so that one of them cannot block the
// messages behind it.
func TestTamperedSignedTextsAreNotApplied(t *testing.T) {
	f := newFixture(t)
	tr := f.offer(t, 100)
	good := payloadOf[domain.OfferPayload](t, f.export(t, f.earth, f.mars).Messages[0])
	text, d := good.Signed.Text, newDevice()
	resigned := func(old, new string) *domain.SignedText { return d.text(strings.Replace(text, old, new, 1)) }
	for name, signed := range map[string]*domain.SignedText{
		"changed price":      {Text: strings.Replace(text, "price=100", "price=1", 1), Signature: good.Signed.Signature, PublicKey: good.Signed.PublicKey},
		"another key":        {Text: text, Signature: good.Signed.Signature, PublicKey: d.publicKey()},
		"no signature":       {Text: text, PublicKey: good.Signed.PublicKey},
		"no key":             {Text: text, Signature: good.Signed.Signature},
		"short key":          {Text: text, Signature: good.Signed.Signature, PublicKey: "AAAA"},
		"another trade":      resigned(tr.ID, "trd_other"),
		"no user":            resigned("seller_user_id="+f.seller, "seller_user_id="),
		"user of our colony": resigned("seller_user_id="+f.seller, "seller_user_id="+f.buyer),
		"negative price":     resigned("price=100", "price=-100"),
		"extra term":         d.text(text + "\ndiscount=5"),
	} {
		p := good
		p.Signed = signed
		res, err := f.importInto(f.mars, bundleOf(f.earth, f.mars, f.signedEnvelope(t, f.earth, f.mars, "offer", p)))
		if err != nil || res.Held != 1 || res.ImportedCount != 0 || f.status(t, tr.ID) != "offered/-" {
			t.Errorf("%s: %+v %v, status %s", name, res, err, f.status(t, tr.ID))
		}
	}
	// Values next to the text do not count.
	p := good
	p.Price, p.Asset, p.ExpiresAt = 1, "gold", "2000-01-01T00:00:00Z"
	if _, err := f.importInto(f.mars, bundleOf(f.earth, f.mars, f.signedEnvelope(t, f.earth, f.mars, "offer", p))); err != nil {
		t.Fatal(err)
	}
	if r := f.record(t, f.mars, tr.ID); r.Price != 100 || r.Asset != tr.Asset || r.ExpiresAt != tr.ExpiresAt {
		t.Fatalf("unsigned values were used: %+v", r)
	}
}

func TestAcceptanceMustNameTheOfferedTerms(t *testing.T) {
	f := newFixture(t)
	tr := f.acceptedTrade(t, 100)
	good := payloadOf[domain.AcceptancePayload](t, f.export(t, f.mars, f.earth).Messages[0])
	d, sum := newDevice(), f.record(t, f.earth, tr.ID).SignedOffer.SHA256()
	for name, change := range map[string][2]string{
		"other terms":    {sum, strings.Repeat("0", 64)},
		"no terms":       {sum, ""},
		"another colony": {"seller_colony_id=" + f.earth, "seller_colony_id=" + f.mars},
		"another price":  {"price=100", "price=1"},
	} {
		p := good
		p.Signed = d.text(strings.Replace(good.Signed.Text, change[0], change[1], 1))
		res, err := f.importInto(f.earth, bundleOf(f.mars, f.earth, f.signedEnvelope(t, f.mars, f.earth, "acceptance", p)))
		if err != nil || res.Held != 1 || f.balance(t, f.earth, f.seller) != 0 {
			t.Errorf("%s: %+v %v", name, res, err)
		}
	}
	// A signature for one purpose is worthless for another.
	p := good
	p.Signed = f.record(t, f.earth, tr.ID).SignedOffer
	if res, err := f.importInto(f.earth, bundleOf(f.mars, f.earth, f.signedEnvelope(t, f.mars, f.earth, "acceptance", p))); err != nil || res.Held != 1 {
		t.Errorf("offer used as acceptance: %+v %v", res, err)
	}
	f.deliver(t, f.mars, f.earth) // the real one still counts
	if got := f.balance(t, f.earth, f.seller); got != 100 {
		t.Fatalf("seller has %d", got)
	}
}

// ---- messages from before signed texts ----

// oldFormat rewrites a message the way the previous version wrote it: values in
// the payload, the signature over their JSON. Before that, there was no key.
func (f *fixture) oldFormat(t *testing.T, env *domain.Envelope, withKey bool, edit func(map[string]any)) domain.Bundle {
	t.Helper()
	d := newDevice()
	var payload any
	key := ""
	if withKey {
		key = d.publicKey()
	}
	sign := func(v any) string { return d.sign(string(domain.MustJSON(v))) }
	switch env.Type {
	case "offer":
		p := payloadOf[domain.OfferPayload](t, env)
		if err := domain.ParseTerms(p.Signed.Text, &p); err != nil {
			t.Fatal(err)
		}
		p.Signed, p.SellerPublicKey = nil, key
		p.SellerSignature = sign(domain.OfferUserSignable{TradeID: p.TradeID, Asset: p.Asset, Price: p.Price, SellerUserID: p.SellerUserID, SellerColonyID: p.SellerColonyID, BuyerUserID: p.BuyerUserID, BuyerColonyID: p.BuyerColonyID, CreatedAt: p.CreatedAt, ExpiresAt: p.ExpiresAt, SettleBy: p.SettleBy, BuyerUsername: p.BuyerUsername})
		payload = p
	case "acceptance":
		p := payloadOf[domain.AcceptancePayload](t, env)
		if err := domain.ParseTerms(p.Signed.Text, &p); err != nil {
			t.Fatal(err)
		}
		p.Signed, p.OfferSHA256, p.SellerColonyID, p.BuyerPublicKey = nil, "", "", key
		p.BuyerSignature = sign(domain.AcceptanceUserSignable{TradeID: p.TradeID, BuyerUserID: p.BuyerUserID, BuyerColonyID: p.BuyerColonyID, DebitAmount: p.DebitAmount, AcceptedAt: p.AcceptedAt})
		payload = p
	case "cancel_request":
		p := payloadOf[domain.CancelPayload](t, env)
		if err := domain.ParseTerms(p.Signed.Text, &p); err != nil {
			t.Fatal(err)
		}
		p.Signed, p.SellerColonyID, p.BuyerPublicKey = nil, "", key
		p.BuyerSignature = sign(domain.CancelUserSignable{TradeID: p.TradeID, BuyerUserID: p.BuyerUserID, BuyerColonyID: p.BuyerColonyID, RequestedAt: p.RequestedAt})
		payload = p
	default:
		t.Fatalf("unexpected %s", env.Type)
	}
	var m map[string]any
	if err := json.Unmarshal(domain.MustJSON(payload), &m); err != nil {
		t.Fatal(err)
	}
	if edit != nil {
		edit(m)
	}
	return bundleOf(env.FromColonyID, env.ToColonyID, f.signedEnvelope(t, env.FromColonyID, env.ToColonyID, env.Type, m))
}

// Old messages may still be on their way during an upgrade, or be waiting in an
// outbox. A buyer may already have been debited for one.
func TestOldMessagesStillWork(t *testing.T) {
	for name, withKey := range map[string]bool{"signed": true, "from before keys": false} {
		t.Run(name, func(t *testing.T) {
			f := newTwoServers(t)
			send := func(from, to string) {
				t.Helper()
				msgs := f.export(t, from, to).Messages
				if res, err := f.importInto(to, f.oldFormat(t, msgs[len(msgs)-1], withKey, nil)); err != nil || res.ImportedCount != 1 {
					t.Fatalf("%+v %v", res, err)
				}
			}
			paid := f.offer(t, 100)
			send(f.earth, f.mars)
			f.accept(t, paid.ID)
			send(f.mars, f.earth)
			cancelled := f.offer(t, 50)
			send(f.earth, f.mars)
			f.accept(t, cancelled.ID)
			f.requestCancel(t, cancelled.ID)
			send(f.mars, f.earth)
			f.deliver(t, f.earth, f.mars)
			if a, b := f.status(t, paid.ID), f.status(t, cancelled.ID); a != "credited/settled" || b != "refund_decided/refunded" {
				t.Fatalf("status %s and %s", a, b)
			}
		})
	}
}

// An offer made before the upgrade has no signed text; its acceptance does.
func TestOldOfferIsAcceptedAfterTheUpgrade(t *testing.T) {
	f := newFixture(t)
	tr := f.offer(t, 100)
	if _, err := f.importInto(f.mars, f.oldFormat(t, f.export(t, f.earth, f.mars).Messages[0], true, nil)); err != nil {
		t.Fatal(err)
	}
	f.editRecord(t, f.earth, tr.ID, func(r *domain.Trade) { r.SignedOffer = nil })
	f.accept(t, tr.ID)
	f.deliver(t, f.mars, f.earth)
	f.deliver(t, f.earth, f.mars)
	if got := f.status(t, tr.ID); got != "credited/settled" {
		t.Fatalf("status %s", got)
	}
}

func TestBadOldMessagesAreNotApplied(t *testing.T) {
	f := newFixture(t)
	tr := f.offer(t, 100)
	env := f.export(t, f.earth, f.mars).Messages[0]
	for name, edit := range map[string]func(map[string]any){
		"changed price":      func(m map[string]any) { m["price"] = 1 },
		"another key":        func(m map[string]any) { m["seller_public_key"] = remoteCard('x').PublicKey },
		"wrong length":       func(m map[string]any) { m["seller_public_key"] = "AAAA" },
		"no user":            func(m map[string]any) { m["seller_user_id"] = "" },
		"user of our colony": func(m map[string]any) { m["seller_user_id"] = f.buyer },
	} {
		res, err := f.importInto(f.mars, f.oldFormat(t, env, true, edit))
		if err != nil || res.Held != 1 || res.ImportedCount != 0 || f.status(t, tr.ID) != "offered/-" {
			t.Errorf("%s: %+v %v, status %s", name, res, err, f.status(t, tr.ID))
		}
	}
}

// Retrying must look up the same users as the import would have.
func TestHeldOfferToAUsernameCanBeRetried(t *testing.T) {
	f := newFixture(t)
	tr, err := f.offerTo("buyer@Mars")
	if err != nil {
		t.Fatal(err)
	}
	env := f.export(t, f.earth, f.mars).Messages[0]
	if _, err := storage.StoreUpdate(f.svc.Store(), func(s *domain.AppState) (struct{}, error) {
		s.Colonies[f.mars].Held = append(s.Colonies[f.mars].Held, &domain.HeldMessage{Envelope: env, TradeID: tr.ID, Reason: "held by an older version"})
		return struct{}{}, nil
	}); err != nil {
		t.Fatal(err)
	}
	if r, err := f.svc.ResolveHeld(f.admin, f.mars, env.ID, false); err != nil || !r.Resolved {
		t.Fatalf("%+v %v", r, err)
	}
	if r := f.record(t, f.mars, tr.ID); r.Status != domain.StatusReceived || r.BuyerUserID != f.buyer {
		t.Fatalf("%+v", r)
	}
}

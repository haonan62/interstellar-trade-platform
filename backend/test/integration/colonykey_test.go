package integration

import (
	"net/http"
	"strings"
	"testing"

	"interstellar-trade-platform/backend/internal/domain"
	"interstellar-trade-platform/backend/internal/service"
)

func (f *fixture) view(t *testing.T, colony string) domain.ColonyView {
	t.Helper()
	cs, err := f.svc.ListColonies(f.admin)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range cs {
		if c.ID == colony {
			return c
		}
	}
	t.Fatal("colony not listed")
	return domain.ColonyView{}
}

func (f *fixture) replaceKey(t *testing.T, colony string, compromised bool) domain.ColonyView {
	t.Helper()
	srv := f.at(colony)
	v, err := srv.svc.ReplaceColonyKey(srv.admin, colony, service.ReplaceKeyRequest{Compromised: compromised})
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func (f *fixture) confirmKey(t *testing.T, colony, peer string) {
	t.Helper()
	srv := f.at(colony)
	want := f.at(peer).card(t, peer).Fingerprint
	if _, err := srv.svc.ConfirmPeerKey(srv.admin, colony, service.ConfirmPeerKeyRequest{PeerColonyID: peer, Fingerprint: want}); err != nil {
		t.Fatal(err)
	}
}

// signsWith reports which key a colony uses for its next bundle to a peer.
func (f *fixture) signsWith(t *testing.T, from, to string) string {
	t.Helper()
	env := f.signedEnvelope(t, from, to, "x", nil)
	signable := domain.EnvelopeSignable{ID: env.ID, Type: env.Type, FromColonyID: from, ToColonyID: to, Payload: env.Payload, CreatedAt: env.CreatedAt}
	key := ""
	f.at(from).read(t, func(s *domain.AppState) {
		c := s.Colonies[from]
		for _, k := range append([]domain.FormerKey{{PublicKey: c.PublicKey}}, c.FormerKeys...) {
			if domain.VerifyWithPublicKey(k.PublicKey, signable, env.ColonySignature) == nil {
				key = k.PublicKey
			}
		}
	})
	return key
}

func TestReplacingAKeyNeverStopsTrading(t *testing.T) {
	for name, setup := range map[string]func(*testing.T) *fixture{"one server": newFixture, "two servers": newTwoServers} {
		t.Run(name, func(t *testing.T) {
			f := setup(t)
			waiting := f.offer(t, 10) // in the outbox during the change
			old := f.card(t, f.earth).PublicKey
			v := f.replaceKey(t, f.earth, false)
			if v.PublicKey == old || !v.ConfirmKey || len(v.OldKeyPeers) != 1 {
				t.Fatalf("%+v", v)
			}
			srv := f.at(f.earth)
			_, err := srv.svc.ReplaceColonyKey(srv.admin, f.earth, service.ReplaceKeyRequest{})
			wantStatus(t, err, http.StatusConflict, "second replacement before the first is finished")

			// Mars has not confirmed: everything still works with the old key.
			f.deliver(t, f.earth, f.mars)
			f.completeTrade(t, 20)
			if got := f.signsWith(t, f.earth, f.mars); got != old {
				t.Fatal("the new key was used before Mars knew it")
			}
			keys := f.at(f.mars).view(t, f.mars).AnnouncedKeys
			if len(keys) != 1 || keys[0].PublicKey != v.PublicKey || keys[0].Fingerprint != v.Fingerprint || keys[0].ID != f.earth {
				t.Fatalf("announced: %+v", keys)
			}
			f.accept(t, waiting.ID)
			f.deliver(t, f.mars, f.earth)
			crossing := f.export(t, f.earth, f.mars) // signed with the old key, settles waiting

			f.confirmKey(t, f.mars, f.earth)
			if _, err := f.importInto(f.mars, crossing); err != nil {
				t.Fatalf("message sent before the confirmation arrived: %v", err)
			}
			f.deliver(t, f.mars, f.earth) // the confirmation
			v = srv.view(t, f.earth)
			if v.ConfirmKey || len(v.OldKeyPeers) != 0 {
				t.Fatalf("still using the old key: %+v", v)
			}
			f.read(t, func(s *domain.AppState) {
				if s.Colonies[f.earth].PreviousKey != nil {
					t.Error("the old private key still exists")
				}
			})
			f.completeTrade(t, 30)
			if _, err := f.importInto(f.mars, crossing); err == nil {
				t.Fatal("the old key is still accepted after the new one was used")
			}
			f.deliver(t, f.mars, f.earth)
			f.deliver(t, f.earth, f.mars)
			f.wantNothingOpen(t)
			f.wantOutcome(t, waiting.ID, "credited/settled", 60, 940)
			f.replaceKey(t, f.earth, false) // and again
		})
	}
}

func TestStolenKeyIsUselessAfterReplacement(t *testing.T) {
	f := newTwoServers(t)
	tr := f.acceptedTrade(t, 100)
	// The thief can sign as Earth: keep forgeries from before the change.
	forged := func(typ string, payload any) domain.Bundle {
		return bundleOf(f.earth, f.mars, f.signedEnvelope(t, f.earth, f.mars, typ, payload))
	}
	refund := forged("refund", map[string]any{"trade_id": tr.ID})
	stolen := f.card(t, f.earth).PublicKey
	v := f.replaceKey(t, f.earth, true)
	if v.ConfirmKey || strings.Contains(f.outbox(t, f.earth), "key_change") {
		t.Fatalf("a stolen key was used to announce the new one: %+v, %s", v, f.outbox(t, f.earth))
	}
	if f.signsWith(t, f.earth, f.mars) == stolen {
		t.Fatal("the stolen key is still used")
	}
	mars := f.marsServer
	f.deliver(t, f.mars, f.earth)
	_, err := f.importInto(f.mars, f.export(t, f.earth, f.mars))
	wantStatus(t, err, http.StatusBadRequest, "new key before Mars has the card")
	if !strings.Contains(err.Error(), "new card") {
		t.Fatal(err)
	}

	card := f.card(t, f.earth)
	_, err = mars.svc.TrustPeer(mars.admin, f.mars, service.TrustPeerRequest{Card: &card})
	wantStatus(t, err, http.StatusConflict, "changed key without saying so")
	if _, err := mars.svc.RevokeTrust(mars.admin, f.mars, service.RevokeTrustRequest{PeerColonyID: f.earth, KeyStolen: true}); err != nil {
		t.Fatal(err)
	}
	_, err = f.importInto(f.mars, refund)
	wantStatus(t, err, http.StatusForbidden, "forgery after dropping the stolen key")
	if _, err := mars.svc.TrustPeer(mars.admin, f.mars, service.TrustPeerRequest{Card: &card}); err != nil {
		t.Fatal(err)
	}
	_, err = f.importInto(f.mars, refund)
	wantStatus(t, err, http.StatusBadRequest, "forgery after the new card")
	f.deliver(t, f.earth, f.mars) // the settlement that was refused above
	f.deliver(t, f.mars, f.earth)
	f.deliver(t, f.earth, f.mars)
	f.wantNothingOpen(t)
	f.wantOutcome(t, tr.ID, "credited/settled", 100, 900)
}

func TestReplacingAPeersKeyByCard(t *testing.T) {
	f := newTwoServers(t)
	f.replaceKey(t, f.earth, false)
	card := f.card(t, f.earth)
	before := f.export(t, f.earth, f.mars)
	mars := f.marsServer
	if _, err := mars.svc.TrustPeer(mars.admin, f.mars, service.TrustPeerRequest{Card: &card, ReplaceKey: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.importInto(f.mars, before); err != nil {
		t.Fatalf("Earth cannot know yet that Mars has its new key: %v", err)
	}
	f.deliver(t, f.mars, f.earth)
	f.completeTrade(t, 10)
	f.deliver(t, f.mars, f.earth)
	f.deliver(t, f.earth, f.mars)
	f.wantNothingOpen(t)
}

// Both change keys and exchange cards at once. Neither may wait for the other.
func TestBothColoniesReplaceTheirKeysTogether(t *testing.T) {
	f := newTwoServers(t)
	tr := f.acceptedTrade(t, 100)
	f.replaceKey(t, f.earth, false)
	f.replaceKey(t, f.mars, false)
	mars := f.marsServer
	ec, mc := f.card(t, f.earth), mars.card(t, f.mars)
	if _, err := f.svc.TrustPeer(f.admin, f.earth, service.TrustPeerRequest{Card: &mc, ReplaceKey: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := mars.svc.TrustPeer(mars.admin, f.mars, service.TrustPeerRequest{Card: &ec, ReplaceKey: true}); err != nil {
		t.Fatal(err)
	}
	for range 3 {
		f.deliver(t, f.earth, f.mars)
		f.deliver(t, f.mars, f.earth)
	}
	f.wantNothingOpen(t)
	f.wantOutcome(t, tr.ID, "credited/settled", 100, 900)
	if f.view(t, f.earth).ConfirmKey || mars.view(t, f.mars).ConfirmKey {
		t.Fatal("an old key is still in use")
	}
}

// Trusting a colony for the first time while it changes keys: it must not sign
// with a key that the new peer never knew.
func TestFirstTrustDuringAReplacement(t *testing.T) {
	f := newTwoServers(t)
	venus := newServer(t, "Venus", "vera")
	id := venus.mars
	vc := venus.card(t, id)
	if _, err := f.svc.TrustPeer(f.admin, f.earth, service.TrustPeerRequest{Card: &vc}); err != nil {
		t.Fatal(err)
	}
	f.replaceKey(t, f.earth, false)
	ec := f.card(t, f.earth)
	if !ec.ConfirmKey {
		t.Fatal("the card does not ask for a confirmation")
	}
	if _, err := venus.svc.TrustPeer(venus.admin, id, service.TrustPeerRequest{Card: &ec}); err != nil {
		t.Fatal(err)
	}
	b, err := venus.svc.ExportBundle(venus.admin, service.ExportBundleRequest{ColonyID: id, ToColonyID: f.earth})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.importInto(f.earth, b.Bundle); err != nil {
		t.Fatal(err)
	}
	if v := f.view(t, f.earth); len(v.OldKeyPeers) != 1 || v.OldKeyPeers[0] != f.mars {
		t.Fatalf("still on the old key: %v", v.OldKeyPeers)
	}
	if _, err := venus.svc.ImportBundle(venus.admin, service.ImportBundleRequest{ColonyID: id, Bundle: f.export(t, f.earth, id)}); err != nil {
		t.Fatal(err)
	}
}

func TestStopUsingTheOldKeyWithoutAnswers(t *testing.T) {
	f := newTwoServers(t)
	_, err := f.svc.RetireColonyKey(f.admin, f.earth)
	wantStatus(t, err, http.StatusConflict, "no old key")
	f.replaceKey(t, f.earth, false)
	v, err := f.svc.RetireColonyKey(f.admin, f.earth)
	if err != nil || v.ConfirmKey || f.outbox(t, f.earth) != "" || f.signsWith(t, f.earth, f.mars) != v.PublicKey {
		t.Fatalf("%+v %v, outbox %s", v, err, f.outbox(t, f.earth))
	}
	f.replaceKey(t, f.earth, false) // possible again
}

func TestBadAnnouncementsAreNotOffered(t *testing.T) {
	f := newTwoServers(t)
	mars := f.marsServer
	d, other := newDevice(), newOtherDevice()
	current := f.card(t, f.earth).PublicKey
	text := func(colony, previous, key string) string {
		return "itp/colony-key/v1\ncolony_id=" + colony + "\nprevious_public_key=" + previous + "\npublic_key=" + key
	}
	good := text(f.earth, current, d.publicKey())
	for name, signed := range map[string]*domain.SignedText{
		"nothing signed":             nil,
		"signed by another key":      {Text: good, Signature: other.sign(good), PublicKey: d.publicKey()},
		"key differs from the text":  other.text(good),
		"another colony":             d.text(text(f.mars, current, d.publicKey())),
		"replaces an unknown key":    d.text(text(f.earth, other.publicKey(), d.publicKey())),
		"a text for another purpose": d.text("itp/device/v1\nuser_id=x\nname=y"),
	} {
		res, err := f.importInto(f.mars, bundleOf(f.earth, f.mars, f.signedEnvelope(t, f.earth, f.mars, "key_change", domain.KeyChangePayload{Signed: signed})))
		if err != nil || res.Held != 1 || len(mars.view(t, f.mars).AnnouncedKeys) != 0 {
			t.Errorf("%s: %+v %v", name, res, err)
		}
	}

	// Whoever has the old key can announce a key too. It changes nothing until an
	// administrator confirms exactly that key.
	if _, err := f.importInto(f.mars, bundleOf(f.earth, f.mars, f.signedEnvelope(t, f.earth, f.mars, "key_change", domain.KeyChangePayload{Signed: d.text(good)}))); err != nil {
		t.Fatal(err)
	}
	if mars.view(t, f.mars).TrustedColonies[f.earth] != current {
		t.Fatal("the key was replaced without an administrator")
	}
	_, err := mars.svc.ConfirmPeerKey(mars.admin, f.mars, service.ConfirmPeerKeyRequest{PeerColonyID: f.earth, Fingerprint: f.card(t, f.earth).Fingerprint})
	wantStatus(t, err, http.StatusConflict, "fingerprint of another key")
	_, err = mars.svc.ConfirmPeerKey(mars.login(t, "buyer"), f.mars, service.ConfirmPeerKeyRequest{PeerColonyID: f.earth, Fingerprint: domain.Fingerprint(f.earth, d.publicKey())})
	wantStatus(t, err, http.StatusForbidden, "a trader confirms")

	// If the administrator is fooled, the real colony finds out.
	if _, err := mars.svc.ConfirmPeerKey(mars.admin, f.mars, service.ConfirmPeerKeyRequest{PeerColonyID: f.earth, Fingerprint: domain.Fingerprint(f.earth, d.publicKey())}); err != nil {
		t.Fatal(err)
	}
	if res := f.deliver(t, f.mars, f.earth); res.Held != 1 {
		t.Fatalf("%+v", res)
	}
	held, err := f.svc.ListHeld(f.admin, f.earth)
	if err != nil || len(held) != 1 || !strings.Contains(held[0].Reason, "posing as this colony") {
		t.Fatalf("%+v %v", held, err)
	}
}

func TestOnlyAdminsChangeKeys(t *testing.T) {
	f := newFixture(t)
	marsAdmin, _ := f.secondAdmin(t, f.mars, "marta")
	for name, token := range map[string]string{"trader": f.login(t, "seller"), "admin of another colony": marsAdmin} {
		_, err := f.svc.ReplaceColonyKey(token, f.earth, service.ReplaceKeyRequest{})
		wantStatus(t, err, http.StatusForbidden, name)
		_, err = f.svc.RetireColonyKey(token, f.earth)
		wantStatus(t, err, http.StatusForbidden, name)
	}
}

func TestRevokedPeerCanStillChangeItsKey(t *testing.T) {
	f := newTwoServers(t)
	tr := f.acceptedTrade(t, 100)
	mars := f.marsServer
	if _, err := mars.svc.RevokeTrust(mars.admin, f.mars, service.RevokeTrustRequest{PeerColonyID: f.earth}); err != nil {
		t.Fatal(err)
	}
	f.replaceKey(t, f.earth, false)
	f.deliver(t, f.earth, f.mars)
	f.confirmKey(t, f.mars, f.earth)
	f.deliver(t, f.mars, f.earth)
	f.deliver(t, f.earth, f.mars)
	if got := f.status(t, tr.ID); got != "credited/settled" {
		t.Fatal(got)
	}
	if mars.view(t, f.mars).TrustedColonies[f.earth] != "" {
		t.Fatal("confirming the key restored the trust")
	}
}

// Bundles of confirmed messages are kept for a peer that lost them. The peer
// checks them with the key it holds now.
func TestStoredBundlesAreSignedWithTheCurrentKey(t *testing.T) {
	f := newTwoServers(t)
	f.offer(t, 100)
	f.deliver(t, f.earth, f.mars)
	f.deliver(t, f.mars, f.earth)
	id := f.mustOnlyBundle(t)
	v := f.replaceKey(t, f.earth, true)
	b, err := f.svc.GetExportedBundle(f.admin, id)
	if err != nil || len(b.Messages) != 1 {
		t.Fatalf("%+v %v", b, err)
	}
	e := b.Messages[0]
	signable := domain.EnvelopeSignable{ID: e.ID, Type: e.Type, FromColonyID: e.FromColonyID, ToColonyID: e.ToColonyID, Payload: e.Payload, CreatedAt: e.CreatedAt}
	if err := domain.VerifyWithPublicKey(v.PublicKey, signable, e.ColonySignature); err != nil {
		t.Fatal(err)
	}
}

func TestOldColonyKeyIsEncryptedToo(t *testing.T) {
	useMasterKeys(t)
	f := newFixture(t)
	f.replaceKey(t, f.earth, false)
	useMasterKeys(t, masterKey("a"))
	f.protect(t, 6)
	f.protect(t, 0)
	f.read(t, func(s *domain.AppState) {
		if !strings.HasPrefix(s.Colonies[f.earth].PreviousKey.PrivateKey, "sealed:v1:") {
			t.Error("the old key is stored in plain text")
		}
	})
	f.completeTrade(t, 10)
}

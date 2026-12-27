package integration

import (
	"encoding/base64"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"interstellar-trade-platform/backend/internal/domain"
	"interstellar-trade-platform/backend/internal/service"
)

func (f *fixture) card(t *testing.T, colony string) domain.ColonyCard {
	t.Helper()
	cs, err := f.svc.ListColonies(f.admin)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range cs {
		if c.ID == colony {
			return domain.ColonyCard{ID: c.ID, Name: c.Name, PublicKey: c.PublicKey, Fingerprint: c.Fingerprint}
		}
	}
	t.Fatal("colony not listed")
	return domain.ColonyCard{}
}

func remoteCard(key byte) domain.ColonyCard {
	pub := base64.StdEncoding.EncodeToString([]byte(strings.Repeat(string(rune(key)), 32)))
	return domain.ColonyCard{ID: "col_far_away", Name: "Proxima", PublicKey: pub, Fingerprint: domain.Fingerprint("col_far_away", pub)}
}

func TestTrustByCard(t *testing.T) {
	f := newFixture(t)
	trust := func(c domain.ColonyCard) (domain.ColonyView, error) {
		return f.svc.TrustPeer(f.admin, f.earth, service.TrustPeerRequest{Card: &c})
	}
	good := remoteCard('a')
	v, err := trust(good) // a colony this server knows nothing about
	if err != nil || v.TrustedColonies[good.ID] != good.PublicKey || v.PeerNames[good.ID] != "Proxima" {
		t.Fatalf("%+v %v", v, err)
	}
	// Messages can be exported to it although it is not hosted here.
	if _, err := f.svc.ExportBundle(f.admin, service.ExportBundleRequest{ColonyID: f.earth, ToColonyID: good.ID}); err != nil {
		t.Fatal(err)
	}

	bad := good
	bad.PublicKey = remoteCard('b').PublicKey
	_, err = trust(bad)
	wantStatus(t, err, http.StatusBadRequest, "key swapped inside the card")
	short := good
	short.PublicKey = base64.StdEncoding.EncodeToString([]byte("short"))
	short.Fingerprint = domain.Fingerprint(short.ID, short.PublicKey)
	_, err = trust(short)
	wantStatus(t, err, http.StatusBadRequest, "key of the wrong length")
	_, err = trust(remoteCard('b'))
	wantStatus(t, err, http.StatusConflict, "different key for a trusted peer")
	if _, err := f.svc.RevokeTrust(f.admin, f.earth, service.TrustPeerRequest{PeerColonyID: good.ID}); err != nil {
		t.Fatal(err)
	}
	if _, err := trust(remoteCard('b')); err != nil {
		t.Fatalf("new key after revoking: %v", err)
	}

	// A card claiming the ID of a colony on this server must carry its key.
	fake := remoteCard('c')
	fake.ID, fake.Fingerprint = f.mars, domain.Fingerprint(f.mars, fake.PublicKey)
	_, err = trust(fake)
	wantStatus(t, err, http.StatusBadRequest, "impostor of a hosted colony")
	if _, err := trust(f.card(t, f.mars)); err != nil {
		t.Fatalf("genuine card of a hosted colony: %v", err)
	}
	_, err = f.svc.TrustPeer(f.admin, f.earth, service.TrustPeerRequest{PeerColonyID: "col_unknown"})
	wantStatus(t, err, http.StatusNotFound, "unknown id without a card")
}

func editPayload(t *testing.T, env *domain.Envelope, edit func(map[string]any)) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(env.Payload, &m); err != nil {
		t.Fatal(err)
	}
	edit(m)
	return m
}

// Messages written before keys were included must still be importable, whole
// trades included: the colony's signature covers them.
func TestMessagesWithoutKeysStillWork(t *testing.T) {
	f := newTwoServers(t)
	strip := func(b domain.Bundle, key string) domain.Bundle {
		env := b.Messages[0]
		p := editPayload(t, env, func(m map[string]any) {
			if m[key] == nil {
				t.Fatalf("%s message carries no %s", env.Type, key)
			}
			delete(m, key)
		})
		return bundleOf(b.FromColonyID, b.ToColonyID, f.signedEnvelope(t, b.FromColonyID, b.ToColonyID, env.Type, p))
	}
	tr := f.offer(t, 100)
	if _, err := f.importInto(f.mars, strip(f.export(t, f.earth, f.mars), "seller_public_key")); err != nil {
		t.Fatal(err)
	}
	f.accept(t, tr.ID)
	if _, err := f.importInto(f.earth, strip(f.export(t, f.mars, f.earth), "buyer_public_key")); err != nil {
		t.Fatal(err)
	}
	if got := f.balance(t, f.earth, f.seller); got != 100 {
		t.Fatalf("seller has %d", got)
	}
}

// They are held, so that one of them cannot block the messages behind it.
func TestBadKeysInMessagesAreNotApplied(t *testing.T) {
	f := newFixture(t)
	tr := f.offer(t, 100)
	env := f.export(t, f.earth, f.mars).Messages[0]
	for name, edit := range map[string]func(map[string]any){
		"another key":        func(m map[string]any) { m["seller_public_key"] = remoteCard('x').PublicKey },
		"wrong length":       func(m map[string]any) { m["seller_public_key"] = "AAAA" },
		"no user":            func(m map[string]any) { m["seller_user_id"] = "" },
		"user of our colony": func(m map[string]any) { m["seller_user_id"] = f.buyer },
	} {
		res, err := f.importInto(f.mars, bundleOf(f.earth, f.mars, f.signedEnvelope(t, f.earth, f.mars, "offer", editPayload(t, env, edit))))
		if err != nil || res.Held != 1 || res.ImportedCount != 0 || f.status(t, tr.ID) != "offered/-" {
			t.Errorf("%s: %+v %v, status %s", name, res, err, f.status(t, tr.ID))
		}
	}
}

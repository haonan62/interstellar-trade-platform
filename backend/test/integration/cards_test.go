package integration

import (
	"encoding/base64"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"interstellar-trade-platform/backend/internal/domain"
	"interstellar-trade-platform/backend/internal/service"
	"interstellar-trade-platform/backend/internal/storage"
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

// The receiving server has never heard of the seller or their colony; all it
// has is the bundle and the card. It always uses the file store.
func TestOfferIsVerifiedWithoutTheSendersData(t *testing.T) {
	f := newFixture(t)
	tr := f.offer(t, 100)
	b := f.export(t, f.earth, f.mars)
	card := f.card(t, f.earth)

	path := t.TempDir() + "/state.json"
	st, err := storage.NewStore(path)
	if err != nil {
		t.Fatal(err)
	}
	all, err := storage.StoreRead(f.svc.Store(), func(s *domain.AppState) (*domain.AppState, error) { return domain.CloneJSON(s) })
	if err != nil {
		t.Fatal(err)
	}
	if _, err := storage.StoreUpdate(st, func(s *domain.AppState) (struct{}, error) {
		s.Sessions, s.Colonies, s.Users = all.Sessions, all.Colonies, all.Users
		delete(s.Colonies, f.earth)
		delete(s.Users, f.seller)
		delete(s.Colonies[f.mars].TrustedColonies, f.earth)
		return struct{}{}, nil
	}); err != nil {
		t.Fatal(err)
	}
	mars := &fixture{svc: service.NewService(st), admin: f.admin, earth: f.earth, mars: f.mars, seller: f.seller, buyer: f.buyer, statePath: path}

	_, err = mars.importInto(f.mars, b)
	wantStatus(t, err, http.StatusForbidden, "before trusting the card")
	if _, err := mars.svc.TrustPeer(f.admin, f.mars, service.TrustPeerRequest{Card: &card}); err != nil {
		t.Fatal(err)
	}
	if _, err := mars.importInto(f.mars, b); err != nil {
		t.Fatal(err)
	}
	if _, err := mars.svc.AcceptTrade(f.admin, tr.ID); err != nil {
		t.Fatal(err)
	}
	if got := mars.export(t, f.mars, f.earth); len(got.Messages) != 1 || got.Messages[0].Type != "acceptance" {
		t.Fatalf("acceptance not exported: %+v", got)
	}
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
// trades included, when the sender is hosted here.
func TestMessagesWithoutKeysStillWork(t *testing.T) {
	f := newFixture(t)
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
	if _, err := f.svc.AcceptTrade(f.admin, tr.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := f.importInto(f.earth, strip(f.export(t, f.mars, f.earth), "buyer_public_key")); err != nil {
		t.Fatal(err)
	}
	if got := f.balance(t, f.earth, f.seller); got != 100 {
		t.Fatalf("seller has %d", got)
	}
}

func TestBadKeysInMessagesAreRejected(t *testing.T) {
	f := newFixture(t)
	f.offer(t, 100)
	env := f.export(t, f.earth, f.mars).Messages[0]
	for name, edit := range map[string]func(map[string]any){
		"another key":        func(m map[string]any) { m["seller_public_key"] = remoteCard('x').PublicKey },
		"wrong length":       func(m map[string]any) { m["seller_public_key"] = "AAAA" },
		"no user":            func(m map[string]any) { m["seller_user_id"] = "" },
		"user of our colony": func(m map[string]any) { m["seller_user_id"] = f.buyer },
		"unknown, no key":    func(m map[string]any) { m["seller_user_id"] = "usr_x"; delete(m, "seller_public_key") },
	} {
		_, err := f.importInto(f.mars, bundleOf(f.earth, f.mars, f.signedEnvelope(t, f.earth, f.mars, "offer", editPayload(t, env, edit))))
		wantStatus(t, err, http.StatusBadRequest, name)
	}
}

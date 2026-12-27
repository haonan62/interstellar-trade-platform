package integration

import (
	"encoding/base64"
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
			return domain.ColonyCard{ID: c.ID, Name: c.Name, PublicKey: c.PublicKey, Fingerprint: c.Fingerprint, ConfirmKey: c.ConfirmKey}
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
		return f.svc.TrustPeer(f.admin, f.earth, service.TrustPeerRequest{Card: &c, CreditLimit: plenty()})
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
	if _, err := f.svc.RevokeTrust(f.admin, f.earth, service.RevokeTrustRequest{PeerColonyID: good.ID}); err != nil {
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
	_, err = f.svc.TrustPeer(f.admin, f.earth, service.TrustPeerRequest{PeerColonyID: "col_unknown", CreditLimit: plenty()})
	wantStatus(t, err, http.StatusNotFound, "unknown id without a card")
}

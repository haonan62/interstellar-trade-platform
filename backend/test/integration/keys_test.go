package integration

import (
	"encoding/base64"
	"os"
	"strings"
	"testing"

	"interstellar-trade-platform/backend/internal/domain"
	"interstellar-trade-platform/backend/internal/storage"
)

func masterKey(c string) string {
	return base64.StdEncoding.EncodeToString([]byte(strings.Repeat(c, 32)))
}

// All tests run with encrypted signing keys, unless they choose otherwise.
func TestMain(m *testing.M) {
	k, err := domain.NewKeyring(masterKey("t"))
	if err != nil {
		panic(err)
	}
	domain.SetKeyring(k)
	os.Exit(m.Run())
}

// useMasterKeys sets the master keys for one test; none means plain text.
func useMasterKeys(t *testing.T, keys ...string) {
	t.Helper()
	set := func(keys ...string) {
		if len(keys) == 0 {
			domain.SetKeyring(nil)
			return
		}
		k, err := domain.NewKeyring(keys[0], keys[1:]...)
		if err != nil {
			t.Fatal(err)
		}
		domain.SetKeyring(k)
	}
	set(keys...)
	t.Cleanup(func() { set(masterKey("t")) })
}

func (f *fixture) storedKeys(t *testing.T) map[string]string {
	t.Helper()
	keys := map[string]string{}
	f.read(t, func(s *domain.AppState) {
		for _, c := range s.Colonies {
			keys[c.ID] = c.PrivateKey
		}
		for _, u := range s.Users {
			keys[u.ID] = u.PrivateKey
		}
	})
	return keys
}

func (f *fixture) protect(t *testing.T, want int) {
	t.Helper()
	if n, err := f.svc.ProtectKeys(); err != nil || n != want {
		t.Fatalf("sealed %d keys (%v), want %d", n, err, want)
	}
}

func TestNewSigningKeysAreStoredEncrypted(t *testing.T) {
	f := newFixture(t)
	keys := f.storedKeys(t)
	if len(keys) != 5 { // two colonies, root, seller, buyer
		t.Fatalf("%d keys", len(keys))
	}
	for id, k := range keys {
		if !strings.HasPrefix(k, "sealed:v1:") {
			t.Errorf("%s: stored in plain text", id)
		}
	}
	f.protect(t, 0)
}

func TestExistingKeysAreEncryptedAtStartUp(t *testing.T) {
	useMasterKeys(t)
	f := newFixture(t)
	tr := f.acceptedTrade(t, 100)
	plain := f.storedKeys(t)
	f.protect(t, 0) // no master key: nothing to do

	useMasterKeys(t, masterKey("a"))
	f.protect(t, 5)
	f.protect(t, 0)
	var doc string
	f.read(t, func(s *domain.AppState) { doc = string(domain.MustJSON(s)) })
	if !usingPG() {
		raw, err := os.ReadFile(f.statePath)
		if err != nil {
			t.Fatal(err)
		}
		doc += string(raw)
	}
	for id, k := range plain {
		if strings.Contains(doc, k) {
			t.Errorf("%s: the plain key is still stored", id)
		}
	}
	// The same keys still work, for the trade in progress and a new one.
	f.deliver(t, f.mars, f.earth)
	f.deliver(t, f.earth, f.mars)
	if got := f.status(t, tr.ID); got != "credited/settled" {
		t.Fatalf("status %s", got)
	}
	f.completeTrade(t, 50)
}

func TestMasterKeyCanBeChanged(t *testing.T) {
	useMasterKeys(t, masterKey("a"))
	f := newFixture(t)
	useMasterKeys(t, masterKey("b"), masterKey("a"))
	f.protect(t, 5)
	useMasterKeys(t, masterKey("b"))
	f.protect(t, 0)
	f.completeTrade(t, 50)
}

func TestStartUpFailsWhenKeysCannotBeOpened(t *testing.T) {
	useMasterKeys(t, masterKey("a"))
	f := newFixture(t)
	before := f.snapshot(t)
	for name, keys := range map[string][]string{"no master key": nil, "another master key": {masterKey("b")}} {
		useMasterKeys(t, keys...)
		if _, err := f.svc.ProtectKeys(); err == nil {
			t.Errorf("%s: started", name)
		}
		if _, err := f.svc.CreateOffer(f.admin, f.offerRequest(1)); err == nil {
			t.Errorf("%s: signed an offer", name)
		}
	}
	if f.snapshot(t) != before {
		t.Error("the data was changed")
	}
}

// Someone who can write to the database must not be able to sign as another
// colony by copying its key, with or without its public key.
func TestSealedKeysAreBoundToTheirOwner(t *testing.T) {
	f := newFixture(t)
	for _, withPublicKey := range []bool{false, true} {
		if _, err := storage.StoreUpdate(f.svc.Store(), func(s *domain.AppState) (struct{}, error) {
			s.Colonies[f.earth].PrivateKey = s.Colonies[f.mars].PrivateKey
			if withPublicKey {
				s.Colonies[f.earth].PublicKey = s.Colonies[f.mars].PublicKey
			}
			return struct{}{}, nil
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := f.svc.ProtectKeys(); err == nil || !strings.Contains(err.Error(), f.earth) {
			t.Errorf("start-up: %v", err)
		}
		if _, err := f.svc.CreateOffer(f.admin, f.offerRequest(1)); err == nil {
			t.Error("signed with another colony's key")
		}
	}
}

func TestBadMasterKeysAreRefused(t *testing.T) {
	for _, k := range []string{"", "short", masterKey("a")[:20], base64.StdEncoding.EncodeToString(make([]byte, 16))} {
		if _, err := domain.NewKeyring(k); err == nil {
			t.Errorf("accepted %q", k)
		}
	}
}

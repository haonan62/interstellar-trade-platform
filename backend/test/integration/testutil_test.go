package integration

import (
	"encoding/json"
	"maps"
	"path/filepath"
	"slices"
	"testing"

	"interstellar-trade-platform/backend/internal/domain"
	"interstellar-trade-platform/backend/internal/service"
	"interstellar-trade-platform/backend/internal/storage"
)

type fixture struct {
	svc           *service.Service
	admin         string // super_admin token
	earth, mars   string // colony IDs
	seller, buyer string // seller on Earth, buyer on Mars
	statePath     string
	marsServer    *fixture // set when Mars runs on a server of its own
}

// at returns the server that hosts a colony.
func (f *fixture) at(colony string) *fixture {
	if f.marsServer != nil && colony == f.mars {
		return f.marsServer
	}
	return f
}

// read shows the state of all servers together.
func (f *fixture) read(t *testing.T, fn func(*domain.AppState)) {
	t.Helper()
	var all *domain.AppState
	for _, srv := range []*fixture{f, f.marsServer} {
		if srv == nil {
			continue
		}
		if _, err := storage.StoreReadScoped(srv.svc.Store(), storage.Scope{All: true, Outbox: true}, func(s *domain.AppState) (struct{}, error) {
			if all == nil {
				cp := *s
				cp.Colonies, cp.Users, cp.Trades = maps.Clone(s.Colonies), maps.Clone(s.Users), maps.Clone(s.Trades)
				all = &cp
				return struct{}{}, nil
			}
			maps.Copy(all.Colonies, s.Colonies)
			maps.Copy(all.Users, s.Users)
			maps.Copy(all.Trades, s.Trades)
			return struct{}{}, nil
		}); err != nil {
			t.Fatal(err)
		}
	}
	fn(all)
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	path := filepath.Join(t.TempDir(), "state.json")
	return newFixtureWith(t, newTestStore(t, path), path)
}

func newFixtureWith(t *testing.T, store *storage.Store, path string) *fixture {
	t.Helper()
	svc := service.NewService(store)
	f := &fixture{svc: svc, statePath: path}
	auth, err := svc.Bootstrap(service.BootstrapRequest{Username: "root", Password: "password-root"})
	if err != nil {
		t.Fatal(err)
	}
	f.admin = auth.Token
	earth, err := svc.CreateColony(f.admin, service.CreateColonyRequest{Name: "Earth"})
	if err != nil {
		t.Fatal(err)
	}
	mars, err := svc.CreateColony(f.admin, service.CreateColonyRequest{Name: "Mars"})
	if err != nil {
		t.Fatal(err)
	}
	f.earth, f.mars = earth.ID, mars.ID
	for _, p := range [][2]string{{f.earth, f.mars}, {f.mars, f.earth}} {
		if _, err := svc.TrustPeer(f.admin, p[0], service.TrustPeerRequest{PeerColonyID: p[1], CreditLimit: plenty()}); err != nil {
			t.Fatal(err)
		}
	}
	s, err := svc.CreateUser(f.admin, service.CreateUserRequest{Username: "seller", Password: "password-seller", ColonyID: f.earth, Roles: []string{"trader"}})
	if err != nil {
		t.Fatal(err)
	}
	b, err := svc.CreateUser(f.admin, service.CreateUserRequest{Username: "buyer", Password: "password-buyer", ColonyID: f.mars, Roles: []string{"trader"}})
	if err != nil {
		t.Fatal(err)
	}
	f.seller, f.buyer = s.ID, b.ID
	f.dropStatements(t)
	if _, err := svc.Mint(f.admin, service.MintRequest{ColonyID: f.mars, UserID: f.buyer, Amount: 1000}); err != nil {
		t.Fatal(err)
	}
	return f
}

func (f *fixture) offer(t *testing.T, price int64) domain.TradeView {
	t.Helper()
	tr, err := f.svc.CreateOffer(f.admin, f.offerRequest(price))
	if err != nil {
		t.Fatal(err)
	}
	return tr
}

func (f *fixture) offerRequest(price int64) service.CreateOfferRequest {
	req := service.CreateOfferRequest{SellerUserID: f.seller, Asset: "ore", Price: price}
	if f.marsServer != nil {
		req.BuyerAddress = "buyer@Mars"
	} else {
		req.BuyerUserID = f.buyer
	}
	return req
}

func (f *fixture) accept(t *testing.T, tradeID string) {
	t.Helper()
	mars := f.at(f.mars)
	if _, err := mars.svc.AcceptTrade(mars.admin, tradeID, nil); err != nil {
		t.Fatal(err)
	}
}

func (f *fixture) export(t *testing.T, from, to string) domain.Bundle {
	t.Helper()
	b, err := f.at(from).svc.ExportBundle(f.at(from).admin, service.ExportBundleRequest{ColonyID: from, ToColonyID: to})
	if err != nil {
		t.Fatal(err)
	}
	return deepCopy(t, b.Bundle)
}

func (f *fixture) importInto(colony string, b domain.Bundle) (service.ImportBundleResult, error) {
	return f.at(colony).svc.ImportBundle(f.at(colony).admin, service.ImportBundleRequest{ColonyID: colony, Bundle: b})
}

// completeTrade drives one trade through offer -> acceptance -> settlement and
// returns the bundle that carried the acceptance (Mars -> Earth).
func (f *fixture) completeTrade(t *testing.T, price int64) (domain.TradeView, domain.Bundle) {
	t.Helper()
	tr := f.offer(t, price)
	if _, err := f.importInto(f.mars, f.export(t, f.earth, f.mars)); err != nil {
		t.Fatal(err)
	}
	f.accept(t, tr.ID)
	accBundle := f.export(t, f.mars, f.earth)
	if _, err := f.importInto(f.earth, accBundle); err != nil {
		t.Fatal(err)
	}
	if _, err := f.importInto(f.mars, f.export(t, f.earth, f.mars)); err != nil {
		t.Fatal(err)
	}
	return tr, accBundle
}

func (f *fixture) balance(t *testing.T, colony, user string) int64 {
	t.Helper()
	v, err := storage.StoreRead(f.at(colony).svc.Store(), func(s *domain.AppState) (int64, error) { return s.Colonies[colony].Accounts[user].Balance, nil })
	if err != nil {
		t.Fatal(err)
	}
	return v
}

// status returns what each colony's own record says: "seller/buyer", with "-"
// for a colony that has no record.
func (f *fixture) status(t *testing.T, tradeID string) string {
	t.Helper()
	return f.record(t, f.earth, tradeID).Status + "/" + f.record(t, f.mars, tradeID).Status
}

func (f *fixture) record(t *testing.T, colony, tradeID string) domain.Trade {
	t.Helper()
	v, err := storage.StoreRead(f.at(colony).svc.Store(), func(s *domain.AppState) (domain.Trade, error) {
		if tr := s.Trade(colony, tradeID); tr != nil {
			return *tr, nil
		}
		return domain.Trade{Status: "-"}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func (f *fixture) editRecord(t *testing.T, colony, tradeID string, edit func(*domain.Trade)) {
	t.Helper()
	if _, err := storage.StoreUpdate(f.svc.Store(), func(s *domain.AppState) (struct{}, error) {
		edit(s.Trade(colony, tradeID))
		return struct{}{}, nil
	}); err != nil {
		t.Fatal(err)
	}
}

// withdraw is the seller's cancel, requestCancel the buyer's.
func (f *fixture) withdraw(t *testing.T, tradeID string) {
	t.Helper()
	if _, err := f.svc.CancelTrade(f.admin, tradeID, f.earth, nil); err != nil {
		t.Fatal(err)
	}
}

func (f *fixture) requestCancel(t *testing.T, tradeID string) {
	t.Helper()
	if _, err := f.at(f.mars).svc.CancelTrade(f.at(f.mars).admin, tradeID, f.mars, nil); err != nil {
		t.Fatal(err)
	}
}

// deliver exports everything waiting on a route and imports it.
func (f *fixture) deliver(t *testing.T, from, to string) service.ImportBundleResult {
	t.Helper()
	res, err := f.importInto(to, f.export(t, from, to))
	if err != nil {
		t.Fatal(err)
	}
	return res
}

// snapshot serialises the whole in-memory state.
func (f *fixture) snapshot(t *testing.T) string {
	t.Helper()
	v, err := storage.StoreRead(f.svc.Store(), func(s *domain.AppState) (string, error) {
		cp := *s
		if usingPG() {
			// PostgreSQL does not store Meta: every load fills in the current
			// second, so two snapshots of the same data could differ.
			cp.Meta = domain.Meta{}
		}
		b, err := json.Marshal(&cp)
		return string(b), err
	})
	if err != nil {
		t.Fatal(err)
	}
	return v
}

// signedEnvelope forges a validly colony-signed envelope, i.e. what a
// compromised relay or a replaying peer can produce.
func (f *fixture) signedEnvelope(t *testing.T, from, to, typ string, payload any) *domain.Envelope {
	t.Helper()
	id, _ := domain.NewID("env")
	env := &domain.Envelope{ID: id, Type: typ, FromColonyID: from, ToColonyID: to, Payload: domain.MustJSON(payload), CreatedAt: domain.NowUTC()}
	_, err := storage.StoreRead(f.at(from).svc.Store(), func(s *domain.AppState) (struct{}, error) {
		sig, err := service.SignEnvelope(s.Colonies[from], env)
		env.ColonySignature = sig
		return struct{}{}, err
	})
	if err != nil {
		t.Fatal(err)
	}
	return env
}

func bundleOf(from, to string, envs ...*domain.Envelope) domain.Bundle {
	id, _ := domain.NewID("bdl")
	return domain.Bundle{ID: id, FromColonyID: from, ToColonyID: to, ExportedAt: domain.NowUTC(), Messages: envs}
}

func deepCopy[T any](t *testing.T, v T) T {
	t.Helper()
	out, err := domain.CloneJSON(v)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// plenty is a credit limit that no test reaches by accident.
// exchangeStatements requires that both colonies have the same records.
func (f *fixture) exchangeStatements(t *testing.T) {
	t.Helper()
	routes := [][2]string{{f.earth, f.mars}, {f.mars, f.earth}}
	for _, r := range routes { // whatever is on its way first
		f.deliver(t, r[0], r[1])
	}
	for _, r := range routes {
		f.sendStatement(t, r[0], r[1])
	}
	for _, r := range routes {
		f.deliver(t, r[0], r[1])
	}
	for _, r := range routes {
		f.wantStatement(t, r[1], r[0], domain.StatementAgrees)
	}
}

func (f *fixture) sendStatement(t *testing.T, from, to string) {
	t.Helper()
	srv := f.at(from)
	if _, err := srv.svc.SendStatement(srv.admin, from, service.StatementRequest{PeerColonyID: to}); err != nil {
		t.Fatal(err)
	}
}

// wantStatement checks what colony makes of the peer's latest statement.
func (f *fixture) wantStatement(t *testing.T, colony, peer, result string) {
	t.Helper()
	if s := f.at(colony).view(t, colony).Statements[peer]; s.Result != result {
		t.Fatalf("statement %q, want %q: %s", s.Result, result, domain.MustJSON(s))
	}
}

// dropStatements removes those that trusting a peer has queued. Most tests count
// messages, and do not need them.
func (f *fixture) dropStatements(t *testing.T) {
	t.Helper()
	if _, err := storage.StoreUpdate(f.svc.Store(), func(s *domain.AppState) (struct{}, error) {
		for _, c := range s.Colonies {
			c.Outbox = slices.DeleteFunc(c.Outbox, func(e *domain.Envelope) bool { return e.Type == "statement" })
		}
		return struct{}{}, nil
	}); err != nil {
		t.Fatal(err)
	}
}

func plenty() *int64 { v := int64(domain.MaxAmount); return &v }

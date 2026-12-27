package integration

import (
	"math"
	"math/rand"
	"slices"
	"strings"
	"testing"
	"time"

	"interstellar-trade-platform/backend/internal/domain"
	"interstellar-trade-platform/backend/internal/service"
)

func TestTransitionTable(t *testing.T) {
	want := map[string]map[string]string{
		domain.SideSeller: {
			"offered":        "credited refund_decided withdrawn expired rejected",
			"expired":        "credited refund_decided",
			"withdrawn":      "refund_decided",
			"rejected":       "refund_decided",
			"credited":       "",
			"refund_decided": "",
		},
		domain.SideBuyer: {
			"received":  "accepted withdrawn expired",
			"accepted":  "settled refunded",
			"settled":   "",
			"refunded":  "",
			"withdrawn": "",
			"expired":   "",
			"rejected":  "",
		},
	}
	for side, states := range want {
		if len(domain.TradeTransitions[side]) != len(states) {
			t.Errorf("%s has %d states, want %d", side, len(domain.TradeTransitions[side]), len(states))
		}
		for from, next := range states {
			for to := range states {
				if got, ok := domain.TransitionAllowed(side, from, to), slices.Contains(strings.Fields(next), to); got != ok {
					t.Errorf("%s %s -> %s: allowed=%v want %v", side, from, to, got, ok)
				}
			}
		}
	}
	tr := &domain.Trade{ColonyID: "b", SellerColonyID: "s", BuyerColonyID: "b", Status: domain.StatusReceived}
	if err := domain.AdvanceTrade(tr, domain.StatusSettled); err == nil || tr.Status != domain.StatusReceived {
		t.Error("skipping a state must fail and change nothing")
	}
}

func TestAddChecked(t *testing.T) {
	if _, err := domain.AddChecked(math.MaxInt64, 1); err == nil {
		t.Error("overflow not detected")
	}
	if v, err := domain.AddChecked(1, 2); err != nil || v != 3 {
		t.Errorf("got %d, %v", v, err)
	}
}

func TestMintLimits(t *testing.T) {
	f := newFixture(t)
	if _, err := f.svc.Mint(f.admin, service.MintRequest{ColonyID: f.mars, UserID: f.buyer, Amount: domain.MaxAmount + 1}); err == nil {
		t.Error("over-limit mint accepted")
	}
	if _, err := f.svc.Mint(f.admin, service.MintRequest{ColonyID: f.mars, UserID: f.buyer, Amount: -5}); err == nil {
		t.Error("negative mint accepted")
	}
	if _, err := f.svc.CreateOffer(f.admin, service.CreateOfferRequest{SellerUserID: f.seller, BuyerUserID: f.buyer, Asset: "x", Price: domain.MaxAmount + 1}); err == nil {
		t.Error("over-limit price accepted")
	}
	if _, err := f.svc.CreateOffer(f.admin, service.CreateOfferRequest{SellerUserID: f.seller, BuyerUserID: f.buyer, Asset: "x", Price: 1, TTLSeconds: 5}); err == nil {
		t.Error("too-short ttl accepted")
	}
}

// Conservation: minted == sum(balances) + escrow, where escrow is the price of
// trades whose buyer was debited but not yet credited to the seller or refunded;
// and each colony's own books balance. Bundles are randomly
// dropped, duplicated and reordered; offers expire, are cancelled, refunded and
// force-refunded; the clock jumps. Handler errors are expected and tolerated,
// but the invariant must hold after EVERY step.
func TestPropertyLedgerConservation(t *testing.T) { propertyWalk(t, newFixture) }

// The same with each colony on a server and database of its own.
func TestPropertyLedgerConservationOnTwoServers(t *testing.T) { propertyWalk(t, newTwoServers) }

func propertyWalk(t *testing.T, setup func(*testing.T) *fixture) {
	seeds := []int64{1, 2, 3, 4, 5, 6, 7, 8}
	if testing.Short() || usingPG() { // PG round-trips make 8x400 steps slow
		seeds = seeds[:2]
	}
	// Guard against a vacuous walk: across all seeds every money outcome must
	// have been reached at least once.
	covered := map[string]int{}
	t.Cleanup(func() {
		t.Logf("trade states seen: %v", covered)
		if testing.Short() || usingPG() {
			return
		}
		for _, st := range []string{"offered/received", "offered/accepted", "expired/accepted", "withdrawn/accepted", "withdrawn/withdrawn", "expired/expired", "credited/accepted", "credited/settled", "refund_decided/accepted", "refund_decided/refunded", "force refund, then settled", "force refund, then refunded", "key confirmed", "credit limit reached", "payment made", "statement agrees", "statement incomplete"} {
			if covered[st] == 0 {
				t.Errorf("property walk never reached %q; strengthen the walk", st)
			}
		}
	})
	for _, seed := range seeds {
		seed := seed
		t.Run("", func(t *testing.T) {
			advance := useClock(t)
			f := setup(t)
			mars := f.at(f.mars)
			marsAdmin, _ := mars.secondAdmin(t, f.mars, "marsadmin")
			rng := rand.New(rand.NewSource(seed))
			var trades []string
			var inflight []domain.Bundle // exported, not yet (fully) delivered
			routes := [][2]string{{f.earth, f.mars}, {f.mars, f.earth}}

			claimed := int64(0)
			check := func(step int, what string) {
				total, mintedTotal := int64(0), int64(0)
				f.read(t, func(s *domain.AppState) {
					// Whatever was credited in this step fitted the limit.
					e := s.Colonies[f.earth]
					if limit, ok := e.CreditLimits[f.mars]; ok && e.NetClaims[f.mars] > claimed && e.Position(f.mars) > limit {
						t.Fatalf("seed %d step %d (%s): position %d above the limit %d", seed, step, what, e.Position(f.mars), limit)
					}
					claimed = e.NetClaims[f.mars]
					received, made := e.Dealings(f.mars).Received, s.Colonies[f.mars].Dealings(f.earth).Made
					if made.Count > received.Count || made.Sum > received.Sum {
						t.Fatalf("seed %d step %d (%s): %v paid, but only %v received", seed, step, what, made, received)
					}
					if made.Count > 0 {
						covered["payment made"]++
					}
					covered["statement "+e.CompareStatement(f.mars)]++
					for _, c := range s.Colonies {
						mintedTotal += c.MintedTotal
						for _, a := range c.Accounts {
							if a.Balance < 0 {
								t.Fatalf("seed %d step %d (%s): negative balance", seed, step, what)
							}
							total += a.Balance
						}
					}
					escrow := map[string]int64{}
					for _, tr := range s.Trades {
						if tr.InEscrow() {
							escrow[tr.ColonyID] += tr.Price
						}
					}
					for id, c := range s.Colonies {
						sum := int64(0)
						for _, a := range c.Accounts {
							sum += a.Balance
						}
						if b := domain.CheckBooks(c, sum, escrow[id]); b.Problem != "" {
							t.Fatalf("seed %d step %d (%s): %s %s", seed, step, what, c.Name, b.Problem)
						}
					}
					for _, tr := range s.Trades {
						if _, ok := domain.TradeTransitions[tr.Side()][tr.Status]; !ok {
							t.Fatalf("seed %d step %d (%s): unknown status %q", seed, step, what, tr.Status)
						}
						if tr.Reason == "credit limit reached" {
							covered[tr.Reason]++
						}
						if tr.Side() == domain.SideSeller {
							if s.Trade(f.mars, tr.ID) == nil {
								covered[tr.Status+"/-"]++
							}
							continue
						}
						seller := s.Trade(f.earth, tr.ID)
						covered[seller.Status+"/"+tr.Status]++
						if tr.ForceRefundedAt != "" {
							covered["force refund, then "+tr.Status]++
						}
						if tr.InEscrow() && seller.Status != domain.StatusCredited {
							total += tr.Price
						}
						// The two sides may differ for a while, never contradict.
						if (tr.Status == domain.StatusSettled && seller.Status != domain.StatusCredited) ||
							(tr.Status == domain.StatusRefunded && seller.Status != domain.StatusRefundDecided) {
							t.Fatalf("seed %d step %d (%s): seller %s, buyer %s", seed, step, what, seller.Status, tr.Status)
						}
					}
				})
				if total != mintedTotal {
					t.Fatalf("seed %d step %d (%s): balances+escrow=%d, minted=%d", seed, step, what, total, mintedTotal)
				}
			}

			pick := func() string { return trades[rng.Intn(len(trades))] }
			accepted := func() []string {
				var ids []string
				f.read(t, func(s *domain.AppState) {
					for _, id := range trades {
						if tr := s.Trade(f.mars, id); tr != nil && tr.InEscrow() {
							ids = append(ids, id)
						}
					}
				})
				return ids
			}
			for step := 0; step < 400; step++ {
				var what string
				switch rng.Intn(15) {
				case 0:
					what = "offer"
					ttl := []int64{0, 60, 3600}[rng.Intn(3)]
					req := f.offerRequest(int64(1 + rng.Intn(300)))
					req.TTLSeconds = ttl
					if tr, err := f.svc.CreateOffer(f.admin, req); err == nil {
						trades = append(trades, tr.ID)
					}
				case 1, 2:
					what = "accept"
					if len(trades) > 0 {
						_, _ = mars.svc.AcceptTrade(mars.admin, pick(), nil)
					}
				case 3:
					what = "export"
					r := routes[rng.Intn(2)]
					if b, err := f.at(r[0]).svc.ExportBundle(f.at(r[0]).admin, service.ExportBundleRequest{ColonyID: r[0], ToColonyID: r[1]}); err == nil && len(b.Bundle.Messages) > 0 {
						if rng.Intn(4) == 0 {
							break // message loss: bundle never delivered
						}
						inflight = append(inflight, deepCopy(t, b.Bundle))
					}
				case 4, 5:
					what = "import"
					if len(inflight) > 0 {
						i := rng.Intn(len(inflight)) // random order
						b := inflight[i]
						_, _ = f.importInto(b.ToColonyID, b)
						if rng.Intn(3) != 0 { // else keep it: duplicate delivery later
							inflight = append(inflight[:i], inflight[i+1:]...)
						}
					}
				case 6:
					what = "mint"
					amt := int64(1 + rng.Intn(200))
					_, _ = mars.svc.Mint(mars.admin, service.MintRequest{ColonyID: f.mars, UserID: f.buyer, Amount: amt})
				case 7:
					what = "cancel"
					if len(trades) > 0 {
						id, colony := pick(), f.earth
						// Accepted trades are rare; without this the walk hardly
						// ever reaches a refund decided by the seller colony.
						if escrowed := accepted(); len(escrowed) > 0 && rng.Intn(3) == 0 {
							id = escrowed[rng.Intn(len(escrowed))]
						}
						if rng.Intn(4) != 0 {
							colony = f.mars
						}
						_, _ = f.at(colony).svc.CancelTrade(f.at(colony).admin, id, colony, nil)
					}
				case 8:
					what = "clock+sweep"
					d := time.Duration(rng.Intn(20)) * time.Minute
					if rng.Intn(12) == 0 {
						d = time.Duration(rng.Intn(3*24*60)) * time.Minute
					}
					advance(d)
					_, _ = f.svc.SweepExpired()
					_, _ = mars.svc.SweepExpired()
				case 10:
					what = "trust"
					r := routes[rng.Intn(2)]
					srv, card := f.at(r[0]), f.at(r[1]).card(t, r[1])
					if rng.Intn(4) == 0 {
						_, _ = srv.svc.RevokeTrust(srv.admin, r[0], service.RevokeTrustRequest{PeerColonyID: r[1]})
					} else {
						_, _ = srv.svc.TrustPeer(srv.admin, r[0], service.TrustPeerRequest{Card: &card, ReplaceKey: true, CreditLimit: plenty()})
					}
				case 12:
					what = "credit limit"
					limit := *plenty()
					// Tight limits matter while payments are on their way: offers
					// are not even made when the limit is full.
					if rng.Intn(4) != 0 && len(accepted()) > 0 {
						limit = max(0, f.view(t, f.earth).Positions[f.mars]+int64(rng.Intn(300)-50))
					}
					if _, err := f.svc.SetCreditLimit(f.admin, f.earth, service.CreditLimitRequest{PeerColonyID: f.mars, CreditLimit: &limit}); err == nil {
						covered["limit changed"]++
					}
				case 13:
					what = "payment"
					owed := f.view(t, f.earth).Positions[f.mars]
					if owed <= 0 && rng.Intn(3) == 0 && len(accepted()) > 0 { // else hardly anything is ever owed
						// Fails while the colonies do not know each other's keys.
						if b, err := mars.svc.ExportBundle(mars.admin, service.ExportBundleRequest{ColonyID: f.mars, ToColonyID: f.earth}); err == nil {
							_, _ = f.importInto(f.earth, b.Bundle)
						}
						owed = f.view(t, f.earth).Positions[f.mars]
					}
					amount := owed + 1 // refused
					if owed > 0 && rng.Intn(8) != 0 {
						amount = 1 + rng.Int63n(owed)
					}
					_, err := f.svc.RecordPayment(f.admin, f.earth, service.PaymentRequest{PeerColonyID: f.mars, Amount: amount, Kind: domain.PaymentPaid, Reference: "shipment"})
					if (err == nil) != (amount <= owed) {
						t.Fatalf("seed %d step %d: payment of %d against %d: %v", seed, step, amount, owed, err)
					}
				case 14:
					what = "statement"
					r := routes[rng.Intn(2)]
					_, _ = f.at(r[0]).svc.SendStatement(f.at(r[0]).admin, r[0], service.StatementRequest{PeerColonyID: r[1]})
				case 11:
					what = "keys"
					r := routes[rng.Intn(2)]
					srv := f.at(r[0])
					switch rng.Intn(6) {
					case 0, 1:
						_, _ = srv.svc.ReplaceColonyKey(srv.admin, r[0], service.ReplaceKeyRequest{Compromised: rng.Intn(4) == 0})
					case 2:
						_, _ = srv.svc.RetireColonyKey(srv.admin, r[0])
					default:
						for _, c := range srv.view(t, r[0]).AnnouncedKeys {
							if _, err := srv.svc.ConfirmPeerKey(srv.admin, r[0], service.ConfirmPeerKeyRequest{PeerColonyID: c.ID, Fingerprint: c.Fingerprint}); err != nil {
								t.Fatal(err)
							}
							covered["key confirmed"]++
						}
					}
				case 9:
					what = "force-refund"
					if escrowed := accepted(); len(escrowed) > 0 && rng.Intn(3) == 0 {
						if pa, err := mars.svc.ProposeForceRefund(marsAdmin, escrowed[rng.Intn(len(escrowed))]); err == nil {
							if rng.Intn(2) == 0 {
								_, _ = mars.svc.DecideApproval(mars.admin, pa.ID, true)
							}
						}
					}
				}
				check(step, what)
			}
			f.checkPairs(t)
			// Whatever was lost: once trust and bundles flow again, exporting
			// alone must confirm every message and resolve every payment.
			for _, r := range routes {
				srv, card := f.at(r[0]), f.at(r[1]).card(t, r[1])
				if _, err := srv.svc.TrustPeer(srv.admin, r[0], service.TrustPeerRequest{Card: &card, ReplaceKey: true, CreditLimit: plenty()}); err != nil {
					t.Fatal(err)
				}
			}
			for range 4 {
				for _, r := range routes {
					f.deliver(t, r[0], r[1])
					check(-1, "recovery")
				}
			}
			f.wantNothingOpen(t)
			f.checkPairs(t)
			f.exchangeStatements(t)
			for _, srv := range []*fixture{f, mars} {
				if r := srv.integrity(t); !r.OK {
					t.Fatalf("seed %d: integrity check failed: %v", seed, r.Err())
				}
			}
		})
	}
}

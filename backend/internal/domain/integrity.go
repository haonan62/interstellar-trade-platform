package domain

import (
	"encoding/json"
	"fmt"
)

// IntegrityReport is the result of re-verifying every ledger and the money
// supply. Hash chains are not keyed: they expose corruption and careless edits,
// not an attacker with write access who recomputes the whole chain.
type IntegrityReport struct {
	CheckedAt string            `json:"checked_at"`
	OK        bool              `json:"ok"`
	Colonies  []ColonyIntegrity `json:"colonies"`
	Money     *MoneyIntegrity   `json:"money,omitempty"`
}

type ColonyIntegrity struct {
	ColonyID string `json:"colony_id"`
	Entries  int64  `json:"entries"` // verified, up to the first problem
	Problem  string `json:"problem,omitempty"`
	// Books checks the colony's own money without looking at any other colony.
	Books ColonyBooks `json:"books"`
	Stock StockBooks  `json:"stock"`
}

// ColonyBooks must satisfy balances + escrow == minted + claims - obligations.
// Escrow is what the colony itself still holds for its buyers (Trade.InEscrow).
type ColonyBooks struct {
	Balances    int64  `json:"balances"`
	Escrow      int64  `json:"escrow"`
	Minted      int64  `json:"minted"`
	Claims      int64  `json:"claims"`
	Obligations int64  `json:"obligations"`
	Problem     string `json:"problem,omitempty"`
}

// CheckBooks verifies c's books given the sums of its balances and escrow.
func CheckBooks(c *Colony, balances, escrow int64) ColonyBooks {
	b := ColonyBooks{Balances: balances, Escrow: escrow, Minted: c.MintedTotal}
	for _, v := range c.NetClaims {
		b.Claims += v
	}
	for _, v := range c.NetObligations {
		b.Obligations += v
	}
	if b.Balances+b.Escrow != b.Minted+b.Claims-b.Obligations {
		b.Problem = fmt.Sprintf("books do not balance: balances %d + escrow %d != minted %d + claims %d - obligations %d", b.Balances, b.Escrow, b.Minted, b.Claims, b.Obligations)
	}
	return b
}

// MoneyIntegrity checks balances + escrow == minted + external across all
// colonies on this server. Escrow leaves out payments the seller colony has
// already credited. External is what colonies on other servers owe
// for trades, net and before payments, which change no balance.
type MoneyIntegrity struct {
	Balances int64  `json:"balances"`
	Escrow   int64  `json:"escrow"`
	Minted   int64  `json:"minted"`
	External int64  `json:"external,omitempty"`
	Problem  string `json:"problem,omitempty"`

	seen map[string]*Colony
}

// AddColony adds a colony's supply and its dealings with colonies elsewhere.
func (m *MoneyIntegrity) AddColony(c *Colony, hosted func(id string) bool) {
	if m.seen == nil {
		m.seen = map[string]*Colony{}
	}
	m.seen[c.ID] = c
	m.Minted += c.MintedTotal
	for peer, v := range c.NetClaims {
		if !hosted(peer) {
			m.External += v
		}
	}
	for peer, v := range c.NetObligations {
		if !hosted(peer) {
			m.External -= v
		}
	}
}

// checkPeers: a debtor hosted here cannot know of more trades or payments than
// the creditor recorded, and if both know the same number the sums are equal.
func (m *MoneyIntegrity) checkPeers() {
	for _, creditor := range m.seen {
		for _, debtor := range m.seen {
			var c, d PeerDealings
			if x := creditor.PeerDealings[debtor.ID]; x != nil {
				c = *x
			}
			if x := debtor.PeerDealings[creditor.ID]; x != nil {
				d = *x
			}
			for _, p := range []struct {
				what           string
				recorded, told Tally
			}{
				{"trades", Tally{c.Claims, creditor.NetClaims[debtor.ID]}, Tally{d.Obligations, debtor.NetObligations[creditor.ID]}},
				{"payments", c.Received, d.Made},
			} {
				if p.told.Count > p.recorded.Count || p.told.Sum > p.recorded.Sum || (p.told.Count == p.recorded.Count && p.told.Sum != p.recorded.Sum) {
					m.Problem = fmt.Sprintf("%s of %s with %s do not match: %d worth %d recorded, %d worth %d known to the debtor", p.what, debtor.ID, creditor.ID, p.recorded.Count, p.recorded.Sum, p.told.Count, p.told.Sum)
				}
			}
		}
	}
}

func (m *MoneyIntegrity) Check() {
	if m.Balances+m.Escrow != m.Minted+m.External {
		m.Problem = fmt.Sprintf("conservation violated: balances %d + escrow %d != minted %d + external %d", m.Balances, m.Escrow, m.Minted, m.External)
	}
	m.checkPeers() // names the colonies, so it goes last
}

// Finish sets OK from the individual results.
func (r *IntegrityReport) Finish() {
	r.OK = r.Money == nil || r.Money.Problem == ""
	for _, c := range r.Colonies {
		r.OK = r.OK && c.Problem == "" && c.Books.Problem == "" && c.Stock.Problem == ""
	}
}

// Err returns the first problem, or nil.
func (r *IntegrityReport) Err() error {
	for _, c := range r.Colonies {
		if c.Problem != "" {
			return fmt.Errorf("colony %s: %s", c.ColonyID, c.Problem)
		}
		if c.Books.Problem != "" {
			return fmt.Errorf("colony %s: %s", c.ColonyID, c.Books.Problem)
		}
		if c.Stock.Problem != "" {
			return fmt.Errorf("colony %s: %s", c.ColonyID, c.Stock.Problem)
		}
	}
	if r.Money != nil && r.Money.Problem != "" {
		return fmt.Errorf("%s", r.Money.Problem)
	}
	return nil
}

// LedgerVerifier checks one colony's ledger entry by entry, so callers can
// stream it.
type LedgerVerifier struct {
	colonyID string
	seq      int64
	prev     string
	minted   int64
	stock    stockTotals
	problem  string
}

func NewLedgerVerifier(colonyID string) *LedgerVerifier {
	return &LedgerVerifier{colonyID: colonyID, stock: stockTotals{}}
}

// Add verifies the next entry and reports whether to continue.
func (v *LedgerVerifier) Add(e *LedgerEntry) bool {
	switch {
	case v.problem != "":
	case e.Seq != v.seq+1:
		v.problem = fmt.Sprintf("ledger entry %d has seq %d (gap or reorder)", v.seq+1, e.Seq)
	case e.ColonyID != v.colonyID:
		v.problem = fmt.Sprintf("ledger seq %d belongs to colony %s", e.Seq, e.ColonyID)
	case e.PrevHash != v.prev:
		v.problem = fmt.Sprintf("ledger seq %d breaks the hash chain", e.Seq)
	case HashLedgerEntry(e.Seq, e.ColonyID, e.Time, e.Type, e.ActorUserID, e.Payload, e.PrevHash) != e.Hash:
		v.problem = fmt.Sprintf("ledger seq %d has a wrong hash", e.Seq)
	default:
		v.seq, v.prev = e.Seq, e.Hash
		v.minted += MintedBy(e)
		v.stock.add(e)
		return true
	}
	return false
}

// MintedBy returns how much a ledger entry changed the colony's money supply.
func MintedBy(e *LedgerEntry) int64 {
	if e.Type != "funds_minted" && e.Type != "mint_cancelled" {
		return 0
	}
	var p struct {
		Amount int64 `json:"amount"`
	}
	if json.Unmarshal(e.Payload, &p) != nil {
		return 0
	}
	if e.Type == "mint_cancelled" {
		return -p.Amount
	}
	return p.Amount
}

// Finish compares the ledger with the colony's own counters.
func (v *LedgerVerifier) Finish(c *Colony) ColonyIntegrity {
	if v.problem == "" {
		switch {
		case c.NextLedgerSeq != v.seq:
			v.problem = fmt.Sprintf("next_ledger_seq %d != ledger length %d", c.NextLedgerSeq, v.seq)
		case c.LastLedgerHash != v.prev:
			v.problem = "last_ledger_hash does not match the last ledger entry"
		case c.MintedTotal != v.minted:
			v.problem = fmt.Sprintf("minted_total %d != %d minted according to the ledger", c.MintedTotal, v.minted)
		default:
			v.problem = v.stock.compare(c)
		}
	}
	return ColonyIntegrity{ColonyID: v.colonyID, Entries: v.seq, Problem: v.problem}
}

package domain

import (
	"fmt"
	"math"
)

// Every colony keeps its own record of a trade and learns about the other side
// only from signed messages.
//
//	Seller record                             Buyer record
//	offered -> credited                       received -> accepted -> settled
//	        -> refund_decided                                      -> refunded
//	        -> withdrawn | expired | rejected received -> withdrawn | expired
//	expired -> credited | withdrawn           rejected (never a user here)
//	withdrawn | expired | rejected -> refund_decided
//
// The SELLER colony is the sole authority on whether the buyer's payment was
// consumed. The buyer colony never refunds on a timeout. An offer that expired
// can still be credited: the acceptance may have been signed in time and
// delayed on the way. See docs/colony-separation-design.md.
//
// An expired offer of goods can be withdrawn, because its goods stay locked for
// such an acceptance until the settle-by date.
//
// Every change of Trade.Status MUST go through AdvanceTrade.
const (
	SideSeller = "seller"
	SideBuyer  = "buyer"

	StatusOffered       = "offered"
	StatusCredited      = "credited"
	StatusRefundDecided = "refund_decided"

	StatusReceived = "received"
	StatusAccepted = "accepted"
	StatusSettled  = "settled"
	StatusRefunded = "refunded"

	// Used by both sides.
	StatusWithdrawn = "withdrawn"
	StatusExpired   = "expired"
	StatusRejected  = "rejected"
)

// TradeTransitions lists the allowed next states per side.
var TradeTransitions = map[string]map[string][]string{
	SideSeller: {
		StatusOffered:       {StatusCredited, StatusRefundDecided, StatusWithdrawn, StatusExpired, StatusRejected},
		StatusExpired:       {StatusCredited, StatusRefundDecided, StatusWithdrawn},
		StatusWithdrawn:     {StatusRefundDecided},
		StatusRejected:      {StatusRefundDecided},
		StatusCredited:      {},
		StatusRefundDecided: {},
	},
	SideBuyer: {
		StatusReceived:  {StatusAccepted, StatusWithdrawn, StatusExpired},
		StatusAccepted:  {StatusSettled, StatusRefunded},
		StatusSettled:   {},
		StatusRefunded:  {},
		StatusWithdrawn: {},
		StatusExpired:   {},
		StatusRejected:  {},
	},
}

// Side tells whose record this is.
func (t *Trade) Side() string {
	if t.ColonyID == t.SellerColonyID {
		return SideSeller
	}
	return SideBuyer
}

// InEscrow reports whether the colony that owns this record holds the payment:
// from the buyer's debit until the settlement or refund arrives.
func (t *Trade) InEscrow() bool { return t.Side() == SideBuyer && t.Status == StatusAccepted }

func TransitionAllowed(side, from, to string) bool {
	for _, n := range TradeTransitions[side][from] {
		if n == to {
			return true
		}
	}
	return false
}

// AdvanceTrade moves the record to `to` or returns a conflict error.
func AdvanceTrade(t *Trade, to string) error {
	if !TransitionAllowed(t.Side(), t.Status, to) {
		return Conflict(fmt.Sprintf("illegal %s trade transition %s -> %s", t.Side(), t.Status, to))
	}
	t.Status = to
	return nil
}

// TradeKey identifies one colony's record of a trade.
func TradeKey(colonyID, tradeID string) string { return colonyID + "/" + tradeID }

// Trade returns colonyID's own record of a trade, or nil.
func (s *AppState) Trade(colonyID, tradeID string) *Trade {
	return s.Trades[TradeKey(colonyID, tradeID)]
}

// AddTrade stores a record under its colony.
func (s *AppState) AddTrade(t *Trade) { s.Trades[TradeKey(t.ColonyID, t.ID)] = t }

// Amount limits. MaxAmount keeps a single price/mint far below int64 overflow.
const (
	MaxAmount int64 = 1_000_000_000_000
	// DefaultMintCap bounds the total supply a colony can mint when no explicit
	// cap is configured.
	DefaultMintCap int64 = 1_000_000_000_000_000
)

func ValidAmount(a int64) bool { return a > 0 && a <= MaxAmount }

func EffectiveMintCap(c *Colony) int64 {
	if c.MintCap > 0 {
		return c.MintCap
	}
	return DefaultMintCap
}

func AddChecked(a, b int64) (int64, error) {
	if (b > 0 && a > math.MaxInt64-b) || (b < 0 && a < math.MinInt64-b) {
		return 0, Conflict("amount overflow")
	}
	return a + b, nil
}

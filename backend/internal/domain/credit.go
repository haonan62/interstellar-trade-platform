package domain

// Debts between colonies. Crediting a seller creates local money against a claim
// on the buyer's colony, so each colony limits what a peer may owe it. Debts are
// paid outside the platform and recorded by the creditor, and statements show
// whether both sides have the same records. See docs/economy-design.md.

// Tally counts things of one kind and adds up their amounts.
type Tally struct {
	Count int64 `json:"count"`
	Sum   int64 `json:"sum"`
}

// Plus returns the tally with one more amount.
func (t Tally) Plus(amount int64) (Tally, error) {
	sum, err := AddChecked(t.Sum, amount)
	return Tally{Count: t.Count + 1, Sum: sum}, err
}

// PeerDealings is what a colony has recorded about one peer besides the sums in
// NetClaims and NetObligations. All of it only grows.
type PeerDealings struct {
	Claims      int64 `json:"claims"`      // number of trades in NetClaims
	Obligations int64 `json:"obligations"` // number of trades in NetObligations
	Received    Tally `json:"received"`    // the peer's payments, recorded here
	Made        Tally `json:"made"`        // own payments, as the peer reported them
	// Statement is the peer's latest one.
	Statement *PeerStatement `json:"statement,omitempty"`
}

type PeerStatement struct {
	StatementPayload
	ReceivedAt string `json:"received_at"`
}

// StatementPayload is everything the sender has recorded about the receiver.
type StatementPayload struct {
	Claims      Tally  `json:"claims"`      // the sender's sales that it credited
	Received    Tally  `json:"received"`    // the receiver's payments
	Obligations Tally  `json:"obligations"` // the receiver's sales that arrived settled
	Made        Tally  `json:"made"`        // the sender's payments, as reported to it
	CreditLimit *int64 `json:"credit_limit,omitempty"`
	StatedAt    string `json:"stated_at"`
}

const (
	PaymentPaid     = "paid"
	PaymentForgiven = "forgiven"
)

// PaymentPayload tells a debtor that the creditor recorded a payment.
type PaymentPayload struct {
	PaymentID  string `json:"payment_id"`
	Amount     int64  `json:"amount"`
	Kind       string `json:"kind"`
	Reference  string `json:"reference"`
	RecordedAt string `json:"recorded_at"`
}

// Dealings returns c's record of a peer for changing it.
func (c *Colony) Dealings(peerID string) *PeerDealings {
	if c.PeerDealings == nil {
		c.PeerDealings = map[string]*PeerDealings{}
	}
	d := c.PeerDealings[peerID]
	if d == nil {
		d = &PeerDealings{}
		c.PeerDealings[peerID] = d
	}
	return d
}

// Position is what a peer owes c after offsetting mutual debts and payments;
// negative when c owes the peer.
func (c *Colony) Position(peerID string) int64 {
	p := c.NetClaims[peerID] - c.NetObligations[peerID]
	if d := c.PeerDealings[peerID]; d != nil {
		p += d.Made.Sum - d.Received.Sum
	}
	return p
}

// AllowsCredit reports whether c may credit another amount against a peer. A
// peer without a limit was trusted before limits existed.
func (c *Colony) AllowsCredit(peerID string, amount int64) bool {
	limit, limited := c.CreditLimits[peerID]
	return !limited || amount <= limit-c.Position(peerID)
}

// Statement returns what c has recorded about a peer now.
func (c *Colony) Statement(peerID string) StatementPayload {
	p := StatementPayload{Claims: Tally{Sum: c.NetClaims[peerID]}, Obligations: Tally{Sum: c.NetObligations[peerID]}, StatedAt: NowUTC()}
	if d := c.PeerDealings[peerID]; d != nil {
		p.Claims.Count, p.Obligations.Count, p.Received, p.Made = d.Claims, d.Obligations, d.Received, d.Made
	}
	if limit, limited := c.CreditLimits[peerID]; limited {
		p.CreditLimit = &limit
	}
	return p
}

// How a peer's latest statement compares with c's records now.
const (
	StatementAgrees     = "agrees"
	StatementIncomplete = "incomplete" // messages are on their way, or came after it
	StatementDiffers    = "differs"
)

// CompareStatement returns "" if the peer sent none. A debtor learns of trades
// and payments only from the creditor, so it may know fewer, never more, and the
// sums of equally many are equal. An old statement can break the last rule for a
// while, when a later message was applied before a held one.
func (c *Colony) CompareStatement(peerID string) string {
	d := c.PeerDealings[peerID]
	if d == nil || d.Statement == nil {
		return ""
	}
	ours, theirs := c.Statement(peerID), d.Statement
	result := StatementAgrees
	for _, p := range []struct {
		ours, theirs Tally
		creditor     bool // c is the one who records these
	}{
		{ours.Claims, theirs.Obligations, true},
		{ours.Received, theirs.Made, true},
		{ours.Obligations, theirs.Claims, false},
		{ours.Made, theirs.Received, false},
	} {
		switch {
		case p.ours == p.theirs:
		case p.ours.Count == p.theirs.Count, p.creditor && p.theirs.Count > p.ours.Count:
			return StatementDiffers
		default:
			result = StatementIncomplete
		}
	}
	return result
}

// CountDealings sets the number of trades behind each claim and obligation from
// c's own trade records. It runs once, for data from before they were counted.
func CountDealings(s *AppState) {
	for _, t := range s.Trades {
		c := s.Colonies[t.ColonyID]
		switch {
		case c == nil:
		case t.Side() == SideSeller && t.Status == StatusCredited:
			c.Dealings(t.BuyerColonyID).Claims++
		case t.Side() == SideBuyer && t.Status == StatusSettled:
			c.Dealings(t.SellerColonyID).Obligations++
		}
	}
}

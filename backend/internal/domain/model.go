package domain

import "encoding/json"

type AppState struct {
	Meta     Meta                `json:"meta"`
	Colonies map[string]*Colony  `json:"colonies"`
	Users    map[string]*User    `json:"users"`
	Sessions map[string]*Session `json:"sessions"`
	// Trades holds each colony's own record of a trade, by TradeKey.
	Trades  map[string]*Trade  `json:"trades"`
	Bundles map[string]*Bundle `json:"bundles"`
	// PendingActions holds dual-control proposals awaiting a second admin.
	PendingActions map[string]*PendingAction `json:"pending_actions,omitempty"`
	// Counts is filled only by the PostgreSQL store for scoped reads (a scoped
	// state holds a subset of rows, so len(map) is not the real total).
	Counts *StateCounts `json:"-"`
	// BundleSummaries is filled only by the PostgreSQL store, so that listing
	// exports does not load every message.
	BundleSummaries []BundleSummary `json:"-"`
}

// StateCounts are database-side totals used by dashboard-style reads.
type StateCounts struct {
	Users, Colonies, Accounts, VisibleTrades int
	AccountsByColony                         map[string]int
	TradesByColony                           map[string]int
}

type Meta struct {
	CreatedAt string `json:"created_at"`
	UpdatedAt string `json:"updated_at"`
	// BooksVersion marks one-time corrections already applied to a state file
	// (PostgreSQL uses schema_migrations). See CurrentBooksVersion.
	BooksVersion int `json:"books_version,omitempty"`
}

// CurrentBooksVersion 1: an obligation is recorded by the buyer colony when it
// imports the settlement, not by the seller colony when it credits.
// 2: each colony has its own trade record instead of sharing one.
// 3: the trades behind claims and obligations are counted.
const CurrentBooksVersion = 3

type Colony struct {
	ID              string            `json:"id"`
	Name            string            `json:"name"`
	PublicKey       string            `json:"public_key"`
	PrivateKey      string            `json:"private_key"`
	CreatedAt       string            `json:"created_at"`
	TrustedColonies map[string]string `json:"trusted_colonies"`
	// RevokedColonies holds the keys of formerly trusted peers. No new trade can
	// start with them, but their messages about existing trades are still
	// imported so that money in flight is refunded instead of stranded.
	RevokedColonies map[string]string `json:"revoked_colonies,omitempty"`
	// PeerNames labels trusted peers, which may live on another server.
	PeerNames          map[string]string   `json:"peer_names,omitempty"`
	Accounts           map[string]*Account `json:"accounts"`
	ProcessedEnvelopes map[string]bool     `json:"processed_envelopes"`
	// Outbox holds messages until the peer confirms them. Arrivals are, per peer,
	// the latest messages that arrived, which every export confirms; ReceiptsDue
	// counts those that arrived since the last export.
	// ExportedUpTo is where an export too large for one bundle continues.
	Outbox       []*Envelope         `json:"outbox"`
	Arrivals     map[string][]string `json:"arrivals,omitempty"`
	ReceiptsDue  map[string]int      `json:"receipts_due,omitempty"`
	ExportedUpTo map[string]string   `json:"exported_up_to,omitempty"`
	// Held are verified messages that cannot be applied yet, see HeldMessage.
	Held          []*HeldMessage `json:"held,omitempty"`
	Ledger        []*LedgerEntry `json:"ledger"`
	NextLedgerSeq int64          `json:"next_ledger_seq"`
	// Assets are the kinds of goods in this colony's books, by Asset.Key. Stock is
	// what each user holds of them: user ID, then asset key.
	Assets map[string]*AssetType       `json:"assets,omitempty"`
	Stock  map[string]map[string]int64 `json:"stock,omitempty"`
	// LastLedgerHash lets appendLedger chain entries without holding the whole
	// ledger in memory (the PostgreSQL store never loads it).
	LastLedgerHash string `json:"last_ledger_hash,omitempty"`
	// NetClaims is what peers owe this colony (it credited their acceptances);
	// NetObligations is what it owes peers (settlements it has imported). Each
	// colony writes only its own.
	NetObligations map[string]int64 `json:"net_obligations"`
	NetClaims      map[string]int64 `json:"net_claims"`
	// CreditLimits is the highest Position allowed per peer, see AllowsCredit.
	CreditLimits map[string]int64         `json:"credit_limits,omitempty"`
	PeerDealings map[string]*PeerDealings `json:"peer_dealings,omitempty"`
	// Supply policy. MintCap==0 means DefaultMintCap.
	MintedTotal        int64 `json:"minted_total,omitempty"`
	MintCap            int64 `json:"mint_cap,omitempty"`
	RequireDualControl bool  `json:"require_dual_control,omitempty"`

	// Replacing keys: this colony's own, and those of its peers.
	PreviousKey *PreviousKey `json:"previous_key,omitempty"`
	// MissedKey names peers that may not have taken over the current key before
	// the one they knew was destroyed, and since when. Until they show that they
	// have, a key replaced later is not used for them: they may never have seen it.
	MissedKey  map[string]string    `json:"missed_key,omitempty"`
	FormerKeys []FormerKey          `json:"former_keys,omitempty"`
	PeerKeys   map[string]*PeerKeys `json:"peer_keys,omitempty"`
}

type Account struct {
	UserID   string `json:"user_id"`
	ColonyID string `json:"colony_id"`
	Balance  int64  `json:"balance"`
}

type User struct {
	ID           string   `json:"id"`
	Username     string   `json:"username"`
	DisplayName  string   `json:"display_name"`
	ColonyID     string   `json:"colony_id"`
	Roles        []string `json:"roles"`
	PasswordSalt string   `json:"password_salt"`
	PasswordHash string   `json:"password_hash"`
	PublicKey    string   `json:"public_key"`
	PrivateKey   string   `json:"private_key"`
	CreatedAt    string   `json:"created_at"`
	Active       bool     `json:"active"`

	// Phase 4 (all optional: documents written before it load unchanged).
	FailedLogins      int    `json:"failed_logins,omitempty"`
	LockedUntil       string `json:"locked_until,omitempty"`
	MFAEnabled        bool   `json:"mfa_enabled,omitempty"`
	MFASecret         string `json:"mfa_secret,omitempty"`         // base32 TOTP secret
	MFAPendingSecret  string `json:"mfa_pending_secret,omitempty"` // enrolment not yet confirmed
	MFALastStep       int64  `json:"mfa_last_step,omitempty"`      // last accepted TOTP step (replay guard)
	ResetTokenHash    string `json:"reset_token_hash,omitempty"`   // sha256 of the one-time reset secret
	ResetExpiresAt    string `json:"reset_expires_at,omitempty"`
	PasswordChangedAt string `json:"password_changed_at,omitempty"`

	// Devices hold the keys the user signs with. While there never was one, the
	// server signs with PrivateKey.
	Devices []*Device `json:"devices,omitempty"`
}

type Session struct {
	Token      string `json:"token"`
	UserID     string `json:"user_id"`
	CreatedAt  string `json:"created_at"`
	ExpiresAt  string `json:"expires_at"`
	LastSeenAt string `json:"last_seen_at"`
}

// Trade is ONE colony's record of a trade; the other side has its own. Names of
// the other side come from its messages, because its users are not known here.
type Trade struct {
	ID                   string `json:"id"`
	ColonyID             string `json:"colony_id"` // whose record this is
	Asset                string `json:"asset"`     // for goods from stock, Goods.Label
	Price                int64  `json:"price"`
	SellerUserID         string `json:"seller_user_id"`
	BuyerUserID          string `json:"buyer_user_id"` // empty until known if the offer went to a username
	SellerColonyID       string `json:"seller_colony_id"`
	BuyerColonyID        string `json:"buyer_colony_id"`
	SellerName           string `json:"seller_name,omitempty"`
	BuyerName            string `json:"buyer_name,omitempty"`
	BuyerUsername        string `json:"buyer_username,omitempty"`
	SellerColonyName     string `json:"seller_colony_name,omitempty"`
	BuyerColonyName      string `json:"buyer_colony_name,omitempty"`
	Status               string `json:"status"`
	OfferEnvelopeID      string `json:"offer_envelope_id,omitempty"`
	AcceptanceEnvelopeID string `json:"acceptance_envelope_id,omitempty"`
	SettlementEnvelopeID string `json:"settlement_envelope_id,omitempty"`
	SellerSignature      string `json:"seller_signature,omitempty"`
	BuyerSignature       string `json:"buyer_signature,omitempty"`
	// What the two users signed, kept as evidence. Trades from before signed texts
	// have only the signatures above.
	SignedOffer      *SignedText `json:"signed_offer,omitempty"`
	SignedAcceptance *SignedText `json:"signed_acceptance,omitempty"`
	CreatedAt        string      `json:"created_at"`
	AcceptedAt       string      `json:"accepted_at,omitempty"`
	SettledAt        string      `json:"settled_at,omitempty"`
	CompletedAt      string      `json:"completed_at,omitempty"`
	ExpiresAt        string      `json:"expires_at,omitempty"`
	SettleBy         string      `json:"settle_by,omitempty"`
	RefundedAt       string      `json:"refunded_at,omitempty"`
	CancelEnvelopeID string      `json:"cancel_envelope_id,omitempty"`
	RefundEnvelopeID string      `json:"refund_envelope_id,omitempty"`
	Reason           string      `json:"reason,omitempty"` // why it was refunded or rejected
	// ForceRefundedAt: the buyer got new money while the payment stays in
	// escrow. A refund that arrives later cancels that mint.
	ForceRefundedAt string `json:"force_refunded_at,omitempty"`
	// Goods is what is sold from the seller's stock; nil for an unlisted item.
	// GoodsLocked: the seller's colony has taken them out of the seller's holding
	// and keeps them until the trade is decided. Only in the seller's record.
	Goods       *Goods `json:"goods,omitempty"`
	GoodsLocked bool   `json:"goods_locked,omitempty"`
}

// HeldMessage is a verified message that does not fit this colony's records,
// usually because an earlier message is missing. It is retried when a message
// about the same trade arrives, or by an administrator.
type HeldMessage struct {
	Envelope *Envelope `json:"envelope"`
	TradeID  string    `json:"trade_id"`
	Reason   string    `json:"reason"`
	HeldAt   string    `json:"held_at"`
}

type LedgerEntry struct {
	Seq         int64           `json:"seq"`
	ColonyID    string          `json:"colony_id"`
	Time        string          `json:"time"`
	Type        string          `json:"type"`
	ActorUserID string          `json:"actor_user_id,omitempty"`
	Payload     json.RawMessage `json:"payload"`
	PrevHash    string          `json:"prev_hash"`
	Hash        string          `json:"hash"`
}

type Envelope struct {
	ID              string          `json:"id"`
	Type            string          `json:"type"`
	FromColonyID    string          `json:"from_colony_id"`
	ToColonyID      string          `json:"to_colony_id"`
	Payload         json.RawMessage `json:"payload"`
	ColonySignature string          `json:"colony_signature"`
	CreatedAt       string          `json:"created_at"`
}

type Bundle struct {
	ID           string      `json:"id"`
	FromColonyID string      `json:"from_colony_id"`
	ToColonyID   string      `json:"to_colony_id"`
	ExportedAt   string      `json:"exported_at"`
	Messages     []*Envelope `json:"messages"`
	Receipt      *Receipt    `json:"receipt,omitempty"`
}

// Receipt confirms messages from ToColonyID that arrived at FromColonyID.
type Receipt struct {
	FromColonyID    string   `json:"from_colony_id"`
	ToColonyID      string   `json:"to_colony_id"`
	EnvelopeIDs     []string `json:"envelope_ids"`
	IssuedAt        string   `json:"issued_at"`
	ColonySignature string   `json:"colony_signature"`
}

// ReceiptSignable names its type so that no other signed message can pass as a
// receipt.
type ReceiptSignable struct {
	Type         string   `json:"type"`
	FromColonyID string   `json:"from_colony_id"`
	ToColonyID   string   `json:"to_colony_id"`
	EnvelopeIDs  []string `json:"envelope_ids"`
	IssuedAt     string   `json:"issued_at"`
}

func (r *Receipt) Signable() ReceiptSignable {
	return ReceiptSignable{Type: "receipt", FromColonyID: r.FromColonyID, ToColonyID: r.ToColonyID, EnvelopeIDs: r.EnvelopeIDs, IssuedAt: r.IssuedAt}
}

// DeliveryStatus is what is still open on one route.
type DeliveryStatus struct {
	PeerColonyID string `json:"peer_colony_id"`
	PeerName     string `json:"peer_name"`
	// Unconfirmed messages are exported again until the peer confirms them.
	Unconfirmed     int    `json:"unconfirmed"`
	OldestCreatedAt string `json:"oldest_created_at,omitempty"`
	// ReceiptsDue counts arrivals the next export will confirm.
	ReceiptsDue int `json:"receipts_due"`
}

// BundleSummary describes an exported bundle without its messages.
type BundleSummary struct {
	ID           string `json:"id"`
	FromColonyID string `json:"from_colony_id"`
	ToColonyID   string `json:"to_colony_id"`
	ExportedAt   string `json:"exported_at"`
	MessageCount int    `json:"message_count"`
}

type OfferUserSignable struct {
	TradeID        string `json:"trade_id"`
	Asset          string `json:"asset"`
	Price          int64  `json:"price"`
	SellerUserID   string `json:"seller_user_id"`
	SellerColonyID string `json:"seller_colony_id"`
	BuyerUserID    string `json:"buyer_user_id"`
	BuyerColonyID  string `json:"buyer_colony_id"`
	CreatedAt      string `json:"created_at"`
	// omitempty keeps signatures of pre-expiry offers byte-identical.
	ExpiresAt     string `json:"expires_at,omitempty"`
	SettleBy      string `json:"settle_by,omitempty"`
	BuyerUsername string `json:"buyer_username,omitempty"`
}

// OfferPayload is sent as trade ID, names and Signed; the other fields are read
// from the signed text. Older messages have them in the payload instead, with
// SellerSignature over an OfferUserSignable. The same goes for AcceptancePayload
// and CancelPayload.
type OfferPayload struct {
	TradeID         string `json:"trade_id"`
	Asset           string `json:"asset,omitempty"`
	Price           int64  `json:"price,omitempty"`
	SellerUserID    string `json:"seller_user_id,omitempty"`
	SellerName      string `json:"seller_name,omitempty"`
	SellerColonyID  string `json:"seller_colony_id,omitempty"`
	BuyerUserID     string `json:"buyer_user_id,omitempty"`
	BuyerName       string `json:"buyer_name,omitempty"`
	BuyerColonyID   string `json:"buyer_colony_id,omitempty"`
	CreatedAt       string `json:"created_at,omitempty"`
	ExpiresAt       string `json:"expires_at,omitempty"`
	SellerSignature string `json:"seller_signature,omitempty"`
	// SellerPublicKey lets the buyer colony check the signature; the seller
	// colony vouches for it by signing the envelope. Empty in older messages.
	SellerPublicKey string `json:"seller_public_key,omitempty"`
	// SettleBy is until when an acceptance signed in time is still credited.
	SettleBy string `json:"settle_by,omitempty"`
	// BuyerUsername addresses a buyer the seller colony does not know; then
	// BuyerUserID is empty and the buyer colony looks the name up.
	BuyerUsername string      `json:"buyer_username,omitempty"`
	Signed        *SignedText `json:"signed,omitempty"`
	// Goods are read from the signed text and from nowhere else.
	Goods *Goods `json:"-"`
}

// OfferWithdrawnPayload tells the buyer colony that the seller withdrew.
type OfferWithdrawnPayload struct {
	TradeID        string `json:"trade_id"`
	SellerColonyID string `json:"seller_colony_id"`
	BuyerColonyID  string `json:"buyer_colony_id"`
	WithdrawnAt    string `json:"withdrawn_at"`
}

// OfferRejectedPayload answers an offer whose buyer is not an active user of
// the buyer colony.
type OfferRejectedPayload struct {
	TradeID        string `json:"trade_id"`
	SellerColonyID string `json:"seller_colony_id"`
	BuyerColonyID  string `json:"buyer_colony_id"`
	Reason         string `json:"reason"`
	RejectedAt     string `json:"rejected_at"`
}

type AcceptanceUserSignable struct {
	TradeID       string `json:"trade_id"`
	BuyerUserID   string `json:"buyer_user_id"`
	BuyerColonyID string `json:"buyer_colony_id"`
	DebitAmount   int64  `json:"debit_amount"`
	AcceptedAt    string `json:"accepted_at"`
}

type AcceptancePayload struct {
	TradeID        string      `json:"trade_id"`
	BuyerUserID    string      `json:"buyer_user_id,omitempty"`
	BuyerColonyID  string      `json:"buyer_colony_id,omitempty"`
	DebitAmount    int64       `json:"debit_amount,omitempty"`
	AcceptedAt     string      `json:"accepted_at,omitempty"`
	BuyerSignature string      `json:"buyer_signature,omitempty"`
	BuyerPublicKey string      `json:"buyer_public_key,omitempty"` // see OfferPayload.SellerPublicKey
	BuyerName      string      `json:"buyer_name,omitempty"`
	OfferSHA256    string      `json:"offer_sha256,omitempty"` // SHA256 of the signed offer
	SellerColonyID string      `json:"seller_colony_id,omitempty"`
	Signed         *SignedText `json:"signed,omitempty"`
}

type SettlementPayload struct {
	TradeID            string `json:"trade_id"`
	SellerUserID       string `json:"seller_user_id"`
	SellerColonyID     string `json:"seller_colony_id"`
	CreditAmount       int64  `json:"credit_amount"`
	AcceptedFromColony string `json:"accepted_from_colony"`
	SettledAt          string `json:"settled_at"`
}

// CancelUserSignable / CancelPayload: the buyer asks the seller colony to refund
// an acceptance it has not yet credited (envelope type "cancel_request").
type CancelUserSignable struct {
	TradeID       string `json:"trade_id"`
	BuyerUserID   string `json:"buyer_user_id"`
	BuyerColonyID string `json:"buyer_colony_id"`
	RequestedAt   string `json:"requested_at"`
}

type CancelPayload struct {
	TradeID        string      `json:"trade_id"`
	BuyerUserID    string      `json:"buyer_user_id,omitempty"`
	BuyerColonyID  string      `json:"buyer_colony_id,omitempty"`
	RequestedAt    string      `json:"requested_at,omitempty"`
	BuyerSignature string      `json:"buyer_signature,omitempty"`
	BuyerPublicKey string      `json:"buyer_public_key,omitempty"` // see OfferPayload.SellerPublicKey
	SellerColonyID string      `json:"seller_colony_id,omitempty"`
	Signed         *SignedText `json:"signed,omitempty"`
}

// RefundPayload is the seller colony's authoritative decision that it did NOT
// credit the seller and the buyer must be refunded (envelope type "refund").
type RefundPayload struct {
	TradeID        string `json:"trade_id"`
	BuyerUserID    string `json:"buyer_user_id"`
	BuyerColonyID  string `json:"buyer_colony_id"`
	SellerColonyID string `json:"seller_colony_id"`
	RefundAmount   int64  `json:"refund_amount"`
	Reason         string `json:"reason"`
	DecidedAt      string `json:"decided_at"`
}

// PendingAction is a dual-control proposal: a different admin must approve it.
type PendingAction struct {
	ID          string `json:"id"`
	Type        string `json:"type"` // mint | force_refund | policy | credit_limit | payment | stock_add | stock_remove | stock_assign
	ColonyID    string `json:"colony_id"`
	UserID      string `json:"user_id,omitempty"`
	TradeID     string `json:"trade_id,omitempty"`
	Amount      int64  `json:"amount,omitempty"`
	MintCap     *int64 `json:"mint_cap,omitempty"`
	RequireDual *bool  `json:"require_dual_control,omitempty"`
	// A higher credit limit for a peer. PreviousLimit is what the proposer saw.
	PeerColonyID  string `json:"peer_colony_id,omitempty"`
	CreditLimit   *int64 `json:"credit_limit,omitempty"`
	PreviousLimit *int64 `json:"previous_limit,omitempty"`
	// A payment by a peer, see Amount and PeerColonyID.
	PaymentKind string `json:"payment_kind,omitempty"`
	Reference   string `json:"reference,omitempty"`
	// Goods to add, remove or assign for UserID: Amount is the quantity, Reference the reason.
	Asset      *Asset `json:"asset,omitempty"`
	ProposedBy string `json:"proposed_by"`
	ProposedAt string `json:"proposed_at"`
	ExpiresAt  string `json:"expires_at"`
	Status     string `json:"status"` // pending | approved | rejected
	DecidedBy  string `json:"decided_by,omitempty"`
	DecidedAt  string `json:"decided_at,omitempty"`
}

type EnvelopeSignable struct {
	ID           string          `json:"id"`
	Type         string          `json:"type"`
	FromColonyID string          `json:"from_colony_id"`
	ToColonyID   string          `json:"to_colony_id"`
	Payload      json.RawMessage `json:"payload"`
	CreatedAt    string          `json:"created_at"`
}

type Dashboard struct {
	User            UserView        `json:"user"`
	Counts          DashboardCounts `json:"counts"`
	ColonySummaries []ColonySummary `json:"colony_summaries"`
	RecentTrades    []TradeView     `json:"recent_trades"`
}

type DashboardCounts struct {
	Colonies int `json:"colonies"`
	Users    int `json:"users"`
	Trades   int `json:"trades"`
	Accounts int `json:"accounts"`
}

type ColonySummary struct {
	Colony         ColonyView `json:"colony"`
	Accounts       int        `json:"accounts"`
	TradesInvolved int        `json:"trades_involved"`
}

type UserView struct {
	ID          string   `json:"id"`
	Username    string   `json:"username"`
	DisplayName string   `json:"display_name"`
	ColonyID    string   `json:"colony_id"`
	Roles       []string `json:"roles"`
	CreatedAt   string   `json:"created_at"`
	Active      bool     `json:"active"`
	MFAEnabled  bool     `json:"mfa_enabled,omitempty"`
	// SignsOnDevice: the server no longer signs for this user.
	SignsOnDevice bool `json:"signs_on_device,omitempty"`
}

// StatementView is a peer's latest statement, compared with this colony's records.
type StatementView struct {
	PeerStatement
	Ours   StatementPayload `json:"ours"`
	Result string           `json:"result"`
}

type ColonyView struct {
	// CardOnly: the caller belongs to another colony and sees only the card.
	CardOnly        bool              `json:"card_only,omitempty"`
	ID              string            `json:"id"`
	Name            string            `json:"name"`
	PublicKey       string            `json:"public_key"`
	CreatedAt       string            `json:"created_at"`
	Fingerprint     string            `json:"fingerprint"`
	TrustedColonies map[string]string `json:"trusted_colonies"`
	PeerNames       map[string]string `json:"peer_names"`
	NetObligations  map[string]int64  `json:"net_obligations"`
	NetClaims       map[string]int64  `json:"net_claims"`
	// Positions is what each peer owes after offsetting debts and payments. A trusted
	// peer missing in CreditLimits has no limit yet.
	Positions    map[string]int64 `json:"positions"`
	CreditLimits map[string]int64 `json:"credit_limits"`
	// Statements are the latest ones from peers.
	Statements         map[string]StatementView `json:"statements,omitempty"`
	MintCap            int64                    `json:"mint_cap"`
	MintedTotal        int64                    `json:"minted_total"`
	RequireDualControl bool                     `json:"require_dual_control"`
	// ConfirmKey belongs to the card, see ColonyCard.
	ConfirmKey bool `json:"confirm_key,omitempty"`
	// OldKeyPeers have not confirmed this colony's new key.
	OldKeyPeers []string `json:"old_key_peers,omitempty"`
	// AnnouncedKeys are the cards of peers whose new key waits for confirmation.
	AnnouncedKeys []ColonyCard `json:"announced_keys,omitempty"`
}

type AccountView struct {
	UserID      string `json:"user_id"`
	Username    string `json:"username"`
	DisplayName string `json:"display_name"`
	ColonyID    string `json:"colony_id"`
	ColonyName  string `json:"colony_name"`
	Balance     int64  `json:"balance"`
}

// AssetView is an asset type in the books of one colony.
type AssetView struct {
	ColonyID   string `json:"colony_id"`
	ColonyName string `json:"colony_name"`
	Asset
	OriginName string `json:"origin_name"`
	Added      int64  `json:"added"`
	Removed    int64  `json:"removed"`
	Received   int64  `json:"received"`
	Sent       int64  `json:"sent"`
	// InStock is all there is in the colony, with what is locked for offers and
	// what the colony itself holds.
	InStock    int64 `json:"in_stock"`
	Locked     int64 `json:"locked"`
	ColonyHeld int64 `json:"colony_held"`
}

// StockView is what one user holds of an asset.
type StockView struct {
	ColonyID    string `json:"colony_id"`
	ColonyName  string `json:"colony_name"`
	UserID      string `json:"user_id"`
	Username    string `json:"username"`
	DisplayName string `json:"display_name"`
	Asset
	OriginName string `json:"origin_name"`
	Quantity   int64  `json:"quantity"`
}

type StockList struct {
	Assets   []AssetView `json:"assets"`
	Holdings []StockView `json:"holdings"`
}

type TradeView struct {
	ID                   string `json:"id"`
	ColonyID             string `json:"colony_id"` // whose record this is
	Side                 string `json:"side"`      // seller | buyer
	Asset                string `json:"asset"`
	Price                int64  `json:"price"`
	SellerUserID         string `json:"seller_user_id"`
	SellerName           string `json:"seller_name"`
	SellerColonyID       string `json:"seller_colony_id"`
	SellerColonyName     string `json:"seller_colony_name"`
	BuyerUserID          string `json:"buyer_user_id"`
	BuyerName            string `json:"buyer_name"`
	BuyerColonyID        string `json:"buyer_colony_id"`
	BuyerColonyName      string `json:"buyer_colony_name"`
	Status               string `json:"status"`
	CreatedAt            string `json:"created_at"`
	AcceptedAt           string `json:"accepted_at,omitempty"`
	SettledAt            string `json:"settled_at,omitempty"`
	CompletedAt          string `json:"completed_at,omitempty"`
	OfferEnvelopeID      string `json:"offer_envelope_id,omitempty"`
	AcceptanceEnvelopeID string `json:"acceptance_envelope_id,omitempty"`
	SettlementEnvelopeID string `json:"settlement_envelope_id,omitempty"`
	ExpiresAt            string `json:"expires_at,omitempty"`
	SettleBy             string `json:"settle_by,omitempty"`
	RefundedAt           string `json:"refunded_at,omitempty"`
	ForceRefundedAt      string `json:"force_refunded_at,omitempty"`
	Reason               string `json:"reason,omitempty"`
	// Goods from stock; empty for an unlisted item, which nobody keeps books of.
	Goods       *GoodsView `json:"goods,omitempty"`
	GoodsLocked bool       `json:"goods_locked,omitempty"`
	// What the users signed; only when a single trade is requested.
	SignedOffer      *SignedText    `json:"signed_offer,omitempty"`
	SignedAcceptance *SignedText    `json:"signed_acceptance,omitempty"`
	CreditWarning    *CreditWarning `json:"credit_warning,omitempty"`
}

type GoodsView struct {
	Goods
	OriginName string `json:"origin_name"` // empty if neither party's colony
}

// CreditWarning: with this trade, the buyer's colony would owe the seller's more
// than the limit it last stated. Owed includes payments in escrow, not the trade.
type CreditWarning struct {
	Limit    int64  `json:"limit"`
	Owed     int64  `json:"owed"`
	StatedAt string `json:"stated_at"`
}

type AuthResponse struct {
	Token string   `json:"token"`
	User  UserView `json:"user"`
}

// Ledger page sizes. A missing/zero limit used to mean "everything"; it now
// means DefaultLedgerLimit so one request cannot copy an unbounded ledger.
const (
	DefaultLedgerLimit = 200
	MaxLedgerLimit     = 1000
)

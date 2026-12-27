package service

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"sort"
	"strings"
	"sync/atomic"
	"time"

	"interstellar-trade-platform/backend/internal/domain"
	"interstellar-trade-platform/backend/internal/storage"
)

type Service struct {
	store         *storage.Store
	lastIntegrity atomic.Pointer[domain.IntegrityReport]
}

func NewService(store *storage.Store) *Service { return &Service{store: store} }

// Store is the backing store; tests use it to inspect and corrupt state.
func (s *Service) Store() *storage.Store { return s.store }

// Ready reports whether the backing store answers (used by /api/v1/readyz).
func (s *Service) Ready(ctx context.Context) error { return s.store.Ping(ctx) }

type BootstrapRequest struct {
	Username    string `json:"username"`
	DisplayName string `json:"display_name"`
	Password    string `json:"password"`
}
type LoginRequest struct {
	Username string `json:"username"`
	Password string `json:"password"`
	TOTPCode string `json:"totp_code,omitempty"` // required once the account has MFA enabled
}
type CreateColonyRequest struct {
	Name string `json:"name"`
}
type TrustPeerRequest struct {
	// PeerColonyID names a colony on this server. For any other, give its card.
	PeerColonyID string             `json:"peer_colony_id"`
	Card         *domain.ColonyCard `json:"card,omitempty"`
	// ReplaceKey: the peer is trusted already and this is its new key. The old one
	// is refused from now on, unless the card asks for a confirmation.
	ReplaceKey bool `json:"replace_key,omitempty"`
	// CreditLimit is what the peer may owe this colony; required for a new link.
	CreditLimit *int64 `json:"credit_limit,omitempty"`
}
type RevokeTrustRequest struct {
	PeerColonyID string `json:"peer_colony_id"`
	// KeyStolen: accept nothing more that is signed with the peer's key, not even
	// for trades in progress, until its new card is trusted.
	KeyStolen bool `json:"key_stolen,omitempty"`
}
type CreateUserRequest struct {
	Username    string   `json:"username"`
	DisplayName string   `json:"display_name"`
	Password    string   `json:"password"`
	ColonyID    string   `json:"colony_id"`
	Roles       []string `json:"roles"`
}
type MintRequest struct {
	ColonyID string `json:"colony_id"`
	UserID   string `json:"user_id"`
	Amount   int64  `json:"amount"`
}
type GoodsRequest struct {
	// OriginColonyID is by default the seller's colony.
	OriginColonyID string `json:"origin_colony_id,omitempty"`
	Code           string `json:"code"`
	Quantity       int64  `json:"quantity"`
}
type CreateOfferRequest struct {
	SellerUserID string `json:"seller_user_id"`
	// The buyer: username@colony, or the ID of a user on this server.
	BuyerAddress string `json:"buyer_address,omitempty"`
	BuyerUserID  string `json:"buyer_user_id,omitempty"`
	// What is sold: a free description of an unlisted item, or goods from the
	// seller's stock.
	Asset string        `json:"asset,omitempty"`
	Goods *GoodsRequest `json:"goods,omitempty"`
	Price int64         `json:"price"`
	// TTLSeconds optionally overrides the default 7-day offer lifetime.
	TTLSeconds int64 `json:"ttl_seconds,omitempty"`
	// SettleWithinSeconds overrides how long after the offer's expiry a timely
	// acceptance is still credited (default 30 days).
	SettleWithinSeconds int64 `json:"settle_within_seconds,omitempty"`

	// Signed is the offer signed on the seller's device. It replaces all of the
	// fields above. DraftOffer returns the text for them.
	Signed *domain.SignedText `json:"signed,omitempty"`
}
type ExportBundleRequest struct {
	ColonyID   string `json:"colony_id"`
	ToColonyID string `json:"to_colony_id"`
}

// ExportBundleResult is one bundle plus the number of messages for the same
// destination that did not fit and are still waiting in the outbox.
type ExportBundleResult struct {
	Bundle    domain.Bundle
	Remaining int
}
type ImportBundleRequest struct {
	ColonyID string        `json:"colony_id"`
	Bundle   domain.Bundle `json:"bundle"`
}
type ImportBundleResult struct {
	BundleID          string `json:"bundle_id"`
	ImportedCount     int    `json:"imported_count"`
	SkippedDuplicates int    `json:"skipped_duplicates"`
	// RefusedOffers counts offers from a peer whose trust was revoked.
	RefusedOffers int `json:"refused_offers"`
	// Held counts messages kept for later because they do not fit this colony's
	// records yet.
	Held int `json:"held"`
	// Confirmed counts this colony's messages that the peer has now confirmed.
	Confirmed       int                `json:"confirmed"`
	GeneratedOutbox int                `json:"generated_outbox"`
	ProcessedTypes  []string           `json:"processed_types"`
	Trades          []domain.TradeView `json:"trades"`
}

func NormalizeUsername(username string) string { return strings.ToLower(strings.TrimSpace(username)) }
func containsRole(roles []string, role string) bool {
	for _, r := range roles {
		if r == role {
			return true
		}
	}
	return false
}
func canManageColony(actor *domain.User, colonyID string) bool {
	return actor != nil && (domain.HasRole(actor, "super_admin") || (actor.ColonyID == colonyID && domain.HasRole(actor, "colony_admin")))
}
func canRelay(actor *domain.User, colonyID string) bool {
	return actor != nil && (domain.HasRole(actor, "super_admin") || (actor.ColonyID == colonyID && (domain.HasRole(actor, "colony_admin") || domain.HasRole(actor, "relay_operator"))))
}

// requireTrust fails unless c trusts peerID. A colony checks only its own list,
// because it cannot know its peer's. That is enough to keep money safe: a seller
// colony trusts the buyer's colony when it makes an offer, and if it has revoked
// that trust since, it refunds the acceptance and the refund is still imported.
func requireTrust(c *domain.Colony, peerID string) error {
	if c.TrustedColonies[peerID] == "" {
		return domain.Conflict(c.Name + " does not trust the other colony; trust it before trading")
	}
	return nil
}

// peerKey returns the key c holds for a peer. Messages from a revoked peer are
// still verified, so that trades in progress can finish.
func peerKey(c *domain.Colony, peerID string) (key string, trusted bool) {
	if key = c.TrustedColonies[peerID]; key != "" {
		return key, true
	}
	return c.RevokedColonies[peerID], false
}

// verifyPeerUser checks the signature of a peer's user. The peer colony vouches
// for the user's key by signing the message that carries it, so this proves
// nothing beyond the colony's own signature; it does catch mistakes and keeps
// evidence. A signed text is checked as it is; older messages have a signature
// over JSON that is rebuilt from the payload (signable). Messages from before keys
// were included pass on the colony's signature, which the caller has checked: a
// buyer may already have been debited for one.
func verifyPeerUser(state *domain.AppState, userID, peerID string, signed *domain.SignedText, keyInMessage string, signable any, signature string) error {
	if userID == "" {
		return domain.BadRequest("message does not name the user")
	}
	if u := state.Users[userID]; u != nil && u.ColonyID != peerID {
		return domain.BadRequest("user does not belong to the source colony")
	}
	if signed != nil {
		if err := signed.Verify(); err != nil {
			return domain.BadRequest("invalid user signature")
		}
		return nil
	}
	if keyInMessage == "" {
		return nil
	}
	if err := domain.VerifyWithPublicKey(keyInMessage, signable, signature); err != nil {
		return domain.BadRequest("invalid user signature")
	}
	return nil
}

func userExistsByUsername(state *domain.AppState, username string) bool {
	return findUserByUsername(state, username) != nil
}
func findUserByUsername(state *domain.AppState, username string) *domain.User {
	for _, u := range state.Users {
		if strings.EqualFold(u.Username, username) {
			return u
		}
	}
	return nil
}

func actorFromToken(state *domain.AppState, token string) (*domain.User, error) {
	user, err := actorFromTokenNoMFA(state, token)
	if err != nil {
		return nil, err
	}
	// When the deployment requires admin MFA, an admin without it is limited
	// to the enrolment endpoints (which use actorFromTokenNoMFA).
	if domain.AdminMFARequired.Load() && domain.IsAdminUser(user) && !user.MFAEnabled {
		return nil, &domain.AppError{Status: 403, Code: "mfa_enrollment_required", Message: "administrators must enable MFA before using the API"}
	}
	return user, nil
}

func actorFromTokenNoMFA(state *domain.AppState, token string) (*domain.User, error) {
	if token == "" {
		return nil, domain.Unauthorized("missing bearer token")
	}
	sess, ok := state.Sessions[token]
	if !ok {
		return nil, domain.Unauthorized("invalid session")
	}
	expiresAt, err := time.Parse(time.RFC3339, sess.ExpiresAt)
	if err != nil || time.Now().UTC().After(expiresAt) {
		return nil, domain.Unauthorized("session expired")
	}
	user := state.Users[sess.UserID]
	if user == nil || !user.Active {
		return nil, domain.Unauthorized("user not found")
	}
	return user, nil
}

// MaxSessionsPerUser bounds session growth; the oldest sessions are evicted.
const MaxSessionsPerUser = 10

// pruneSessions drops expired sessions and enforces the per-user cap. Sessions
// use the real clock (not nowFn): they are an operational concern, not trade
// logic.
func pruneSessions(state *domain.AppState, userID string, keep int) {
	now := time.Now().UTC()
	var mine []*domain.Session
	for tok, sess := range state.Sessions {
		exp, err := time.Parse(time.RFC3339, sess.ExpiresAt)
		if err != nil || now.After(exp) {
			delete(state.Sessions, tok)
			continue
		}
		if sess.UserID == userID {
			mine = append(mine, sess)
		}
	}
	if len(mine) <= keep {
		return
	}
	sort.Slice(mine, func(i, j int) bool { return mine[i].CreatedAt < mine[j].CreatedAt })
	for _, sess := range mine[:len(mine)-keep] {
		delete(state.Sessions, sess.Token)
	}
}

func createSessionForUser(state *domain.AppState, user *domain.User) (domain.AuthResponse, error) {
	token, err := domain.RandomBase64URL(32)
	if err != nil {
		return domain.AuthResponse{}, domain.InternalErr(err.Error())
	}
	pruneSessions(state, user.ID, MaxSessionsPerUser-1) // room for the new one
	now := time.Now().UTC()
	state.Sessions[token] = &domain.Session{Token: token, UserID: user.ID, CreatedAt: now.Format(time.RFC3339Nano), ExpiresAt: now.Add(domain.SessionTTL).Format(time.RFC3339), LastSeenAt: now.Format(time.RFC3339)}
	return domain.AuthResponse{Token: token, User: toUserView(user)}, nil
}

// newUser builds a user from an already-computed password hash: hashing must
// happen before the store lock is taken (see hashPasswordArgon2id).
func newUser(username, displayName, passwordHash, colonyID string, roles []string) (*domain.User, error) {
	id, err := domain.NewID("usr")
	if err != nil {
		return nil, domain.InternalErr(err.Error())
	}
	pub, priv, err := generateEd25519Keypair()
	if err != nil {
		return nil, domain.InternalErr(err.Error())
	}
	u := &domain.User{ID: id, Username: username, DisplayName: displayName, ColonyID: colonyID, Roles: roles, PasswordHash: passwordHash, PublicKey: pub, CreatedAt: domain.NowUTC(), Active: true}
	if u.PrivateKey, err = domain.SealKey(u.KeyOwner(), priv); err != nil {
		return nil, domain.InternalErr(err.Error())
	}
	return u, nil
}
func generateEd25519Keypair() (string, string, error) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return "", "", err
	}
	return base64.StdEncoding.EncodeToString(pub), base64.StdEncoding.EncodeToString(priv), nil
}
func appendLedger(colony *domain.Colony, typ, actorUserID string, payload any) error {
	raw, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	colony.NextLedgerSeq++
	prevHash := colony.LastLedgerHash
	if n := len(colony.Ledger); prevHash == "" && n > 0 { // state written before LastLedgerHash existed
		prevHash = colony.Ledger[n-1].Hash
	}
	entry := &domain.LedgerEntry{Seq: colony.NextLedgerSeq, ColonyID: colony.ID, Time: domain.NowUTC(), Type: typ, ActorUserID: actorUserID, Payload: raw, PrevHash: prevHash}
	entry.Hash = domain.HashLedgerEntry(entry.Seq, entry.ColonyID, entry.Time, entry.Type, entry.ActorUserID, entry.Payload, entry.PrevHash)
	colony.Ledger = append(colony.Ledger, entry)
	colony.LastLedgerHash = entry.Hash
	return nil
}

// peerName is what c calls a peer, from the card it trusted.
func peerName(c *domain.Colony, peerID string) string {
	if n := c.PeerNames[peerID]; n != "" {
		return n
	}
	return peerID
}

// newEnvelope builds a signed message from c. The caller queues it.
func newEnvelope(c *domain.Colony, typ, toColonyID string, payload any, createdAt string) (*domain.Envelope, error) {
	id, err := domain.NewID("env")
	if err != nil {
		return nil, domain.InternalErr(err.Error())
	}
	env := &domain.Envelope{ID: id, Type: typ, FromColonyID: c.ID, ToColonyID: toColonyID, Payload: domain.MustJSON(payload), CreatedAt: createdAt}
	if env.ColonySignature, err = SignEnvelope(c, env); err != nil {
		return nil, domain.InternalErr(err.Error())
	}
	return env, nil
}

// signAgain signs copies of messages with the key the peer knows now. It may have
// changed since they were written.
func signAgain(c *domain.Colony, messages []*domain.Envelope) ([]*domain.Envelope, error) {
	out := make([]*domain.Envelope, 0, len(messages))
	for _, m := range messages {
		env := *m
		var err error
		if env.ColonySignature, err = SignEnvelope(c, &env); err != nil {
			return nil, domain.InternalErr(err.Error())
		}
		out = append(out, &env)
	}
	return out, nil
}

func SignEnvelope(colony *domain.Colony, env *domain.Envelope) (string, error) {
	return colony.SignFor(env.ToColonyID, domain.EnvelopeSignable{ID: env.ID, Type: env.Type, FromColonyID: env.FromColonyID, ToColonyID: env.ToColonyID, Payload: env.Payload, CreatedAt: env.CreatedAt})
}
func verifyEnvelope(publicKey string, env *domain.Envelope) error {
	return domain.VerifyWithPublicKey(publicKey, domain.EnvelopeSignable{ID: env.ID, Type: env.Type, FromColonyID: env.FromColonyID, ToColonyID: env.ToColonyID, Payload: env.Payload, CreatedAt: env.CreatedAt}, env.ColonySignature)
}

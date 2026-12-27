package storage

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"sync"

	"interstellar-trade-platform/backend/internal/domain"
)

// Store has two interchangeable backends behind the same API:
//
//   - file: the whole state in memory, one JSON file, one global RWMutex.
//     Kept for development, tests and as the migration source.
//   - pg:   PostgreSQL. Each call declares a Scope (the rows it touches); the
//     transaction locks only the colonies in scope, so unrelated colonies run
//     in parallel, and replicas share no process state.
type Store struct {
	mu    sync.RWMutex
	path  string
	state *domain.AppState
	pg    *pgStore
}

// Scope tells the PostgreSQL store which rows a handler needs. The file store
// only honours Colony. A zero Scope means "everything" (slow path: used by tests and
// tooling, never by request handlers).
type Scope struct {
	All bool

	// Colony limits everything to this one colony, on both stores: see narrow.
	// Every handler that acts for a colony uses it.
	Colony string

	Tokens       []string // sessions (and their users) by token
	UserSessions []string // every session of these users
	Users        []string
	Usernames    []string // users by normalized username
	Trades       []string // every record of these trades; their users and owning colonies are added
	Escrow       bool     // with Colony: its trades whose payment is in escrow
	Actions      []string // pending actions; their colony/trade/user/proposer are added
	Colonies     []string // locked (FOR UPDATE) when writing
	Stock        bool     // asset types of the loaded colonies, and what the loaded users hold
	Outbox       bool     // unconfirmed messages of the loaded colonies (writes always load them)
	EnvelopeIDs  []string // processed-envelope lookups for the loaded colonies

	UserColonies  bool // also load the colonies of the loaded users
	ColonyHeaders bool // read-only headers of every colony (no accounts/outbox)
	AllUsers      bool // load users visible to the token's user (up to UserLimit)
	UserLimit     int
	AllActions    bool // load pending actions (up to 500)

	TradesForActor int // up to N trades visible to the token's user, newest first
	AccountsLimit  int // up to N accounts visible to the token's user
	StockLimit     int // with ColonyHeaders: asset types and up to N holdings visible to the token's user
	Counts         bool
	Lock           string // transaction-scoped advisory lock name
	PruneSessions  bool   // delete expired sessions in the same transaction
	Ledger         *LedgerQuery

	Bundles     []string // exported bundles by ID, with their messages
	BundlesFrom *BundleQuery
}

// BundleQuery lists the newest non-empty bundles exported by a colony into
// AppState.BundleSummaries.
type BundleQuery struct {
	FromColonyID string
	Limit        int
}

// LedgerQuery loads one page of a colony's ledger (newest first, returned
// ascending) into Colony.Ledger.
type LedgerQuery struct {
	ColonyID  string
	Limit     int
	BeforeSeq int64
}

func (sc Scope) isAll() bool {
	return sc.All || (sc.Colony == "" && len(sc.Tokens) == 0 && len(sc.UserSessions) == 0 && len(sc.Users) == 0 && len(sc.Usernames) == 0 &&
		len(sc.Trades) == 0 && len(sc.Actions) == 0 && len(sc.Colonies) == 0 && len(sc.EnvelopeIDs) == 0 &&
		!sc.ColonyHeaders && !sc.AllUsers && !sc.AllActions && sc.TradesForActor == 0 && sc.AccountsLimit == 0 && sc.StockLimit == 0 &&
		!sc.Counts && sc.Lock == "" && !sc.PruneSessions && sc.Ledger == nil && len(sc.Bundles) == 0 && sc.BundlesFrom == nil)
}

func newEmptyState() *domain.AppState {
	now := domain.NowUTC()
	return &domain.AppState{Meta: domain.Meta{CreatedAt: now, UpdatedAt: now, BooksVersion: domain.CurrentBooksVersion}, Colonies: map[string]*domain.Colony{}, Users: map[string]*domain.User{}, Sessions: map[string]*domain.Session{}, Trades: map[string]*domain.Trade{}, Bundles: map[string]*domain.Bundle{}, PendingActions: map[string]*domain.PendingAction{}}
}

func NewStore(path string) (*Store, error) {
	st := &Store{path: path}
	if _, err := os.Stat(path); errors.Is(err, os.ErrNotExist) {
		st.state = newEmptyState()
		if err := domain.SaveJSONAtomic(path, st.state); err != nil {
			return nil, err
		}
		return st, nil
	} else if err != nil {
		return nil, err
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var state domain.AppState
	if err := json.Unmarshal(b, &state); err != nil {
		return nil, err
	}
	if err := prepareState(&state); err != nil {
		return nil, err
	}
	st.state = &state
	return st, nil
}

// LoadStateFile reads a state file without creating one (migration source).
func LoadStateFile(path string) (*domain.AppState, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var state domain.AppState
	if err := json.Unmarshal(b, &state); err != nil {
		return nil, err
	}
	if err := prepareState(&state); err != nil {
		return nil, err
	}
	return &state, nil
}

// prepareState brings a state just read from a file up to date.
func prepareState(s *domain.AppState) error {
	ensureStateMaps(s)
	normalizeRawPayloads(s)
	backfillMintedTotals(s)
	backfillLedgerHeads(s)
	return upgradeState(s)
}

func ensureStateMaps(s *domain.AppState) {
	if s.Colonies == nil {
		s.Colonies = map[string]*domain.Colony{}
	}
	if s.Users == nil {
		s.Users = map[string]*domain.User{}
	}
	if s.Sessions == nil {
		s.Sessions = map[string]*domain.Session{}
	}
	if s.Trades == nil {
		s.Trades = map[string]*domain.Trade{}
	}
	if s.Bundles == nil {
		s.Bundles = map[string]*domain.Bundle{}
	}
	if s.PendingActions == nil {
		s.PendingActions = map[string]*domain.PendingAction{}
	}
	for _, c := range s.Colonies {
		ensureColonyMaps(c)
	}
}

func ensureColonyMaps(c *domain.Colony) {
	if c.TrustedColonies == nil {
		c.TrustedColonies = map[string]string{}
	}
	if c.RevokedColonies == nil {
		c.RevokedColonies = map[string]string{}
	}
	if c.PeerNames == nil {
		c.PeerNames = map[string]string{}
	}
	if c.Accounts == nil {
		c.Accounts = map[string]*domain.Account{}
	}
	if c.ProcessedEnvelopes == nil {
		c.ProcessedEnvelopes = map[string]bool{}
	}
	if c.Outbox == nil {
		c.Outbox = []*domain.Envelope{}
	}
	if c.Ledger == nil {
		c.Ledger = []*domain.LedgerEntry{}
	}
	if c.Assets == nil {
		c.Assets = map[string]*domain.AssetType{}
	}
	if c.Stock == nil {
		c.Stock = map[string]map[string]int64{}
	}
	if c.NetObligations == nil {
		c.NetObligations = map[string]int64{}
	}
	if c.NetClaims == nil {
		c.NetClaims = map[string]int64{}
	}
}

// backfillMintedTotals derives Colony.MintedTotal from the ledger for state
// files written before the field existed. It runs once at load.
func backfillMintedTotals(s *domain.AppState) {
	for _, c := range s.Colonies {
		if c.MintedTotal != 0 {
			continue
		}
		for _, e := range c.Ledger {
			c.MintedTotal += domain.MintedBy(e)
		}
	}
}

// normalizeRawPayloads restores the exact bytes of raw signed payloads. The
// state file is written with MarshalIndent, which re-indents embedded
// json.RawMessage values; ledger hashes cover those raw bytes. Originals were
// produced by json.Marshal (compact), so compacting is lossless.
func normalizeRawPayloads(s *domain.AppState) {
	compact := func(raw json.RawMessage) json.RawMessage {
		var b bytes.Buffer
		if json.Compact(&b, raw) != nil {
			return raw
		}
		return b.Bytes()
	}
	for _, c := range s.Colonies {
		for _, e := range c.Ledger {
			e.Payload = compact(e.Payload)
		}
		for _, env := range c.Outbox {
			env.Payload = compact(env.Payload)
		}
		for _, h := range c.Held {
			h.Envelope.Payload = compact(h.Envelope.Payload)
		}
	}
	for _, b := range s.Bundles {
		for _, env := range b.Messages {
			if env != nil {
				env.Payload = compact(env.Payload)
			}
		}
	}
}

// backfillLedgerHeads sets LastLedgerHash for files written before it existed.
func backfillLedgerHeads(s *domain.AppState) {
	for _, c := range s.Colonies {
		if c.LastLedgerHash == "" && len(c.Ledger) > 0 {
			c.LastLedgerHash = c.Ledger[len(c.Ledger)-1].Hash
		}
	}
}

// StoreRead / StoreUpdate use the zero (everything) Scope. Request handlers
// must use the *Scoped variants with the narrowest scope that works.
func StoreRead[T any](s *Store, fn func(*domain.AppState) (T, error)) (T, error) {
	return StoreReadScoped(s, Scope{}, fn)
}
func StoreUpdate[T any](s *Store, fn func(*domain.AppState) (T, error)) (T, error) {
	return StoreUpdateScoped(s, Scope{}, fn)
}

func StoreReadScoped[T any](s *Store, sc Scope, fn func(*domain.AppState) (T, error)) (T, error) {
	if err := sc.check(); err != nil {
		var zero T
		return zero, err
	}
	if s.pg != nil {
		var out T
		err := s.pg.run(sc, false, func(st *domain.AppState) error {
			var e error
			out, e = fn(st)
			return e
		})
		if err != nil {
			var zero T
			return zero, err
		}
		return out, nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	return fn(sc.narrow(s.state))
}

func StoreUpdateScoped[T any](s *Store, sc Scope, fn func(*domain.AppState) (T, error)) (T, error) {
	var zero T
	if err := sc.check(); err != nil {
		return zero, err
	}
	if s.pg != nil {
		var out T
		err := s.pg.run(sc, true, func(st *domain.AppState) error {
			var e error
			out, e = fn(st)
			return e
		})
		if err != nil {
			return zero, err
		}
		return out, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	// Copy-on-write: fn mutates a private copy. The live state is replaced
	// only after fn succeeded AND the copy was durably written, so any failure
	// leaves memory and disk untouched.
	work, err := domain.CloneJSON(s.state)
	if err != nil {
		return zero, domain.InternalErr(err.Error())
	}
	ensureStateMaps(work)
	view := sc.narrow(work)
	out, err := fn(view)
	if err == nil {
		err = sc.checkResult(view)
	}
	if err != nil {
		return zero, err
	}
	sc.mergeInto(work, view)
	work.Meta.UpdatedAt = domain.NowUTC()
	if err := domain.SaveJSONAtomic(s.path, work); err != nil {
		return zero, err
	}
	s.state = work
	return out, nil
}

// UserCount works for both backends (scoped PG states carry Counts).
func UserCount(state *domain.AppState) int {
	if state.Counts != nil {
		return state.Counts.Users
	}
	return len(state.Users)
}

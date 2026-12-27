package storage

import (
	"maps"

	"interstellar-trade-platform/backend/internal/domain"
)

// A Scope with Colony set gives the handler a state that holds one colony: its
// header, accounts, queues, trade records, pending actions and users. Colonies
// are strangers to each other even when one server hosts several, so a handler
// that looks for another colony's data finds nothing. The exceptions are the
// caller and super_admins, who belong to the server.

// check rejects scopes that would load other colonies' rows after all.
func (sc Scope) check() error {
	if sc.Colony != "" && (sc.All || len(sc.Colonies) > 0 || sc.UserColonies || sc.ColonyHeaders || sc.AllUsers || sc.AllActions || sc.TradesForActor > 0 || sc.AccountsLimit > 0 || sc.StockLimit > 0 || sc.Counts || sc.Ledger != nil || sc.BundlesFrom != nil) {
		return domain.InternalErr("scope: Colony cannot be combined with wider options")
	}
	return nil
}

// checkResult stops a handler from adding rows to another colony.
func (sc Scope) checkResult(st *domain.AppState) error {
	if sc.Colony == "" {
		return nil
	}
	for id := range st.Colonies {
		if id != sc.Colony {
			return domain.InternalErr("a handler for one colony wrote to another")
		}
	}
	for _, t := range st.Trades {
		if t.ColonyID != sc.Colony {
			return domain.InternalErr("a handler for one colony wrote a trade record of another")
		}
	}
	return nil
}

// narrow returns the part of a full state that sc.Colony allows (file store).
// Values are shared with st; mergeInto copies added rows back.
func (sc Scope) narrow(st *domain.AppState) *domain.AppState {
	if sc.Colony == "" {
		return st
	}
	callers := map[string]bool{}
	for _, tok := range sc.Tokens {
		if s := st.Sessions[tok]; s != nil {
			callers[s.UserID] = true
		}
	}
	v := *st
	v.Colonies = keep(st.Colonies, func(c *domain.Colony) bool { return c.ID == sc.Colony })
	v.Trades = keep(st.Trades, func(t *domain.Trade) bool { return t.ColonyID == sc.Colony })
	v.PendingActions = keep(st.PendingActions, func(a *domain.PendingAction) bool { return a.ColonyID == sc.Colony })
	v.Bundles = keep(st.Bundles, func(b *domain.Bundle) bool { return b.FromColonyID == sc.Colony })
	v.Users = keep(st.Users, func(u *domain.User) bool {
		return u.ColonyID == sc.Colony || u.ColonyID == "" || callers[u.ID] || domain.HasRole(u, "super_admin")
	})
	return &v
}

func (sc Scope) mergeInto(st, v *domain.AppState) {
	if sc.Colony == "" {
		return
	}
	maps.Copy(st.Users, v.Users)
	maps.Copy(st.Trades, v.Trades)
	maps.Copy(st.PendingActions, v.PendingActions)
	maps.Copy(st.Bundles, v.Bundles)
}

func keep[V any](m map[string]V, want func(V) bool) map[string]V {
	out := map[string]V{}
	for k, v := range m {
		if want(v) {
			out[k] = v
		}
	}
	return out
}

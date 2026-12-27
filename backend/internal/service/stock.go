package service

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	"interstellar-trade-platform/backend/internal/domain"
	"interstellar-trade-platform/backend/internal/storage"
)

type AssetTypeRequest struct {
	Code string `json:"code"`
	Name string `json:"name"`
	Unit string `json:"unit"`
}

// DefineAsset adds a kind of goods that originates in this colony. It cannot be
// changed later: goods and signed offers refer to it.
func (s *Service) DefineAsset(token, colonyID string, req AssetTypeRequest) (domain.AssetView, error) {
	asset := domain.Asset{OriginColonyID: colonyID, Code: strings.ToUpper(strings.TrimSpace(req.Code)), Name: strings.TrimSpace(req.Name), Unit: strings.TrimSpace(req.Unit)}
	if err := asset.Valid(); err != nil {
		return domain.AssetView{}, err
	}
	return updateColony(s, token, colonyID, storage.Scope{Stock: true}, func(_ *domain.AppState, actor *domain.User, c *domain.Colony) (domain.AssetView, error) {
		if !canManageColony(actor, c.ID) {
			return domain.AssetView{}, domain.Forbidden("not allowed to define asset types in this colony")
		}
		if c.Assets[asset.Key()] != nil {
			return domain.AssetView{}, domain.Conflict("the colony already has an asset type " + asset.Code)
		}
		if len(c.Assets) >= domain.MaxAssetTypes {
			return domain.AssetView{}, domain.Conflict(fmt.Sprintf("a colony can have at most %d asset types", domain.MaxAssetTypes))
		}
		t := &domain.AssetType{Asset: asset, CreatedAt: domain.NowUTC()}
		c.Assets[asset.Key()] = t
		if err := appendLedger(c, "asset_defined", actor.ID, asset); err != nil {
			return domain.AssetView{}, domain.InternalErr(err.Error())
		}
		return toAssetView(c, t), nil
	})
}

// StockRequest adds goods to what a user holds, removes them, or gives the user
// goods that the colony itself holds.
type StockRequest struct {
	ColonyID string `json:"colony_id"`
	UserID   string `json:"user_id"`
	// OriginColonyID is by default the colony itself.
	OriginColonyID string `json:"origin_colony_id,omitempty"`
	Code           string `json:"code"`
	Quantity       int64  `json:"quantity"`
	// Reason says where the goods came from or went, for example "mined".
	Reason string `json:"reason"`
}

// StockOutcome is either the user's new holding or a dual-control proposal.
type StockOutcome struct {
	Holding *domain.StockView
	Pending *domain.PendingAction
}

const (
	stockAdd    = "stock_add" // also the types of the pending actions
	stockRemove = "stock_remove"
	stockAssign = "stock_assign"
)

func (s *Service) AddStock(token string, req StockRequest) (StockOutcome, error) {
	return s.changeStock(token, stockAdd, req)
}

func (s *Service) RemoveStock(token string, req StockRequest) (StockOutcome, error) {
	return s.changeStock(token, stockRemove, req)
}

// AssignStock gives goods that the colony holds after a force refund to a user.
func (s *Service) AssignStock(token string, req StockRequest) (StockOutcome, error) {
	return s.changeStock(token, stockAssign, req)
}

func (s *Service) changeStock(token, change string, req StockRequest) (StockOutcome, error) {
	req.Reason = strings.TrimSpace(req.Reason)
	if !domain.ValidAmount(req.Quantity) {
		return StockOutcome{}, domain.BadRequest(fmt.Sprintf("quantity must be a whole number from 1 to %d", domain.MaxAmount))
	}
	if req.Reason == "" || !domain.OneLine(req.Reason) || utf8.RuneCountInString(req.Reason) > maxReferenceLen {
		return StockOutcome{}, domain.BadRequest(fmt.Sprintf("a reason of one line and at most %d characters is required", maxReferenceLen))
	}
	asset := domain.Asset{OriginColonyID: cmp.Or(req.OriginColonyID, req.ColonyID), Code: strings.ToUpper(strings.TrimSpace(req.Code))}
	return updateColony(s, token, req.ColonyID, storage.Scope{Users: []string{req.UserID}, Stock: true}, func(state *domain.AppState, actor *domain.User, c *domain.Colony) (StockOutcome, error) {
		if !canManageColony(actor, c.ID) {
			return StockOutcome{}, domain.Forbidden("not allowed to change stock in this colony")
		}
		// Also under dual control: do not propose what could not be applied.
		t, _, err := stockAfter(state, c, change, req.UserID, asset.Key(), req.Quantity)
		if err != nil {
			return StockOutcome{}, err
		}
		if c.RequireDualControl {
			pa, err := newPendingAction(state, actor, change, c.ID)
			if err != nil {
				return StockOutcome{}, err
			}
			named := t.Asset
			pa.UserID, pa.Asset, pa.Amount, pa.Reference = req.UserID, &named, req.Quantity, req.Reason
			if err := appendLedger(c, change+"_proposed", actor.ID, map[string]any{"action_id": pa.ID, "user_id": req.UserID, "origin_colony_id": t.OriginColonyID, "code": t.Code, "quantity": req.Quantity, "reason": req.Reason}); err != nil {
				return StockOutcome{}, domain.InternalErr(err.Error())
			}
			return StockOutcome{Pending: pa}, nil
		}
		if err := applyStock(state, c, change, req.UserID, asset.Key(), req.Quantity, req.Reason, actor.ID, ""); err != nil {
			return StockOutcome{}, err
		}
		view := toStockView(c, t, state.Users[req.UserID])
		return StockOutcome{Holding: &view}, nil
	})
}

// stockAfter returns the asset type and what the user would hold after the change.
func stockAfter(state *domain.AppState, c *domain.Colony, change, userID, key string, quantity int64) (*domain.AssetType, int64, error) {
	if c.Accounts[userID] == nil || state.Users[userID] == nil {
		return nil, 0, domain.NotFound("user not found in this colony")
	}
	t := c.Assets[key]
	if t == nil {
		return nil, 0, domain.NotFound("asset type not found")
	}
	held := c.StockOf(userID, key)
	switch change {
	case stockRemove:
		if held < quantity {
			return nil, 0, domain.Conflict(fmt.Sprintf("the user holds only %d", held))
		}
		return t, held - quantity, nil
	case stockAssign:
		if t.ColonyHeld < quantity {
			return nil, 0, domain.Conflict(fmt.Sprintf("the colony itself holds only %d", t.ColonyHeld))
		}
		return t, held + quantity, nil
	}
	if t.Added > domain.MaxStock-quantity {
		return nil, 0, domain.Conflict(fmt.Sprintf("at most %d of an asset type can ever be added", domain.MaxStock))
	}
	return t, held + quantity, nil
}

// applyStock is the only place where an administrator changes stock; trades are
// in goods.go.
func applyStock(state *domain.AppState, c *domain.Colony, change, userID, key string, quantity int64, reason, actorID, approvedBy string) error {
	t, held, err := stockAfter(state, c, change, userID, key, quantity)
	if err != nil {
		return err
	}
	event := ""
	switch change {
	case stockAdd:
		event = "stock_added"
		t.Added += quantity
	case stockRemove:
		event = "stock_removed"
		t.Removed += quantity
	case stockAssign:
		event = "stock_assigned"
		t.ColonyHeld -= quantity
	default:
		return domain.InternalErr("unknown stock change " + change)
	}
	c.SetStock(userID, key, held)
	payload := map[string]any{"user_id": userID, "origin_colony_id": t.OriginColonyID, "code": t.Code, "quantity": quantity, "reason": reason, "new_quantity": held, "added_total": t.Added, "removed_total": t.Removed}
	if approvedBy != "" {
		payload["approved_by"] = approvedBy
	}
	if err := appendLedger(c, event, actorID, payload); err != nil {
		return domain.InternalErr(err.Error())
	}
	return nil
}

// ListStock returns the asset types and holdings of the caller's colony; a
// super_admin sees every colony.
func (s *Service) ListStock(token string) (domain.StockList, error) {
	return storage.StoreReadScoped(s.store, storage.Scope{Tokens: []string{token}, ColonyHeaders: true, StockLimit: 2000}, func(state *domain.AppState) (domain.StockList, error) {
		out := domain.StockList{Assets: []domain.AssetView{}, Holdings: []domain.StockView{}}
		actor, err := actorFromToken(state, token)
		if err != nil {
			return out, err
		}
		for _, c := range state.Colonies {
			if !domain.HasRole(actor, "super_admin") && actor.ColonyID != c.ID {
				continue
			}
			for _, t := range c.Assets {
				out.Assets = append(out.Assets, toAssetView(c, t))
			}
			for userID, assets := range c.Stock {
				for key, quantity := range assets {
					if t, u := c.Assets[key], state.Users[userID]; quantity > 0 && t != nil && u != nil {
						out.Holdings = append(out.Holdings, toStockView(c, t, u))
					}
				}
			}
		}
		slices.SortFunc(out.Assets, func(a, b domain.AssetView) int {
			return cmp.Or(cmp.Compare(a.ColonyName, b.ColonyName), cmp.Compare(a.OriginName, b.OriginName), cmp.Compare(a.Code, b.Code), cmp.Compare(a.OriginColonyID, b.OriginColonyID))
		})
		slices.SortFunc(out.Holdings, func(a, b domain.StockView) int {
			return cmp.Or(cmp.Compare(a.ColonyName, b.ColonyName), cmp.Compare(a.Username, b.Username), cmp.Compare(a.OriginName, b.OriginName), cmp.Compare(a.Code, b.Code), cmp.Compare(a.OriginColonyID, b.OriginColonyID))
		})
		return out, nil
	})
}

func originName(c *domain.Colony, origin string) string {
	if origin == c.ID {
		return c.Name
	}
	return peerName(c, origin)
}

func toAssetView(c *domain.Colony, t *domain.AssetType) domain.AssetView {
	return domain.AssetView{ColonyID: c.ID, ColonyName: c.Name, Asset: t.Asset, OriginName: originName(c, t.OriginColonyID), Added: t.Added, Removed: t.Removed, Received: t.Received, Sent: t.Sent, InStock: t.InStock(), Locked: t.Locked, ColonyHeld: t.ColonyHeld}
}

func toStockView(c *domain.Colony, t *domain.AssetType, u *domain.User) domain.StockView {
	return domain.StockView{ColonyID: c.ID, ColonyName: c.Name, UserID: u.ID, Username: u.Username, DisplayName: u.DisplayName, Asset: t.Asset, OriginName: originName(c, t.OriginColonyID), Quantity: c.StockOf(u.ID, t.Key())}
}

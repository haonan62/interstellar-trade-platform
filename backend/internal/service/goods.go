package service

import (
	"cmp"
	"fmt"
	"strings"
	"time"

	"interstellar-trade-platform/backend/internal/domain"
)

// Goods in a trade. The seller's colony locks them when the offer is made and
// decides about them together with the payment: sent if it credits the seller,
// released otherwise. The buyer's colony adds them when it imports the
// settlement, that is, when the payment leaves escrow. Every function here does
// nothing for an unlisted item, and is called in the transaction that changes
// the trade.

// offerGoods makes the trade one of goods from the seller's stock.
func offerGoods(c *domain.Colony, trade *domain.Trade, req GoodsRequest) error {
	asset := domain.Asset{OriginColonyID: cmp.Or(req.OriginColonyID, c.ID), Code: strings.ToUpper(strings.TrimSpace(req.Code))}
	t := c.Assets[asset.Key()]
	if t == nil {
		return domain.NotFound("asset type not found")
	}
	if held := c.StockOf(trade.SellerUserID, t.Key()); held < req.Quantity {
		return domain.Conflict(fmt.Sprintf("the seller holds only %d %s", held, t.Unit))
	}
	trade.Goods = &domain.Goods{Asset: t.Asset, Quantity: req.Quantity}
	trade.Asset = trade.Goods.Label()
	return nil
}

func lockGoods(c *domain.Colony, trade *domain.Trade, actorID string) error {
	return moveGoods(c, trade, "goods_locked", actorID, trade.SellerUserID, -1, func(t *domain.AssetType, n int64) {
		t.Locked += n
		trade.GoodsLocked = true
	})
}

// releaseGoods gives locked goods back to the seller, if there are any.
func releaseGoods(c *domain.Colony, trade *domain.Trade, actorID string) error {
	if !trade.GoodsLocked {
		return nil
	}
	return moveGoods(c, trade, "goods_released", actorID, trade.SellerUserID, 1, func(t *domain.AssetType, n int64) {
		t.Locked -= n
		trade.GoodsLocked = false
	})
}

// sendGoods: the seller was paid, so the locked goods leave the colony.
func sendGoods(c *domain.Colony, trade *domain.Trade) error {
	return moveGoods(c, trade, "goods_sent", "", trade.SellerUserID, 0, func(t *domain.AssetType, n int64) {
		t.Locked -= n
		t.Sent += n
		trade.GoodsLocked = false
	})
}

// receiveGoods gives the goods to the buyer. After a force refund the buyer has
// their money back, so the goods belong to the colony, which paid for them.
func receiveGoods(c *domain.Colony, trade *domain.Trade) error {
	if err := registerAsset(c, trade); err != nil { // known since the acceptance
		return err
	}
	owner, change := trade.BuyerUserID, int64(1)
	if trade.ForceRefundedAt != "" {
		owner, change = "", 0
	}
	return moveGoods(c, trade, "goods_received", "", owner, change, func(t *domain.AssetType, n int64) {
		t.Received += n
		if owner == "" {
			t.ColonyHeld += n
		}
	})
}

// moveGoods applies one step to the books: change (-1, 0 or 1) times the quantity
// to what the user holds, and the rest in fn.
func moveGoods(c *domain.Colony, trade *domain.Trade, event, actorID, userID string, change int64, fn func(t *domain.AssetType, n int64)) error {
	g := trade.Goods
	if g == nil {
		return nil
	}
	t := c.Assets[g.Key()]
	if t == nil {
		return domain.InternalErr("the asset type of trade " + trade.ID + " is missing")
	}
	held := c.StockOf(userID, g.Key()) + change*g.Quantity
	if held < 0 {
		return domain.InternalErr("trade " + trade.ID + " would make a holding negative")
	}
	fn(t, g.Quantity)
	details := map[string]any{"trade_id": trade.ID, "origin_colony_id": g.OriginColonyID, "code": g.Code, "quantity": g.Quantity}
	if userID != "" {
		details["user_id"] = userID
	}
	if change != 0 {
		c.SetStock(userID, g.Key(), held)
		details["new_quantity"] = held
	}
	if err := appendLedger(c, event, actorID, details); err != nil {
		return domain.InternalErr(err.Error())
	}
	return nil
}

// misfit says why c cannot take these goods into its books, or "". The origin
// never changes a type, so someone who describes it differently is wrong, and
// nobody else can invent a type of this colony.
func misfit(c *domain.Colony, g *domain.Goods) string {
	if g == nil {
		return ""
	}
	switch t := c.Assets[g.Key()]; {
	case t != nil && t.Asset != g.Asset:
		return fmt.Sprintf("%s knows %s as %s in %s", c.Name, g.Code, t.Name, t.Unit)
	case t == nil && g.OriginColonyID == c.ID:
		return fmt.Sprintf("%s has no asset type %s of its own", c.Name, g.Code)
	case t == nil && len(c.Assets) >= domain.MaxAssetTypes:
		return fmt.Sprintf("%s has reached the limit of %d asset types", c.Name, domain.MaxAssetTypes)
	}
	return ""
}

// registerAsset adds the type of the traded goods to c's books. This happens when
// the buyer accepts, so that nothing can stand in the way of the settlement.
func registerAsset(c *domain.Colony, trade *domain.Trade) error {
	if trade.Goods == nil || c.Assets[trade.Goods.Key()] != nil {
		return nil
	}
	c.Assets[trade.Goods.Key()] = &domain.AssetType{Asset: trade.Goods.Asset, CreatedAt: domain.NowUTC()}
	if err := appendLedger(c, "asset_registered", "", trade.Goods.Asset); err != nil {
		return domain.InternalErr(err.Error())
	}
	return nil
}

// goodsOverdue reports whether an expired offer holds goods that no acceptance
// can claim any more.
func goodsOverdue(t *domain.Trade, now time.Time) bool {
	return t.Status == domain.StatusExpired && t.GoodsLocked && pastSettleBy(t, now)
}

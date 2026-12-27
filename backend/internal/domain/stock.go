package domain

import (
	"encoding/json"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"
)

const (
	// MaxStock bounds how much of one type can ever be added. It is exact in
	// JavaScript, like DefaultMintCap.
	MaxStock int64 = 1_000_000_000_000_000
	// MaxAssetTypes bounds what is loaded with every stock change.
	MaxAssetTypes = 1000
	maxAssetName  = 60
	maxAssetUnit  = 20
)

var assetCode = regexp.MustCompile(`^[A-Z0-9][A-Z0-9-]{0,15}$`)

// Asset names a kind of goods. The origin is the colony that defined it: goods
// of two origins never mix, even with the same code. It is a label and no proof
// that the origin ever made them.
type Asset struct {
	OriginColonyID string `json:"origin_colony_id"`
	Code           string `json:"code"`
	Name           string `json:"name"`
	Unit           string `json:"unit"`
}

// Key identifies the asset within a colony's books. A code has no slash.
func (a Asset) Key() string { return a.OriginColonyID + "/" + a.Code }

func (a Asset) Valid() error {
	switch {
	case !assetCode.MatchString(a.Code):
		return BadRequest("code must be 1 to 16 letters, digits or dashes and not start with a dash")
	case !label(a.Name, maxAssetName):
		return BadRequest(fmt.Sprintf("a name of one line and at most %d characters is required", maxAssetName))
	case !label(a.Unit, maxAssetUnit):
		return BadRequest(fmt.Sprintf("a unit of one line and at most %d characters is required", maxAssetUnit))
	}
	return nil
}

func label(s string, limit int) bool {
	return s != "" && s == strings.TrimSpace(s) && OneLine(s) && utf8.RuneCountInString(s) <= limit
}

// Goods are a quantity of an asset.
type Goods struct {
	Asset
	Quantity int64 `json:"quantity"`
}

func (g Goods) Valid() error {
	if g.OriginColonyID == "" || !ValidAmount(g.Quantity) {
		return BadRequest("goods need an origin and a positive quantity within limits")
	}
	return g.Asset.Valid()
}

// Label describes the goods where an unlisted item has its free text.
func (g Goods) Label() string {
	return fmt.Sprintf("%d %s %s (%s)", g.Quantity, g.Unit, g.Name, g.Code)
}

func SameGoods(a, b *Goods) bool { return a == b || (a != nil && b != nil && *a == *b) }

// AssetType is an asset in one colony's books: all that ever came in and went
// out, and what of the rest is not in a user's hands.
type AssetType struct {
	Asset
	Added    int64 `json:"added"`
	Removed  int64 `json:"removed"`
	Received int64 `json:"received,omitempty"` // in trades with other colonies
	Sent     int64 `json:"sent,omitempty"`
	Locked   int64 `json:"locked,omitempty"` // for offers, see Trade.GoodsLocked
	// ColonyHeld are goods that arrived after the buyer was repaid with new money.
	ColonyHeld int64  `json:"colony_held,omitempty"`
	CreatedAt  string `json:"created_at"`
}

// InStock is all there is of the asset in the colony.
func (t *AssetType) InStock() int64 { return t.Added - t.Removed + t.Received - t.Sent }

// TradedGoods is what a colony's trade records say about an asset.
type TradedGoods struct{ Locked, Sent, Received int64 }

// CountGoods adds the goods of a record to the sums of its colony.
func (t *Trade) CountGoods(sums map[string]TradedGoods) {
	if t.Goods == nil {
		return
	}
	s, n := sums[t.Goods.Key()], t.Goods.Quantity
	switch {
	case t.GoodsLocked && (t.Status == StatusOffered || t.Status == StatusExpired):
		s.Locked += n
	case t.Side() == SideSeller && t.Status == StatusCredited:
		s.Sent += n
	case t.Side() == SideBuyer && t.Status == StatusSettled:
		s.Received += n
	}
	sums[t.Goods.Key()] = s
}

// StockOf returns how much of an asset a user holds.
func (c *Colony) StockOf(userID, key string) int64 { return c.Stock[userID][key] }

// SetStock is only for code that keeps the books of the asset in step.
func (c *Colony) SetStock(userID, key string, quantity int64) {
	if c.Stock[userID] == nil {
		c.Stock[userID] = map[string]int64{}
	}
	c.Stock[userID][key] = quantity
}

// StockHeld sums up what the users hold, by asset.
func (c *Colony) StockHeld() map[string]int64 {
	held := map[string]int64{}
	for _, assets := range c.Stock {
		for key, quantity := range assets {
			held[key] += quantity
		}
	}
	return held
}

// StockBooks is the outcome of CheckStock.
type StockBooks struct {
	Types   int    `json:"types"`
	Problem string `json:"problem,omitempty"`
}

// CheckStock verifies for every asset type of c that
//
//	held by users + held by the colony + locked = added - removed + received - sent
//
// and that what is locked, sent and received agrees with the trade records.
func CheckStock(c *Colony, held map[string]int64, trades map[string]TradedGoods) StockBooks {
	b := StockBooks{Types: len(c.Assets)}
	for _, key := range slices.Sorted(maps.Keys(held)) {
		if c.Assets[key] == nil {
			b.Problem = fmt.Sprintf("users hold %d of the unknown asset %s", held[key], key)
			return b
		}
	}
	for _, key := range slices.Sorted(maps.Keys(trades)) {
		if c.Assets[key] == nil && trades[key] != (TradedGoods{}) {
			b.Problem = fmt.Sprintf("trades of the unknown asset %s", key)
			return b
		}
	}
	for _, key := range slices.Sorted(maps.Keys(c.Assets)) {
		t := c.Assets[key]
		if held[key]+t.ColonyHeld+t.Locked != t.InStock() {
			b.Problem = fmt.Sprintf("stock of %s does not balance: held by users %d + by the colony %d + locked %d != added %d - removed %d + received %d - sent %d", key, held[key], t.ColonyHeld, t.Locked, t.Added, t.Removed, t.Received, t.Sent)
			return b
		}
		if got := (TradedGoods{t.Locked, t.Sent, t.Received}); got != trades[key] {
			b.Problem = fmt.Sprintf("stock of %s does not match the trades: locked %d, sent %d, received %d, but %d, %d and %d in the trade records", key, t.Locked, t.Sent, t.Received, trades[key].Locked, trades[key].Sent, trades[key].Received)
			return b
		}
	}
	return b
}

// stockTotals is what a ledger says came in and went out, by asset.
type stockTotals map[string]struct{ added, removed, received, sent int64 }

func (s stockTotals) add(e *LedgerEntry) {
	switch e.Type {
	case "stock_added", "stock_removed", "goods_received", "goods_sent":
	default:
		return
	}
	var g Goods
	if json.Unmarshal(e.Payload, &g) != nil {
		return // the totals will not match
	}
	t := s[g.Key()]
	switch e.Type {
	case "stock_added":
		t.added += g.Quantity
	case "stock_removed":
		t.removed += g.Quantity
	case "goods_received":
		t.received += g.Quantity
	case "goods_sent":
		t.sent += g.Quantity
	}
	s[g.Key()] = t
}

func (s stockTotals) compare(c *Colony) string {
	for _, key := range slices.Sorted(maps.Keys(s)) {
		if c.Assets[key] == nil {
			return fmt.Sprintf("the ledger has stock of the unknown asset %s", key)
		}
	}
	for _, key := range slices.Sorted(maps.Keys(c.Assets)) {
		t, l := c.Assets[key], s[key]
		if t.Added != l.added || t.Removed != l.removed || t.Received != l.received || t.Sent != l.sent {
			return fmt.Sprintf("%s: added %d, removed %d, received %d and sent %d, but %d, %d, %d and %d according to the ledger", key, t.Added, t.Removed, t.Received, t.Sent, l.added, l.removed, l.received, l.sent)
		}
	}
	return ""
}

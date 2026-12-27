package integration

import (
	"fmt"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"interstellar-trade-platform/backend/internal/domain"
	"interstellar-trade-platform/backend/internal/service"
)

// defineOre gives Earth the asset type ORE.
func (f *fixture) defineOre(t *testing.T) {
	t.Helper()
	if _, err := f.svc.DefineAsset(f.admin, f.earth, service.AssetTypeRequest{Code: "ORE", Name: "Iron ore", Unit: "kg"}); err != nil {
		t.Fatal(err)
	}
}

// ore is a request about ore of the seller on Earth.
func (f *fixture) ore(quantity int64) service.StockRequest {
	return service.StockRequest{ColonyID: f.earth, UserID: f.seller, Code: "ORE", Quantity: quantity, Reason: "mined"}
}

func (f *fixture) addOre(t *testing.T, quantity int64) {
	t.Helper()
	if _, err := f.svc.AddStock(f.admin, f.ore(quantity)); err != nil {
		t.Fatal(err)
	}
}

func (f *fixture) wantOre(t *testing.T, held, added, removed int64) {
	t.Helper()
	list, err := f.svc.ListStock(f.admin)
	if err != nil || len(list.Assets) != 1 {
		t.Fatalf("%+v %v", list, err)
	}
	got := int64(0)
	for _, h := range list.Holdings {
		got += h.Quantity
	}
	if a := list.Assets[0]; got != held || a.Added != added || a.Removed != removed || a.InStock != held {
		t.Fatalf("held %d, %+v; want held %d, added %d, removed %d", got, a, held, added, removed)
	}
}

func TestStockIsAddedAndRemoved(t *testing.T) {
	f := newFixture(t)
	a, err := f.svc.DefineAsset(f.admin, f.earth, service.AssetTypeRequest{Code: " ore ", Name: " Iron ore ", Unit: "kg"})
	if err != nil || a.Code != "ORE" || a.Name != "Iron ore" || a.OriginColonyID != f.earth || a.OriginName != "Earth" {
		t.Fatalf("%+v %v", a, err)
	}
	out, err := f.svc.AddStock(f.admin, f.ore(500))
	if err != nil || out.Pending != nil || out.Holding.Quantity != 500 || out.Holding.Username != "seller" || out.Holding.Unit != "kg" {
		t.Fatalf("%+v %v", out, err)
	}
	if out, err = f.svc.RemoveStock(f.admin, f.ore(120)); err != nil || out.Holding.Quantity != 380 {
		t.Fatalf("%+v %v", out, err)
	}
	f.wantOre(t, 380, 500, 120)
	_, err = f.svc.RemoveStock(f.admin, f.ore(381))
	wantStatus(t, err, http.StatusConflict, "more than the user holds")
	if _, err = f.svc.RemoveStock(f.admin, f.ore(380)); err != nil {
		t.Fatal(err)
	}
	f.wantOre(t, 0, 500, 500) // nothing left, so no holding is listed
	if list, _ := f.svc.ListStock(f.admin); len(list.Holdings) != 0 {
		t.Fatalf("%+v", list.Holdings)
	}
	f.addOre(t, 1)
	f.wantOre(t, 1, 501, 500)
	if r := f.integrity(t); !r.OK {
		t.Fatal(r.Err())
	}
}

func TestStockRules(t *testing.T) {
	f := newFixture(t)
	f.defineOre(t)
	earthAdmin, _ := f.secondAdmin(t, f.earth, "erin")
	marsAdmin, _ := f.secondAdmin(t, f.mars, "mona")
	trader := f.login(t, "seller")
	before := f.snapshot(t)

	for what, req := range map[string]service.AssetTypeRequest{
		"no code":        {Name: "Ice", Unit: "kg"},
		"slash in code":  {Code: "A/B", Name: "Ice", Unit: "kg"},
		"long code":      {Code: strings.Repeat("A", 17), Name: "Ice", Unit: "kg"},
		"no name":        {Code: "ICE", Unit: "kg"},
		"two-line name":  {Code: "ICE", Name: "Ice\ncream", Unit: "kg"},
		"no unit":        {Code: "ICE", Name: "Ice"},
		"very long unit": {Code: "ICE", Name: "Ice", Unit: strings.Repeat("k", 21)},
	} {
		_, err := f.svc.DefineAsset(f.admin, f.earth, req)
		wantStatus(t, err, http.StatusBadRequest, what)
	}
	ice := service.AssetTypeRequest{Code: "ICE", Name: "Ice", Unit: "kg"}
	_, err := f.svc.DefineAsset(f.admin, f.earth, service.AssetTypeRequest{Code: "ore", Name: "Other ore", Unit: "t"})
	wantStatus(t, err, http.StatusConflict, "code in use")
	_, err = f.svc.DefineAsset(marsAdmin, f.earth, ice)
	wantStatus(t, err, http.StatusForbidden, "type defined by another colony's admin")
	_, err = f.svc.DefineAsset(trader, f.earth, ice)
	wantStatus(t, err, http.StatusForbidden, "type defined by a trader")

	for what, c := range map[string]struct {
		token  string
		status int
		edit   func(*service.StockRequest)
	}{
		"nothing":              {f.admin, http.StatusBadRequest, func(r *service.StockRequest) { r.Quantity = 0 }},
		"negative":             {f.admin, http.StatusBadRequest, func(r *service.StockRequest) { r.Quantity = -5 }},
		"huge":                 {f.admin, http.StatusBadRequest, func(r *service.StockRequest) { r.Quantity = domain.MaxAmount + 1 }},
		"no reason":            {f.admin, http.StatusBadRequest, func(r *service.StockRequest) { r.Reason = "  " }},
		"unknown type":         {f.admin, http.StatusNotFound, func(r *service.StockRequest) { r.Code = "ICE" }},
		"unknown origin":       {f.admin, http.StatusNotFound, func(r *service.StockRequest) { r.OriginColonyID = f.mars }},
		"user of another":      {f.admin, http.StatusNotFound, func(r *service.StockRequest) { r.UserID = f.buyer }},
		"unknown user":         {f.admin, http.StatusNotFound, func(r *service.StockRequest) { r.UserID = "usr_x" }},
		"a trader":             {trader, http.StatusForbidden, func(*service.StockRequest) {}},
		"another colony's own": {marsAdmin, http.StatusForbidden, func(*service.StockRequest) {}},
		// Earth's type is unknown on Mars.
		"type of another colony": {marsAdmin, http.StatusNotFound, func(r *service.StockRequest) { r.ColonyID, r.UserID = f.mars, f.buyer }},
	} {
		req := f.ore(5)
		c.edit(&req)
		_, err := f.svc.AddStock(c.token, req)
		wantStatus(t, err, c.status, what)
	}
	_, err = f.svc.RemoveStock(earthAdmin, f.ore(1))
	wantStatus(t, err, http.StatusConflict, "remove from nothing")
	if f.snapshot(t) != before {
		t.Fatal("a refused request changed the state")
	}
	if _, err := f.svc.AddStock(earthAdmin, f.ore(5)); err != nil {
		t.Fatalf("the colony's own admin: %v", err)
	}
}

func TestSameCodeOfTwoColoniesNeverMixes(t *testing.T) {
	f := newFixture(t)
	f.defineOre(t)
	if _, err := f.svc.DefineAsset(f.admin, f.mars, service.AssetTypeRequest{Code: "ORE", Name: "Red ore", Unit: "t"}); err != nil {
		t.Fatal(err)
	}
	f.addOre(t, 7)
	if _, err := f.svc.AddStock(f.admin, service.StockRequest{ColonyID: f.mars, UserID: f.buyer, Code: "ORE", Quantity: 3, Reason: "mined"}); err != nil {
		t.Fatal(err)
	}
	// Everyone sees the stock of their own colony, and only that.
	for user, want := range map[string]string{"seller": "Earth Iron ore 7 kg", "buyer": "Mars Red ore 3 t"} {
		list, err := f.svc.ListStock(f.login(t, user))
		if err != nil || len(list.Assets) != 1 || len(list.Holdings) != 1 {
			t.Fatalf("%s: %+v %v", user, list, err)
		}
		if h := list.Holdings[0]; fmt.Sprintf("%s %s %d %s", h.OriginName, h.Name, h.Quantity, h.Unit) != want {
			t.Fatalf("%s sees %+v", user, h)
		}
	}
	if list, err := f.svc.ListStock(f.admin); err != nil || len(list.Assets) != 2 || len(list.Holdings) != 2 {
		t.Fatalf("super_admin: %+v %v", list, err)
	}
}

func TestStockNeedsTwoAdminsUnderDualControl(t *testing.T) {
	f := newFixture(t)
	f.defineOre(t)
	f.addOre(t, 100)
	on := true
	if _, err := f.svc.SetPolicy(f.admin, f.earth, service.PolicyRequest{RequireDualControl: &on}); err != nil {
		t.Fatal(err)
	}
	second, secondID := f.secondAdmin(t, f.earth, "erin")
	propose := func(change func(string, service.StockRequest) (service.StockOutcome, error), quantity int64) string {
		t.Helper()
		out, err := change(f.admin, f.ore(quantity))
		if err != nil || out.Pending == nil || out.Holding != nil || out.Pending.Asset.Name != "Iron ore" {
			t.Fatalf("%+v %v", out, err)
		}
		return out.Pending.ID
	}

	add := propose(f.svc.AddStock, 50)
	f.wantOre(t, 100, 100, 0)
	_, err := f.svc.DecideApproval(f.admin, add, true)
	wantStatus(t, err, http.StatusForbidden, "own proposal")
	if _, err := f.svc.DecideApproval(second, add, true); err != nil {
		t.Fatal(err)
	}
	f.wantOre(t, 150, 150, 0)
	_, err = f.svc.DecideApproval(second, add, true)
	wantStatus(t, err, http.StatusConflict, "approved twice")

	_, err = f.svc.RemoveStock(f.admin, f.ore(151))
	wantStatus(t, err, http.StatusConflict, "proposal that could never be applied")
	first, late := propose(f.svc.RemoveStock, 100), propose(f.svc.RemoveStock, 100)
	if _, err := f.svc.DecideApproval(second, first, true); err != nil {
		t.Fatal(err)
	}
	_, err = f.svc.DecideApproval(second, late, true)
	wantStatus(t, err, http.StatusConflict, "the goods are gone")
	if _, err := f.svc.DecideApproval(second, late, false); err != nil {
		t.Fatal(err)
	}
	f.wantOre(t, 50, 150, 100)

	entries, err := f.svc.ListLedgerPage(f.admin, f.earth, 2, 0)
	if err != nil || entries[0].Type != "stock_removed" || !strings.Contains(string(entries[0].Payload), `"approved_by":"`+secondID+`"`) {
		t.Fatalf("%+v %v", entries, err)
	}
	if r := f.integrity(t); !r.OK {
		t.Fatal(r.Err())
	}
}

func TestConcurrentRemovalsShareOneStock(t *testing.T) {
	f := newFixture(t)
	f.defineOre(t)
	f.addOre(t, 5)
	var wg sync.WaitGroup
	var removed atomic.Int64
	for range 12 {
		wg.Go(func() {
			if _, err := f.svc.RemoveStock(f.admin, f.ore(1)); err == nil {
				removed.Add(1)
			}
		})
	}
	wg.Wait()
	if removed.Load() != 5 {
		t.Fatalf("removed %d of 5", removed.Load())
	}
	f.wantOre(t, 0, 5, 5)
}

func TestIntegrityFindsEditedStock(t *testing.T) {
	for _, c := range []struct{ what, from, to, sql string }{
		{"holding", `"ORE": 500`, `"ORE": 501`, `UPDATE stock SET quantity = quantity + 1 WHERE colony_id = $1`},
		{"total", `"added": 500`, `"added": 501`, `UPDATE asset_types SET added = added + 1 WHERE colony_id = $1`},
	} {
		t.Run(c.what, func(t *testing.T) {
			f := newFixture(t)
			f.defineOre(t)
			f.addOre(t, 500)
			from, to := c.from, c.to
			if c.what == "holding" {
				from, to = strings.Replace(from, "ORE", f.earth+"/ORE", 1), strings.Replace(to, "ORE", f.earth+"/ORE", 1)
			}
			f.corrupt(t, from, to, c.sql, f.earth)
			r := f.integrity(t)
			if r.OK || r.Err() == nil {
				t.Fatal("not detected")
			}
			for _, ci := range r.Colonies {
				if (ci.Stock.Problem != "") != (ci.ColonyID == f.earth) || (ci.Problem != "") != (ci.ColonyID == f.earth && c.what == "total") {
					t.Fatalf("wrong colony or books blamed: %+v", r.Colonies)
				}
			}
		})
	}
}

func TestStockEndpoints(t *testing.T) {
	f := newFixture(t)
	call := f.http(t)
	var a domain.AssetView
	call(f.admin, "POST", "/api/v1/colonies/"+f.earth+"/assets", service.AssetTypeRequest{Code: "ORE", Name: "Iron ore", Unit: "kg"}, 201, &a)
	var h domain.StockView
	call(f.admin, "POST", "/api/v1/stock/add", f.ore(9), 200, &h)
	call(f.admin, "POST", "/api/v1/stock/remove", f.ore(4), 200, &h)
	if a.Code != "ORE" || h.Code != "ORE" || h.Quantity != 5 {
		t.Fatalf("%+v %+v", a, h)
	}
	call(f.admin, "POST", "/api/v1/stock/add", map[string]any{"unknown": 1}, 400, nil)
	on := true
	call(f.admin, "POST", "/api/v1/colonies/"+f.earth+"/policy", service.PolicyRequest{RequireDualControl: &on}, 200, nil)
	var pa domain.PendingAction
	call(f.admin, "POST", "/api/v1/stock/add", f.ore(1), 202, &pa)
	if pa.Type != "stock_add" || pa.Asset == nil || pa.Asset.Unit != "kg" {
		t.Fatalf("%+v", pa)
	}
	var list domain.StockList
	call(f.login(t, "seller"), "GET", "/api/v1/stock", nil, 200, &list)
	if len(list.Assets) != 1 || len(list.Holdings) != 1 {
		t.Fatalf("%+v", list)
	}
	call("nobody", "GET", "/api/v1/stock", nil, 401, nil)
}

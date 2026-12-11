package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
)

var coreRequestSequence uint64

var coreAdmin = Actor{ID: "test-operator", Role: "admin"}

func coreMakeCommand(t *testing.T, action string, payload interface{}, version uint64) Command {
	t.Helper()
	b, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	return Command{RequestID: fmt.Sprintf("core-test-%d", atomic.AddUint64(&coreRequestSequence, 1)), Action: action, Payload: b, ExpectedVersion: version}
}

func coreExecute(t *testing.T, e *Engine, a Actor, action string, payload interface{}, version uint64) Result {
	t.Helper()
	r, err := e.Execute(a, coreMakeCommand(t, action, payload, version))
	if err != nil {
		t.Fatalf("%s: %v", action, err)
	}
	return r
}

func coreErrorCode(t *testing.T, err error, code string) {
	t.Helper()
	var problem *DomainError
	if !errors.As(err, &problem) || problem.Code != code {
		t.Fatalf("wanted %s error, got %v", code, err)
	}
}

type coreFixture struct{ warehouse, store, other, product, second, supplier string }

func coreSetup(t *testing.T, e *Engine) coreFixture {
	t.Helper()
	create := func(action string, p interface{}) string { return coreExecute(t, e, coreAdmin, action, p, 0).EntityID }
	return coreFixture{
		warehouse: create("location.create", map[string]interface{}{"code": "WH", "name": "Test warehouse", "kind": "warehouse"}),
		store:     create("location.create", map[string]interface{}{"code": "STORE", "name": "Test store", "kind": "store"}),
		other:     create("location.create", map[string]interface{}{"code": "OTHER", "name": "Second store", "kind": "store"}),
		product:   create("product.create", map[string]interface{}{"sku": "ITEM", "name": "Test item", "unit": "unit", "price": 1250, "cost": 700, "reorderPoint": 3}),
		second:    create("product.create", map[string]interface{}{"sku": "ITEM-B", "name": "Second item", "unit": "unit", "price": 500, "cost": 200, "reorderPoint": 1}),
		supplier:  create("supplier.create", map[string]interface{}{"code": "SUPPLIER", "name": "Test supplier"}),
	}
}

func coreStock(t *testing.T, e *Engine, location, product string, quantity int64) {
	t.Helper()
	coreExecute(t, e, coreAdmin, "stock.adjust", map[string]interface{}{"locationId": location, "productId": product, "quantity": quantity, "reason": "Test opening inventory"}, 0)
}

func coreView(t *testing.T, e *Engine) View {
	t.Helper()
	v, err := e.View(coreAdmin)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func coreQuantity(v View, location, product string) int64 {
	for _, b := range v.Balances {
		if b.LocationID == location && b.ProductID == product {
			return b.Quantity
		}
	}
	return 0
}

func TestCoreAtomicPostingAggregationAndOverflow(t *testing.T) {
	key := StockKey("a", "item")
	target := StockKey("b", "item")
	balances := map[string]int64{key: 8, target: 1}
	if err := ApplyPostings(balances, []Posting{{"a", "item", -3}, {"a", "item", -2}, {"b", "item", 5}}); err != nil {
		t.Fatal(err)
	}
	if balances[key] != 3 || balances[target] != 6 {
		t.Fatal("duplicate legs were not aggregated")
	}
	before := map[string]int64{key: 3, target: 6}
	if err := ApplyPostings(balances, []Posting{{"a", "item", -4}, {"b", "item", 4}}); err == nil {
		t.Fatal("oversell accepted")
	}
	if !reflect.DeepEqual(balances, before) {
		t.Fatal("failed batch changed another leg")
	}
	balances[target] = math.MaxInt64
	if err := ApplyPostings(balances, []Posting{{"a", "item", -1}, {"b", "item", 1}}); err == nil {
		t.Fatal("overflow accepted")
	}
	if balances[key] != 3 || balances[target] != math.MaxInt64 {
		t.Fatal("overflow partially debited stock")
	}
	if err := ApplyPostings(balances, []Posting{{"a\x1fb", "item", 1}}); err == nil {
		t.Fatal("ambiguous key accepted")
	}
}

func TestCorePurchasePartialReceiptIsAtomicAndVersioned(t *testing.T) {
	e := NewMemoryEngine()
	defer e.Close()
	f := coreSetup(t, e)
	r := coreExecute(t, e, coreAdmin, "purchase.create", map[string]interface{}{"supplierId": f.supplier, "locationId": f.warehouse, "lines": []map[string]interface{}{{"productId": f.product, "quantity": 10, "unitPrice": 650}, {"productId": f.second, "quantity": 4, "unitPrice": 150}}}, 0)
	coreExecute(t, e, coreAdmin, "purchase.submit", map[string]string{"id": r.EntityID}, 1)
	coreExecute(t, e, coreAdmin, "purchase.receive", map[string]interface{}{"id": r.EntityID, "lines": []quantityLine{{f.product, 3}, {f.second, 2}}}, 2)
	v := coreView(t, e)
	if v.Purchases[0].Status != "partial" || v.Purchases[0].Version != 3 || coreQuantity(v, f.warehouse, f.product) != 3 || coreQuantity(v, f.warehouse, f.second) != 2 {
		t.Fatal("partial receipt did not update both ledger and purchase")
	}
	before := v
	_, err := e.Execute(coreAdmin, coreMakeCommand(t, "purchase.receive", map[string]interface{}{"id": r.EntityID, "lines": []quantityLine{{f.product, 1}, {f.second, 3}}}, 3))
	coreErrorCode(t, err, "conflict")
	if !reflect.DeepEqual(before, coreView(t, e)) {
		t.Fatal("invalid later receipt leg mutated earlier leg")
	}
	_, err = e.Execute(coreAdmin, coreMakeCommand(t, "purchase.cancel", map[string]string{"id": r.EntityID, "reason": "Do not remove already received stock"}, 3))
	coreErrorCode(t, err, "conflict")
	_, err = e.Execute(coreAdmin, coreMakeCommand(t, "purchase.receive", map[string]interface{}{"id": r.EntityID, "lines": []quantityLine{{f.product, 1}}}, 2))
	coreErrorCode(t, err, "conflict")
	coreExecute(t, e, coreAdmin, "purchase.receive", map[string]interface{}{"id": r.EntityID, "lines": []quantityLine{{f.product, 7}, {f.second, 2}}}, 3)
	v = coreView(t, e)
	if v.Purchases[0].Status != "received" || coreQuantity(v, f.warehouse, f.product) != 10 || v.Purchases[0].Total != 7100 || v.Summary.OpenPurchaseCount != 0 {
		t.Fatal("completed purchase totals are incorrect")
	}
}

func TestCoreTransferConservesPartialAndCancelledTransit(t *testing.T) {
	e := NewMemoryEngine()
	defer e.Close()
	f := coreSetup(t, e)
	coreStock(t, e, f.warehouse, f.product, 20)
	r := coreExecute(t, e, coreAdmin, "transfer.create", map[string]interface{}{"fromId": f.warehouse, "toId": f.store, "lines": []quantityLine{{f.product, 12}}}, 0)
	coreExecute(t, e, coreAdmin, "transfer.dispatch", map[string]string{"id": r.EntityID}, 1)
	v := coreView(t, e)
	if coreQuantity(v, f.warehouse, f.product)+v.Summary.InTransitQuantity != 20 {
		t.Fatal("dispatch lost stock")
	}
	coreExecute(t, e, coreAdmin, "transfer.receive", map[string]interface{}{"id": r.EntityID, "lines": []quantityLine{{f.product, 5}}}, 2)
	v = coreView(t, e)
	if coreQuantity(v, f.warehouse, f.product)+coreQuantity(v, f.store, f.product)+v.Summary.InTransitQuantity != 20 || v.Summary.InTransitQuantity != 7 {
		t.Fatal("partial receipt violated conservation")
	}
	coreExecute(t, e, coreAdmin, "transfer.cancel", map[string]string{"id": r.EntityID, "reason": "Return the remaining transit stock"}, 3)
	v = coreView(t, e)
	if coreQuantity(v, f.warehouse, f.product) != 15 || coreQuantity(v, f.store, f.product) != 5 || v.Summary.InTransitQuantity != 0 || v.Transfers[0].Status != "cancelled" {
		t.Fatal("cancel did not preserve received stock and restore remainder")
	}
	before := v
	_, err := e.Execute(coreAdmin, coreMakeCommand(t, "transfer.receive", map[string]interface{}{"id": r.EntityID, "lines": []quantityLine{{f.product, 1}}}, 4))
	coreErrorCode(t, err, "conflict")
	if !reflect.DeepEqual(before, coreView(t, e)) {
		t.Fatal("cancelled transfer received stock")
	}
}

func TestCoreSaleReturnsUseOriginalNetPriceAndRestoreStock(t *testing.T) {
	e := NewMemoryEngine()
	defer e.Close()
	f := coreSetup(t, e)
	coreStock(t, e, f.store, f.product, 10)
	cashier := Actor{ID: "test-cashier", Role: "cashier", LocationID: f.store}
	r := coreExecute(t, e, cashier, "sale.post", map[string]interface{}{"locationId": f.store, "paymentMethod": "cash", "lines": []map[string]interface{}{{"productId": f.product, "quantity": 4, "unitDiscount": 125}}}, 0)
	coreExecute(t, e, coreAdmin, "product.update", map[string]interface{}{"id": f.product, "name": "Renamed test item", "unit": "unit", "price": 3000, "cost": 800, "reorderPoint": 3, "active": true}, 1)
	coreExecute(t, e, cashier, "sale.return", map[string]interface{}{"id": r.EntityID, "reason": "Test partial return", "lines": []quantityLine{{f.product, 1}}}, 1)
	v := coreView(t, e)
	if v.Sales[0].Total != 4500 || v.Sales[0].Refunded != 1125 || v.Sales[0].Lines[0].UnitCost != 700 || coreQuantity(v, f.store, f.product) != 7 {
		t.Fatal("return used current price/cost or failed to restore inventory")
	}
	before := v
	_, err := e.Execute(cashier, coreMakeCommand(t, "sale.return", map[string]interface{}{"id": r.EntityID, "reason": "Excess test", "lines": []quantityLine{{f.product, 4}}}, 2))
	coreErrorCode(t, err, "conflict")
	if !reflect.DeepEqual(before, coreView(t, e)) {
		t.Fatal("excess return changed sale")
	}
	coreExecute(t, e, cashier, "sale.return", map[string]interface{}{"id": r.EntityID, "reason": "Remaining test return", "lines": []quantityLine{{f.product, 3}}}, 2)
	v = coreView(t, e)
	if v.Sales[0].Status != "returned" || v.Sales[0].Refunded != 4500 || coreQuantity(v, f.store, f.product) != 10 {
		t.Fatal("full return did not exactly reverse the sale")
	}
}

func TestCoreRoleScopeAndCostRedaction(t *testing.T) {
	e := NewMemoryEngine()
	defer e.Close()
	f := coreSetup(t, e)
	coreStock(t, e, f.store, f.product, 4)
	coreStock(t, e, f.other, f.product, 4)
	cashier := Actor{ID: "test-cashier", Role: "cashier", LocationID: f.store}
	for _, action := range []string{"product.create", "purchase.create", "stock.adjust", "demo.seed"} {
		_, err := e.Execute(cashier, coreMakeCommand(t, action, map[string]interface{}{}, 0))
		coreErrorCode(t, err, "forbidden")
	}
	_, err := e.Execute(cashier, coreMakeCommand(t, "sale.post", map[string]interface{}{"locationId": f.other, "paymentMethod": "card", "lines": []map[string]interface{}{{"productId": f.product, "quantity": 1}}}, 0))
	coreErrorCode(t, err, "forbidden")
	_, err = e.Execute(Actor{ID: "test-warehouse", Role: "warehouse"}, coreMakeCommand(t, "sale.post", map[string]interface{}{}, 0))
	coreErrorCode(t, err, "forbidden")
	_, err = e.Execute(Actor{ID: "test-viewer", Role: "viewer"}, coreMakeCommand(t, "stock.adjust", map[string]interface{}{}, 0))
	coreErrorCode(t, err, "forbidden")
	coreExecute(t, e, coreAdmin, "sale.post", map[string]interface{}{"locationId": f.other, "paymentMethod": "card", "lines": []map[string]interface{}{{"productId": f.product, "quantity": 1}}}, 0)
	coreExecute(t, e, cashier, "sale.post", map[string]interface{}{"locationId": f.store, "paymentMethod": "cash", "lines": []map[string]interface{}{{"productId": f.product, "quantity": 1}}}, 0)
	v, err := e.View(cashier)
	if err != nil {
		t.Fatal(err)
	}
	if len(v.Locations) != 1 || len(v.Sales) != 1 || v.Sales[0].LocationID != f.store || v.Sales[0].Lines[0].UnitCost != 0 || len(v.Purchases) != 0 || v.Summary.StockValue != 0 {
		t.Fatal("cashier view leaked scope or purchase costs")
	}
	for _, p := range v.Products {
		if p.Cost != 0 {
			t.Fatal("cashier product cost leaked")
		}
	}
	_, _, err = e.Report(cashier, "purchases")
	coreErrorCode(t, err, "forbidden")
	h, rows, err := e.Report(cashier, "stock")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(strings.Join(h, ","), "Cost") || len(rows) != 2 {
		t.Fatal("cashier stock export leaked costs or locations")
	}
	viewer := Actor{ID: "scoped-viewer", Role: "viewer", LocationID: f.other}
	_, rows, err = e.Report(viewer, "sales")
	if err != nil || len(rows) != 1 || rows[0][2] != f.other {
		t.Fatal("scoped sales report leaked records")
	}
}

func TestCoreIdempotencyAndFailedCommandsDoNotAdvance(t *testing.T) {
	e := NewMemoryEngine()
	defer e.Close()
	f := coreSetup(t, e)
	c := coreMakeCommand(t, "stock.adjust", map[string]interface{}{"locationId": f.store, "productId": f.product, "quantity": 5, "reason": "Test counted opening"}, 0)
	r, err := e.Execute(coreAdmin, c)
	if err != nil {
		t.Fatal(err)
	}
	replay, err := e.Execute(coreAdmin, c)
	if err != nil || !replay.Replay || replay.Revision != r.Revision {
		t.Fatal("exact retry was not replayed")
	}
	changed := c
	changed.Payload = []byte(fmt.Sprintf(`{"reason":"Changed","quantity":6,"productId":%q,"locationId":%q}`, f.product, f.store))
	_, err = e.Execute(coreAdmin, changed)
	coreErrorCode(t, err, "conflict")
	_, err = e.Execute(Actor{ID: "different-operator", Role: "admin"}, c)
	coreErrorCode(t, err, "conflict")
	before := coreView(t, e)
	bad := coreMakeCommand(t, "purchase.create", map[string]interface{}{"supplierId": f.supplier, "locationId": f.store, "lines": []map[string]interface{}{{"productId": f.product, "quantity": math.MaxInt64, "unitPrice": 2}}}, 0)
	_, err = e.Execute(coreAdmin, bad)
	coreErrorCode(t, err, "validation")
	bad = coreMakeCommand(t, "stock.adjust", map[string]interface{}{"locationId": f.store, "productId": f.product, "quantity": 1, "reason": "Unknown field test", "unexpected": true}, 0)
	_, err = e.Execute(coreAdmin, bad)
	coreErrorCode(t, err, "validation")
	if !reflect.DeepEqual(before, coreView(t, e)) {
		t.Fatal("rejected command changed revision, audit or ledger")
	}
}

func TestCoreGlobalStockCountRejectsStaleAndNegativeCounts(t *testing.T) {
	e := NewMemoryEngine()
	defer e.Close()
	f := coreSetup(t, e)
	coreStock(t, e, f.store, f.product, 5)
	version := coreView(t, e).Revision
	coreStock(t, e, f.store, f.second, 2)
	p := map[string]interface{}{"locationId": f.store, "lines": []quantityLine{{f.product, 3}}, "reason": "Test count"}
	_, err := e.Execute(coreAdmin, coreMakeCommand(t, "stock.count", p, version))
	coreErrorCode(t, err, "conflict")
	coreExecute(t, e, coreAdmin, "stock.count", p, coreView(t, e).Revision)
	if coreQuantity(coreView(t, e), f.store, f.product) != 3 {
		t.Fatal("count did not post exact difference")
	}
	p["lines"] = []quantityLine{{f.product, -1}}
	_, err = e.Execute(coreAdmin, coreMakeCommand(t, "stock.count", p, coreView(t, e).Revision))
	coreErrorCode(t, err, "validation")
	before := coreView(t, e)
	p["lines"] = []map[string]string{{"productId": f.product}}
	_, err = e.Execute(coreAdmin, coreMakeCommand(t, "stock.count", p, before.Revision))
	coreErrorCode(t, err, "validation")
	if !reflect.DeepEqual(before, coreView(t, e)) {
		t.Fatal("omitted counted quantity silently reset stock")
	}
}

func TestCoreConcurrentSalesCannotOversell(t *testing.T) {
	e := NewMemoryEngine()
	defer e.Close()
	f := coreSetup(t, e)
	coreStock(t, e, f.store, f.product, 10)
	var success int64
	var wg sync.WaitGroup
	for i := 0; i < 32; i++ {
		c := coreMakeCommand(t, "sale.post", map[string]interface{}{"locationId": f.store, "paymentMethod": "cash", "lines": []map[string]interface{}{{"productId": f.product, "quantity": 1}}}, 0)
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := e.Execute(coreAdmin, c); err == nil {
				atomic.AddInt64(&success, 1)
			}
		}()
	}
	wg.Wait()
	v := coreView(t, e)
	if success != 10 || len(v.Sales) != 10 || coreQuantity(v, f.store, f.product) != 0 || v.Summary.SalesTotal != 12500 {
		t.Fatalf("oversell or inconsistent totals: successes=%d", success)
	}
	var ledger int64
	for _, m := range v.Movements {
		if m.LocationID == f.store && m.ProductID == f.product {
			ledger += m.Quantity
		}
	}
	if ledger != 0 {
		t.Fatal("ledger does not match final stock")
	}
}

func TestCoreDemoSeedUsesLedgerAndHasEmptyProjectGuard(t *testing.T) {
	e := NewMemoryEngine()
	defer e.Close()
	coreExecute(t, e, coreAdmin, "demo.seed", map[string]interface{}{}, 0)
	v := coreView(t, e)
	if len(v.Products) != 2 || len(v.Locations) != 2 || len(v.Suppliers) != 1 || len(v.Movements) != 4 || v.Revision != 1 {
		t.Fatal("demo data did not use business and ledger paths")
	}
	_, err := e.Execute(coreAdmin, coreMakeCommand(t, "demo.seed", map[string]interface{}{}, 0))
	coreErrorCode(t, err, "conflict")
}

func TestCoreRetryCannotRestoreAnOldCashierLocation(t *testing.T) {
	e := NewMemoryEngine()
	defer e.Close()
	f := coreSetup(t, e)
	coreStock(t, e, f.store, f.product, 2)
	actor := Actor{ID: "movable-cashier", Role: "cashier", LocationID: f.store}
	command := coreMakeCommand(t, "sale.post", map[string]interface{}{
		"locationId": f.store, "paymentMethod": "cash",
		"lines": []map[string]interface{}{{"productId": f.product, "quantity": 1}},
	}, 0)
	if _, err := e.Execute(actor, command); err != nil {
		t.Fatal(err)
	}
	actor.LocationID = f.other
	_, err := e.Execute(actor, command)
	coreErrorCode(t, err, "forbidden")
}

func TestCoreViewCopiesAndCumulativeMoneyBounds(t *testing.T) {
	e := NewMemoryEngine()
	defer e.Close()
	f := coreSetup(t, e)
	v := coreView(t, e)
	v.Products[0].Name = "Changed outside engine"
	if coreView(t, e).Products[0].Name == v.Products[0].Name {
		t.Fatal("view exposed mutable state")
	}
	coreExecute(t, e, coreAdmin, "product.update", map[string]interface{}{
		"id": f.product, "name": "Large-value item", "unit": "unit", "price": 1,
		"cost": maxBusinessInteger, "reorderPoint": 0, "active": true,
	}, 1)
	coreStock(t, e, f.store, f.product, 1)
	before := coreView(t, e)
	_, err := e.Execute(coreAdmin, coreMakeCommand(t, "stock.adjust", map[string]interface{}{
		"locationId": f.other, "productId": f.product, "quantity": 1, "reason": "Aggregate valuation overflow test",
	}, 0))
	coreErrorCode(t, err, "validation")
	if !reflect.DeepEqual(before, coreView(t, e)) {
		t.Fatal("aggregate money overflow changed ledger or revision")
	}
}

func TestCoreBrowserIntegerLimitsRejectUnsafeInputsAndComputedTotals(t *testing.T) {
	e := NewMemoryEngine()
	defer e.Close()
	f := coreSetup(t, e)
	before := coreView(t, e)
	for _, quantity := range []int64{maxBusinessInteger + 1, math.MaxInt64} {
		_, err := e.Execute(coreAdmin, coreMakeCommand(t, "stock.adjust", map[string]interface{}{
			"locationId": f.store, "productId": f.product, "quantity": quantity, "reason": "Unsafe quantity test",
		}, 0))
		coreErrorCode(t, err, "validation")
		if !reflect.DeepEqual(before, coreView(t, e)) {
			t.Fatal("unsafe quantity changed stock, audit or revision")
		}
	}
	_, err := e.Execute(coreAdmin, coreMakeCommand(t, "product.update", map[string]interface{}{
		"id": f.product, "name": "Unsafe price", "unit": "unit", "price": maxBusinessInteger + 1,
		"cost": 1, "reorderPoint": 0, "active": true,
	}, 1))
	coreErrorCode(t, err, "validation")
	if !reflect.DeepEqual(before, coreView(t, e)) {
		t.Fatal("unsafe product input changed the catalog")
	}
	coreExecute(t, e, coreAdmin, "product.update", map[string]interface{}{
		"id": f.product, "name": "Boundary-price item", "unit": "unit", "price": maxBusinessInteger,
		"cost": 0, "reorderPoint": 0, "active": true,
	}, 1)
	coreStock(t, e, f.store, f.product, 2)
	before = coreView(t, e)
	_, err = e.Execute(coreAdmin, coreMakeCommand(t, "sale.post", map[string]interface{}{
		"locationId": f.store, "paymentMethod": "cash", "lines": []map[string]interface{}{
			{"productId": f.product, "quantity": 2, "unitDiscount": 0},
		},
	}, 0))
	coreErrorCode(t, err, "validation")
	if !reflect.DeepEqual(before, coreView(t, e)) {
		t.Fatal("unsafe computed sale total partially posted stock")
	}
}

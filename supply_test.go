package main

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

func supplyActor(f coreFixture) Actor {
	return Actor{ID: "outlet-operator", Role: "cashier", LocationID: f.store}
}

func supplyWarehouse() Actor { return Actor{ID: "warehouse-operator", Role: "warehouse"} }

func supplyRequest(t *testing.T, e *Engine, f coreFixture, lines []quantityLine) string {
	t.Helper()
	return coreExecute(t, e, supplyActor(f), "supply.create", map[string]interface{}{
		"sourceId": f.warehouse, "locationId": f.store, "lines": lines, "note": "Synthetic outlet replenishment",
	}, 0).EntityID
}

func supplyRecord(t *testing.T, e *Engine, id string) SupplyOrder {
	t.Helper()
	for _, order := range coreView(t, e).SupplyOrders {
		if order.ID == id {
			return order
		}
	}
	t.Fatal("supply order missing")
	return SupplyOrder{}
}

func TestSupplyApprovalDispatchAndPartialOutletReceipt(t *testing.T) {
	e := NewMemoryEngine()
	defer e.Close()
	f := coreSetup(t, e)
	coreStock(t, e, f.warehouse, f.product, 20)
	coreStock(t, e, f.warehouse, f.second, 10)
	id := supplyRequest(t, e, f, []quantityLine{{f.product, 10}, {f.second, 4}})
	coreExecute(t, e, supplyWarehouse(), "supply.approve", map[string]string{"id": id}, 1)
	order := supplyRecord(t, e, id)
	if order.Status != "approved" || order.TransferID == "" || coreQuantity(coreView(t, e), f.warehouse, f.product) != 20 {
		t.Fatal("approval did not prepare a stock-neutral linked draft")
	}
	coreExecute(t, e, supplyWarehouse(), "supply.dispatch", map[string]string{"id": id}, 2)
	v := coreView(t, e)
	if coreQuantity(v, f.warehouse, f.product) != 10 || v.Summary.InTransitQuantity != 14 {
		t.Fatal("dispatch did not debit real stock into transit")
	}
	receipt := coreMakeCommand(t, "supply.receive", map[string]interface{}{"id": id, "lines": []quantityLine{{f.product, 3}}}, 3)
	r, err := e.Execute(supplyActor(f), receipt)
	if err != nil {
		t.Fatal(err)
	}
	replay, err := e.Execute(supplyActor(f), receipt)
	if err != nil || !replay.Replay || replay.Revision != r.Revision {
		t.Fatal("outlet receipt retry was not replayed")
	}
	order = supplyRecord(t, e, id)
	if order.Status != "partial" || order.Version != 4 || order.Lines[0].Received != 3 || coreQuantity(coreView(t, e), f.store, f.product) != 3 {
		t.Fatal("partial receipt lost order progress or credited stock twice")
	}
	before := coreView(t, e)
	_, err = e.Execute(supplyActor(f), coreMakeCommand(t, "supply.receive", map[string]interface{}{"id": id, "lines": []quantityLine{{f.product, 1}}}, 3))
	coreErrorCode(t, err, "conflict")
	_, err = e.Execute(supplyActor(f), coreMakeCommand(t, "supply.receive", map[string]interface{}{"id": id, "lines": []quantityLine{{f.product, 1}, {f.second, 5}}}, 4))
	coreErrorCode(t, err, "conflict")
	if !reflect.DeepEqual(before, coreView(t, e)) {
		t.Fatal("stale or excess receipt changed stock, audit or request history")
	}
	coreExecute(t, e, supplyActor(f), "supply.receive", map[string]interface{}{"id": id, "lines": []quantityLine{{f.product, 7}, {f.second, 4}}}, 4)
	order = supplyRecord(t, e, id)
	v = coreView(t, e)
	if order.Status != "received" || order.Version != 5 || coreQuantity(v, f.store, f.product) != 10 || coreQuantity(v, f.store, f.second) != 4 || v.Summary.InTransitQuantity != 0 {
		t.Fatal("final receipt did not close the linked transfer exactly")
	}
}

func TestSupplyScopeRolesAndMinimalWarehouseChoices(t *testing.T) {
	e := NewMemoryEngine()
	defer e.Close()
	f := coreSetup(t, e)
	id := supplyRequest(t, e, f, []quantityLine{{f.product, 2}})
	actor := supplyActor(f)
	v, err := e.View(actor)
	if err != nil {
		t.Fatal(err)
	}
	if len(v.SupplySources) != 1 || v.SupplySources[0].ID != f.warehouse || len(v.SupplyOrders) != 1 || len(v.Locations) != 1 {
		t.Fatal("cashier did not receive scoped orders and minimal warehouse choices")
	}
	encoded, _ := json.Marshal(v.SupplySources)
	var choices []map[string]interface{}
	if err := json.Unmarshal(encoded, &choices); err != nil || len(choices[0]) != 3 {
		t.Fatal("warehouse choices contain fields beyond id, code and name")
	}
	for _, balance := range v.Balances {
		if balance.LocationID != f.store {
			t.Fatal("warehouse options leaked a warehouse balance")
		}
	}
	for _, p := range v.Products {
		if p.Cost != 0 {
			t.Fatal("supply page leaked purchase cost")
		}
	}
	other := Actor{ID: "other-outlet-operator", Role: "cashier", LocationID: f.other}
	otherView, err := e.View(other)
	if err != nil || len(otherView.SupplyOrders) != 0 {
		t.Fatal("another outlet can see this order")
	}
	_, err = e.Execute(other, coreMakeCommand(t, "supply.cancel", map[string]string{"id": id, "reason": "Wrong outlet test"}, 1))
	coreErrorCode(t, err, "forbidden")
	_, err = e.Execute(other, coreMakeCommand(t, "supply.create", map[string]interface{}{"sourceId": f.warehouse, "locationId": f.store, "lines": []quantityLine{{f.product, 1}}}, 0))
	coreErrorCode(t, err, "forbidden")
	_, err = e.Execute(actor, coreMakeCommand(t, "supply.approve", map[string]string{"id": id}, 1))
	coreErrorCode(t, err, "forbidden")
	_, err = e.Execute(Actor{ID: "supply-viewer", Role: "viewer"}, coreMakeCommand(t, "supply.create", map[string]interface{}{}, 0))
	coreErrorCode(t, err, "forbidden")
	v.SupplyOrders[0].Lines[0].Quantity = 999
	if supplyRecord(t, e, id).Lines[0].Quantity != 2 {
		t.Fatal("supply view exposed mutable order lines")
	}
	actor.LocationID = f.other
	request := coreMakeCommand(t, "supply.create", map[string]interface{}{"sourceId": f.warehouse, "locationId": f.store, "lines": []quantityLine{{f.product, 1}}}, 0)
	actor.LocationID = f.store
	if _, err := e.Execute(actor, request); err != nil {
		t.Fatal(err)
	}
	actor.LocationID = f.other
	_, err = e.Execute(actor, request)
	coreErrorCode(t, err, "forbidden")
}

func TestSupplyLinkedTransfersCannotBypassOrderState(t *testing.T) {
	e := NewMemoryEngine()
	defer e.Close()
	f := coreSetup(t, e)
	coreStock(t, e, f.warehouse, f.product, 10)
	id := supplyRequest(t, e, f, []quantityLine{{f.product, 8}})
	coreExecute(t, e, supplyWarehouse(), "supply.approve", map[string]string{"id": id}, 1)
	order := supplyRecord(t, e, id)
	for _, action := range []string{"transfer.dispatch", "transfer.receive", "transfer.cancel"} {
		payload := map[string]interface{}{"id": order.TransferID}
		if action == "transfer.receive" {
			payload["lines"] = []quantityLine{{f.product, 1}}
		}
		if action == "transfer.cancel" {
			payload["reason"] = "Bypass test"
		}
		before := coreView(t, e)
		_, err := e.Execute(supplyWarehouse(), coreMakeCommand(t, action, payload, 1))
		coreErrorCode(t, err, "conflict")
		if !reflect.DeepEqual(before, coreView(t, e)) {
			t.Fatal("direct transfer action changed linked stock or order")
		}
	}
	coreExecute(t, e, supplyWarehouse(), "supply.dispatch", map[string]string{"id": id}, 2)
	coreExecute(t, e, supplyActor(f), "supply.receive", map[string]interface{}{"id": id, "lines": []quantityLine{{f.product, 3}}}, 3)
	_, err := e.Execute(supplyActor(f), coreMakeCommand(t, "supply.cancel", map[string]string{"id": id, "reason": "Cannot return warehouse transit from outlet"}, 4))
	coreErrorCode(t, err, "forbidden")
	coreExecute(t, e, supplyWarehouse(), "supply.cancel", map[string]string{"id": id, "reason": "Remaining stock returned to warehouse"}, 4)
	v := coreView(t, e)
	order = supplyRecord(t, e, id)
	if order.Status != "cancelled" || order.Lines[0].Received != 3 || coreQuantity(v, f.warehouse, f.product) != 7 || coreQuantity(v, f.store, f.product) != 3 || v.Summary.InTransitQuantity != 0 {
		t.Fatal("cancellation did not preserve received stock and return remaining transit")
	}
}

func TestSupplyDispatchShortageIsAtomicAndCashierCanWithdrawBeforeDispatch(t *testing.T) {
	e := NewMemoryEngine()
	defer e.Close()
	f := coreSetup(t, e)
	coreStock(t, e, f.warehouse, f.product, 1)
	id := supplyRequest(t, e, f, []quantityLine{{f.product, 3}, {f.second, 2}})
	coreExecute(t, e, supplyWarehouse(), "supply.approve", map[string]string{"id": id}, 1)
	before := coreView(t, e)
	_, err := e.Execute(supplyWarehouse(), coreMakeCommand(t, "supply.dispatch", map[string]string{"id": id}, 2))
	coreErrorCode(t, err, "conflict")
	if !reflect.DeepEqual(before, coreView(t, e)) {
		t.Fatal("failed dispatch changed a leg, version or order status")
	}
	coreExecute(t, e, supplyActor(f), "supply.cancel", map[string]string{"id": id, "reason": "Outlet withdraws before dispatch"}, 2)
	if supplyRecord(t, e, id).Status != "cancelled" || coreQuantity(coreView(t, e), f.warehouse, f.product) != 1 {
		t.Fatal("withdrawing an approved order changed stock")
	}
}

func TestSupplyRejectsInvalidLinesAndLocationKinds(t *testing.T) {
	e := NewMemoryEngine()
	defer e.Close()
	f := coreSetup(t, e)
	before := coreView(t, e)
	for _, lines := range [][]quantityLine{{{f.product, 0}}, {{f.product, -1}}, {{f.product, 1}, {f.product, 1}}, {{f.product, maxBusinessInteger + 1}}} {
		_, err := e.Execute(supplyActor(f), coreMakeCommand(t, "supply.create", map[string]interface{}{"sourceId": f.warehouse, "locationId": f.store, "lines": lines}, 0))
		coreErrorCode(t, err, "validation")
	}
	_, err := e.Execute(coreAdmin, coreMakeCommand(t, "supply.create", map[string]interface{}{"sourceId": f.store, "locationId": f.other, "lines": []quantityLine{{f.product, 1}}}, 0))
	coreErrorCode(t, err, "validation")
	_, err = e.Execute(coreAdmin, coreMakeCommand(t, "supply.create", map[string]interface{}{"sourceId": f.warehouse, "locationId": f.warehouse, "lines": []quantityLine{{f.product, 1}}}, 0))
	coreErrorCode(t, err, "validation")
	if !reflect.DeepEqual(before, coreView(t, e)) {
		t.Fatal("invalid supply request changed state")
	}
}

func TestSupplyWALAndSnapshotRestartKeepLinkedReceiptAndReplay(t *testing.T) {
	dir := t.TempDir()
	e, err := OpenEngine(dir)
	if err != nil {
		t.Fatal(err)
	}
	f := coreSetup(t, e)
	coreStock(t, e, f.warehouse, f.product, 9)
	id := supplyRequest(t, e, f, []quantityLine{{f.product, 7}})
	coreExecute(t, e, supplyWarehouse(), "supply.approve", map[string]string{"id": id}, 1)
	coreExecute(t, e, supplyWarehouse(), "supply.dispatch", map[string]string{"id": id}, 2)
	command := coreMakeCommand(t, "supply.receive", map[string]interface{}{"id": id, "lines": []quantityLine{{f.product, 2}}}, 3)
	if _, err := e.Execute(supplyActor(f), command); err != nil {
		t.Fatal(err)
	}
	before := coreView(t, e)
	coreCrash(t, e)
	e, err = OpenEngine(dir)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(before, coreView(t, e)) {
		t.Fatal("WAL replay changed linked supply order or stock")
	}
	if replay, err := e.Execute(supplyActor(f), command); err != nil || !replay.Replay {
		t.Fatal("receipt idempotency was not preserved after restart")
	}
	if err := e.Close(); err != nil {
		t.Fatal(err)
	}
	e, err = OpenEngine(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	if !reflect.DeepEqual(before, coreView(t, e)) {
		t.Fatal("snapshot changed linked supply state")
	}
	cashierView, err := e.View(supplyActor(f))
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, event := range cashierView.Audit {
		if strings.HasPrefix(event.Action, "supply.") && event.EntityID == id {
			found = true
		}
	}
	if !found {
		t.Fatal("outlet did not receive its scoped supply audit history")
	}
}

func TestSupplyRequestedUnitIsPreservedBeforeAnyStockMoves(t *testing.T) {
	e := NewMemoryEngine()
	defer e.Close()
	f := coreSetup(t, e)
	supplyRequest(t, e, f, []quantityLine{{f.product, 3}})
	before := coreView(t, e)
	_, err := e.Execute(coreAdmin, coreMakeCommand(t, "product.update", map[string]any{
		"id": f.product, "name": "Test item", "unit": "box", "active": true,
	}, 1))
	coreErrorCode(t, err, "conflict")
	if !reflect.DeepEqual(before, coreView(t, e)) {
		t.Fatal("Changing the unit altered an existing order or catalog record")
	}
}

package main

import (
	"encoding/json"
	"fmt"
	"reflect"
	"testing"
)

func recipeTestProduct(t *testing.T, engine *Engine, sku string, cost int64) string {
	t.Helper()
	return coreExecute(t, engine, coreAdmin, "product.create", map[string]interface{}{"sku": sku, "name": sku, "unit": "unit", "price": 10000, "cost": cost, "reorderPoint": 0}, 0).EntityID
}

func recipeTestCreate(t *testing.T, engine *Engine, code string, yield int64, menu string, lines []RecipeLine) string {
	t.Helper()
	return coreExecute(t, engine, coreAdmin, "recipe.create", map[string]interface{}{"code": code, "name": code, "yieldPortions": yield, "menuProductId": menu, "lines": lines}, 0).EntityID
}

func recipeTestCost(t *testing.T, engine *Engine, id string) RecipeCost {
	t.Helper()
	for _, cost := range coreView(t, engine).RecipeCosts {
		if cost.RecipeID == id {
			return cost
		}
	}
	t.Fatal("recipe cost missing from view")
	return RecipeCost{}
}

func recipeTestPurchase(t *testing.T, engine *Engine, f coreFixture, product string, quantity, price int64) string {
	t.Helper()
	purchase := coreExecute(t, engine, coreAdmin, "purchase.create", map[string]interface{}{"supplierId": f.supplier, "locationId": f.warehouse, "lines": []map[string]interface{}{{"productId": product, "quantity": quantity, "unitPrice": price}}}, 0).EntityID
	coreExecute(t, engine, coreAdmin, "purchase.submit", map[string]string{"id": purchase}, 1)
	return purchase
}

func TestRecipeReceiptUpdatesFutureHPPPreservesPostedSalesAndCatalog(t *testing.T) {
	engine := NewMemoryEngine()
	f := coreSetup(t, engine)
	ingredient := recipeTestProduct(t, engine, "INGREDIENT", 4000)
	menu := recipeTestProduct(t, engine, "MENU", 900)
	coreStock(t, engine, f.store, menu, 20)
	recipe := recipeTestCreate(t, engine, "BATCH", 12, menu, []RecipeLine{{ProductID: ingredient, Quantity: 12}})
	before := recipeTestCost(t, engine, recipe)
	if before.BatchCost != 48000 || before.PortionCost != 4000 || before.ExactBatchCost != "48000" || before.MarginPerPortion != 6000 {
		t.Fatalf("unexpected opening recipe HPP: %+v", before)
	}
	salePayload := map[string]interface{}{"locationId": f.store, "paymentMethod": "cash", "lines": []map[string]interface{}{{"productId": menu, "quantity": 2, "unitDiscount": 0}}}
	firstSale := coreExecute(t, engine, coreAdmin, "sale.post", salePayload, 0).EntityID
	purchase := recipeTestPurchase(t, engine, f, ingredient, 4, 4500)
	// A partial actual receipt is already the newest valid supplier price.
	coreExecute(t, engine, coreAdmin, "purchase.receive", map[string]interface{}{"id": purchase, "lines": []quantityLine{{ingredient, 1}}}, 2)
	after := recipeTestCost(t, engine, recipe)
	if after.BatchCost != 54000 || after.PortionCost != 4500 || after.MarginPerPortion != 5500 {
		t.Fatalf("actual receipt did not update HPP: %+v", after)
	}
	secondSale := coreExecute(t, engine, coreAdmin, "sale.post", salePayload, 0).EntityID
	if engine.state.Sales[firstSale].Lines[0].UnitCost != 4000 || engine.state.Sales[secondSale].Lines[0].UnitCost != 4500 {
		t.Fatal("historical or future sale HPP snapshot is wrong")
	}
	if engine.state.Products[ingredient].Cost != 4000 || engine.state.Products[menu].Cost != 900 {
		t.Fatal("recipe costing overwrote catalog or stock valuation costs")
	}
	coreExecute(t, engine, coreAdmin, "sale.return", map[string]interface{}{"id": firstSale, "reason": "Test partial return", "lines": []quantityLine{{menu, 1}}}, 1)
	if engine.state.Sales[firstSale].Lines[0].UnitCost != 4000 || engine.state.Sales[firstSale].Refunded != 10000 || coreQuantity(coreView(t, engine), f.store, menu) != 17 {
		t.Fatal("partial return repriced the original sale or restored incorrect stock")
	}
	if coreQuantity(coreView(t, engine), f.warehouse, ingredient) != 1 {
		t.Fatal("costing-only recipe unexpectedly consumed ingredient inventory")
	}
}

func TestRecipeActivationUsesPriorActualReceiptsAndLegacyWALReplays(t *testing.T) {
	dir := t.TempDir()
	engine, err := OpenEngine(dir)
	if err != nil {
		t.Fatal(err)
	}
	f := coreSetup(t, engine)
	ingredient := recipeTestProduct(t, engine, "RAW", 4000)
	menu := recipeTestProduct(t, engine, "MENU", 700)
	coreStock(t, engine, f.store, menu, 5)
	purchase := recipeTestPurchase(t, engine, f, ingredient, 2, 4500)
	coreExecute(t, engine, coreAdmin, "purchase.receive", map[string]interface{}{"id": purchase, "lines": []quantityLine{{ingredient, 2}}}, 2)
	sale := coreExecute(t, engine, coreAdmin, "sale.post", map[string]interface{}{"locationId": f.store, "paymentMethod": "card", "lines": []map[string]interface{}{{"productId": menu, "quantity": 1}}}, 0).EntityID
	if engine.state.Recipes != nil || engine.state.IngredientCosts != nil || engine.state.Sales[sale].Lines[0].UnitCost != 700 {
		t.Fatal("feature-free legacy commands changed their state or cost behavior")
	}
	before := coreView(t, engine)
	coreCrash(t, engine)
	engine, err = OpenEngine(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer engine.Close()
	if !reflect.DeepEqual(before, coreView(t, engine)) || engine.state.Recipes != nil || engine.state.IngredientCosts != nil {
		t.Fatal("feature-free WAL no longer replays equivalently")
	}
	// A drafted expensive purchase must not become a receipt cost reference.
	recipeTestPurchase(t, engine, f, ingredient, 1, 9000)
	recipe := recipeTestCreate(t, engine, "USE-HISTORY", 12, menu, []RecipeLine{{ProductID: ingredient, Quantity: 12}})
	if cost := recipeTestCost(t, engine, recipe); cost.BatchCost != 54000 || cost.PortionCost != 4500 {
		t.Fatal("activation ignored prior actual receipts or used an unreceived order")
	}
	if engine.state.Sales[sale].Lines[0].UnitCost != 700 {
		t.Fatal("binding repriced a pre-feature sale")
	}
}

func TestRecipeSubrecipeFractionsRoundOnlyAtFinalAmounts(t *testing.T) {
	engine := NewMemoryEngine()
	ingredient := recipeTestProduct(t, engine, "ONE", 1)
	sub := recipeTestCreate(t, engine, "THIRDS", 3, "", []RecipeLine{{ProductID: ingredient, Quantity: 1}})
	whole := recipeTestCreate(t, engine, "THREE-PORTIONS", 1, "", []RecipeLine{{RecipeID: sub, Quantity: 3}})
	two := recipeTestCreate(t, engine, "TWO-PORTIONS", 1, "", []RecipeLine{{RecipeID: sub, Quantity: 2}})
	half := recipeTestCreate(t, engine, "HALF", 2, "", []RecipeLine{{ProductID: ingredient, Quantity: 1}})
	if cost := recipeTestCost(t, engine, sub); cost.PortionCost != 0 || cost.ExactPortionCost != "1/3" {
		t.Fatal("third portion did not retain exact fraction")
	}
	if cost := recipeTestCost(t, engine, whole); cost.BatchCost != 1 || cost.ExactBatchCost != "1" {
		t.Fatal("intermediate portion rounding introduced nested cost drift")
	}
	if cost := recipeTestCost(t, engine, two); cost.BatchCost != 1 || cost.ExactBatchCost != "2/3" {
		t.Fatal("two-thirds did not round nearest-half-up at final display")
	}
	if cost := recipeTestCost(t, engine, half); cost.PortionCost != 1 || cost.ExactPortionCost != "1/2" {
		t.Fatal("exact half must round up")
	}
}

func TestRecipeCycleStaleVersionDuplicateBindingAndAtomicBounds(t *testing.T) {
	engine := NewMemoryEngine()
	ingredient := recipeTestProduct(t, engine, "RAW", 10)
	menu := recipeTestProduct(t, engine, "MENU", 7)
	first := recipeTestCreate(t, engine, "FIRST", 1, menu, []RecipeLine{{ProductID: ingredient, Quantity: 1}})
	second := recipeTestCreate(t, engine, "SECOND", 1, "", []RecipeLine{{RecipeID: first, Quantity: 1}})
	before, _ := json.Marshal(coreView(t, engine))
	bad := []Command{
		coreMakeCommand(t, "recipe.update", map[string]interface{}{"id": first, "name": "Cycle", "yieldPortions": 1, "menuProductId": menu, "active": true, "lines": []RecipeLine{{RecipeID: second, Quantity: 1}}}, 1),
		coreMakeCommand(t, "recipe.create", map[string]interface{}{"code": "DUPLICATE-MENU", "name": "Duplicate", "yieldPortions": 1, "menuProductId": menu, "lines": []RecipeLine{{ProductID: ingredient, Quantity: 1}}}, 0),
		coreMakeCommand(t, "recipe.create", map[string]interface{}{"code": "ZERO-YIELD", "name": "Invalid", "yieldPortions": 0, "lines": []RecipeLine{{ProductID: ingredient, Quantity: 1}}}, 0),
		coreMakeCommand(t, "recipe.create", map[string]interface{}{"code": "TOO-LARGE", "name": "Invalid", "yieldPortions": 1, "lines": []RecipeLine{{ProductID: ingredient, Quantity: maxBusinessInteger}}}, 0),
		coreMakeCommand(t, "recipe.create", map[string]interface{}{"code": "DUPLICATE-LINE", "name": "Invalid", "yieldPortions": 1, "lines": []RecipeLine{{ProductID: ingredient, Quantity: 1}, {ProductID: ingredient, Quantity: 2}}}, 0),
		coreMakeCommand(t, "recipe.update", map[string]interface{}{"id": first, "name": "Stale", "yieldPortions": 1, "menuProductId": menu, "active": true, "lines": []RecipeLine{{ProductID: ingredient, Quantity: 1}}}, 9),
	}
	for _, command := range bad {
		if _, err := engine.Execute(coreAdmin, command); err == nil {
			t.Fatalf("invalid recipe accepted: %s", command.Action)
		}
		after, _ := json.Marshal(coreView(t, engine))
		if string(before) != string(after) {
			t.Fatal("failed recipe command changed state, costing or revision")
		}
	}
}

func TestRecipeDepthBoundSurvivesMemoizedLeafFirstTraversal(t *testing.T) {
	engine := NewMemoryEngine()
	ingredient := recipeTestProduct(t, engine, "ONE", 1)
	previous := recipeTestCreate(t, engine, "LEVEL-1", 1, "", []RecipeLine{{ProductID: ingredient, Quantity: 1}})
	for level := 2; level <= maximumRecipeDepth; level++ {
		previous = recipeTestCreate(t, engine, fmt.Sprintf("LEVEL-%d", level), 1, "", []RecipeLine{{RecipeID: previous, Quantity: 1}})
	}
	before := coreView(t, engine).Revision
	_, err := engine.Execute(coreAdmin, coreMakeCommand(t, "recipe.create", map[string]interface{}{"code": "ONE-LEVEL-TOO-MANY", "name": "Deep recipe", "yieldPortions": 1, "lines": []RecipeLine{{RecipeID: previous, Quantity: 1}}}, 0))
	if err == nil || coreView(t, engine).Revision != before {
		t.Fatal("cached child cost bypassed the recipe depth bound")
	}
}

func TestRecipeReceiptMetadataUsesMovementSequenceWithEqualTimestamps(t *testing.T) {
	s := emptyCoreState()
	s.Sequence = 20
	s.Products["raw-a"] = &Product{ID: "raw-a", Cost: 1, Active: true}
	s.Products["raw-b"] = &Product{ID: "raw-b", Cost: 1, Active: true}
	s.Purchases["receipt-one"] = &Purchase{ID: "receipt-one", Lines: []PurchaseLine{{ProductID: "raw-a", UnitPrice: 10}, {ProductID: "raw-b", UnitPrice: 20}}}
	s.Purchases["receipt-two"] = &Purchase{ID: "receipt-two", Lines: []PurchaseLine{{ProductID: "raw-a", UnitPrice: 30}}}
	at := "2026-01-01T00:00:00Z"
	s.Movements = []Movement{{Sequence: 10, ProductID: "raw-a", Quantity: 1, Kind: "purchase.receipt", Reference: "receipt-one", At: at}, {Sequence: 11, ProductID: "raw-b", Quantity: 1, Kind: "purchase.receipt", Reference: "receipt-one", At: at}, {Sequence: 15, ProductID: "raw-a", Quantity: 1, Kind: "purchase.receipt", Reference: "receipt-two", At: at}}
	if err := s.initializeRecipeReceiptCosts(); err != nil {
		t.Fatal(err)
	}
	if s.IngredientCosts["raw-a"].UnitCost != 30 || s.IngredientCosts["raw-a"].ReceiptSequence != 15 || s.IngredientCosts["raw-b"].ReceiptSequence != 11 {
		t.Fatal("equal timestamps displaced deterministic latest receipt sequence")
	}
	seeded := s.IngredientCosts["raw-b"]
	s.Recipes = map[string]*Recipe{"recipe-one": {ID: "recipe-one", Code: "ONE", Name: "One", Active: true, Version: 1, YieldPortions: 1, Lines: []RecipeLine{{ProductID: "raw-b", Quantity: 1}}}}
	if err := s.recordRecipeReceipt(s.Purchases["receipt-one"], []quantityLine{{"raw-b", 1}}, at); err != nil {
		t.Fatal(err)
	}
	if s.IngredientCosts["raw-b"] != seeded {
		t.Fatal("activation and receipt hook disagree on the same movement metadata")
	}
}

func TestRecipePurchaseCostOverflowRejectsReceiptWithoutStockMutation(t *testing.T) {
	engine := NewMemoryEngine()
	f := coreSetup(t, engine)
	ingredient := recipeTestProduct(t, engine, "RAW", 1)
	recipeTestCreate(t, engine, "TWO", 1, "", []RecipeLine{{ProductID: ingredient, Quantity: 2}})
	purchase := recipeTestPurchase(t, engine, f, ingredient, 1, maxBusinessInteger)
	before := coreView(t, engine)
	_, err := engine.Execute(coreAdmin, coreMakeCommand(t, "purchase.receive", map[string]interface{}{"id": purchase, "lines": []quantityLine{{ingredient, 1}}}, 2))
	if err == nil || !reflect.DeepEqual(before, coreView(t, engine)) {
		t.Fatal("overflowing receipt partially changed stock, purchase or recipe costs")
	}
}

func TestRecipeDurabilityAndReadPermissions(t *testing.T) {
	dir := t.TempDir()
	engine, err := OpenEngine(dir)
	if err != nil {
		t.Fatal(err)
	}
	f := coreSetup(t, engine)
	ingredient := recipeTestProduct(t, engine, "RAW", 4000)
	recipe := recipeTestCreate(t, engine, "BATCH", 12, "", []RecipeLine{{ProductID: ingredient, Quantity: 12}})
	purchase := recipeTestPurchase(t, engine, f, ingredient, 1, 4500)
	coreExecute(t, engine, coreAdmin, "purchase.receive", map[string]interface{}{"id": purchase, "lines": []quantityLine{{ingredient, 1}}}, 2)
	before := coreView(t, engine)
	coreCrash(t, engine)
	engine, err = OpenEngine(dir)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(before, coreView(t, engine)) || recipeTestCost(t, engine, recipe).PortionCost != 4500 {
		t.Fatal("recipe WAL restart changed costs or references")
	}
	if err := engine.Close(); err != nil {
		t.Fatal(err)
	}
	engine, err = OpenEngine(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer engine.Close()
	if !reflect.DeepEqual(before, coreView(t, engine)) {
		t.Fatal("recipe snapshot restart changed persisted state")
	}
	for _, actor := range []Actor{{ID: "cashier-local", Role: "cashier", LocationID: f.store}, {ID: "scoped-viewer", Role: "viewer", LocationID: f.store}} {
		view, err := engine.View(actor)
		if err != nil || len(view.Recipes) != 0 || len(view.RecipeCosts) != 0 || len(view.IngredientCosts) != 0 {
			t.Fatal("recipe costs or cross-location purchase references leaked to a scoped role", err)
		}
	}
	for _, role := range []string{"warehouse", "viewer", "cashier"} {
		actor := Actor{ID: "restricted-local", Role: role}
		if role == "cashier" {
			actor.LocationID = f.store
		}
		_, err := engine.Execute(actor, coreMakeCommand(t, "recipe.create", map[string]interface{}{"code": "DENIED", "name": "Denied", "yieldPortions": 1, "lines": []RecipeLine{{ProductID: ingredient, Quantity: 1}}}, 0))
		coreErrorCode(t, err, "forbidden")
	}
}

func TestRecipeVersionedUpdateReplayAndInactiveBindingFallback(t *testing.T) {
	engine := NewMemoryEngine()
	ingredient := recipeTestProduct(t, engine, "RAW", 4000)
	menu := recipeTestProduct(t, engine, "MENU", 900)
	id := recipeTestCreate(t, engine, "BATCH", 12, menu, []RecipeLine{{ProductID: ingredient, Quantity: 12}})
	command := coreMakeCommand(t, "recipe.update", map[string]interface{}{"id": id, "name": "Larger yield", "yieldPortions": 24, "menuProductId": menu, "active": true, "lines": []RecipeLine{{ProductID: ingredient, Quantity: 12}}}, 1)
	result, err := engine.Execute(coreAdmin, command)
	if err != nil || recipeTestCost(t, engine, id).PortionCost != 2000 || engine.state.Recipes[id].Version != 2 {
		t.Fatal("versioned recipe update failed", err)
	}
	replay, err := engine.Execute(coreAdmin, command)
	if err != nil || !replay.Replay || replay.Revision != result.Revision || engine.state.Recipes[id].Version != 2 {
		t.Fatal("update retry was not idempotent", err)
	}
	_, err = engine.Execute(Actor{ID: coreAdmin.ID, Role: "warehouse"}, command)
	coreErrorCode(t, err, "forbidden")
	coreExecute(t, engine, coreAdmin, "recipe.update", map[string]interface{}{"id": id, "name": "Archived recipe", "yieldPortions": 24, "menuProductId": menu, "active": false, "lines": []RecipeLine{{ProductID: ingredient, Quantity: 12}}}, 2)
	if cost, err := engine.state.recipeSaleUnitCost(menu); err != nil || cost != 900 {
		t.Fatal("inactive binding did not return to unchanged catalog fallback", err)
	}
}

func TestRecipeReferencedUnitsCannotBeReinterpretedByCatalogEdit(t *testing.T) {
	engine := NewMemoryEngine()
	ingredient := recipeTestProduct(t, engine, "RAW", 4000)
	menu := recipeTestProduct(t, engine, "MENU", 900)
	recipeTestCreate(t, engine, "BATCH", 12, menu, []RecipeLine{{ProductID: ingredient, Quantity: 12}})
	for _, productID := range []string{ingredient, menu} {
		product := engine.state.Products[productID]
		payload := map[string]interface{}{"id": product.ID, "name": product.Name, "unit": "g", "price": product.Price, "cost": product.Cost, "reorderPoint": product.ReorderPoint, "active": true}
		before := coreView(t, engine)
		if _, err := engine.Execute(coreAdmin, coreMakeCommand(t, "product.update", payload, product.Version)); err == nil || !reflect.DeepEqual(before, coreView(t, engine)) {
			t.Fatal("unit change reinterpreted saved recipe quantities or menu portion binding")
		}
		payload["unit"], payload["name"], payload["price"] = product.Unit, "Updated display name", product.Price+1
		coreExecute(t, engine, coreAdmin, "product.update", payload, product.Version)
		if engine.state.Products[productID].Name != "Updated display name" || engine.state.Products[productID].Price != product.Price+1 {
			t.Fatal("unchanged-unit name or price edit was incorrectly blocked")
		}
	}
	legacy := emptyCoreState()
	if err := validateRecipeUnitChange(legacy, "unused-product", "unit", "g"); err != nil {
		t.Fatal("pre-feature unreferenced product behavior changed")
	}
	legacy.IngredientCosts = map[string]IngredientCost{"tracked-product": {ProductID: "tracked-product", UnitCost: 1}}
	if err := validateRecipeUnitChange(legacy, "tracked-product", "unit", "g"); err == nil {
		t.Fatal("tracked receipt unit could be reinterpreted")
	}
}

package main

import (
	"encoding/json"
	"strings"
)

type quantityLine struct {
	ProductID string `json:"productId"`
	Quantity  int64  `json:"quantity"`
}

type receiptPayload struct {
	ID    string         `json:"id"`
	Lines []quantityLine `json:"lines"`
}

type reasonPayload struct {
	ID     string `json:"id"`
	Reason string `json:"reason"`
}

type outcome struct {
	id        string
	message   string
	locations []string
}

func completed(id, message string, locations ...string) (outcome, error) {
	return outcome{id, message, locations}, nil
}

func applyCommand(s *coreState, a Actor, c Command, at string) (Result, error) {
	o, err := s.apply(a, c, at)
	if err != nil {
		return Result{}, err
	}
	s.audit(a, c.Action, o.id, o.message, at, o.locations...)
	return Result{EntityID: o.id, Message: o.message}, nil
}

func validLines(lines []quantityLine) error {
	if len(lines) == 0 || len(lines) > 200 {
		return domainError("validation", "A transaction requires between 1 and 200 product lines")
	}
	seen := map[string]bool{}
	for _, l := range lines {
		if l.ProductID == "" || l.Quantity <= 0 || seen[l.ProductID] {
			return domainError("validation", "Each product must occur once with a positive quantity")
		}
		seen[l.ProductID] = true
	}
	return nil
}

func (s *coreState) apply(a Actor, c Command, at string) (outcome, error) {
	switch c.Action {
	case "supply.create", "supply.approve", "supply.dispatch", "supply.receive", "supply.cancel":
		return s.applySupply(a, c, at)
	case "recipe.create", "recipe.update":
		return s.applyRecipeCommand(a, c, at)
	case "location.create":
		var p struct{ Code, Name, Kind string }
		if err := decodePayload(c.Payload, &p); err != nil {
			return outcome{}, err
		}
		code, err := normalizeCode(p.Code)
		if err != nil {
			return outcome{}, err
		}
		name, err := cleanText(p.Name, 120)
		if err != nil {
			return outcome{}, err
		}
		if p.Kind != "warehouse" && p.Kind != "store" {
			return outcome{}, domainError("validation", "Location kind must be warehouse or store")
		}
		for _, l := range s.Locations {
			if l.Code == code {
				return outcome{}, domainError("conflict", "Location code already exists")
			}
		}
		id := s.id("location")
		s.Locations[id] = &Location{id, code, name, p.Kind, true, 1}
		return completed(id, "Location created", id)
	case "product.create":
		var p struct {
			SKU, Name, Unit string
			Price, Cost     int64
			ReorderPoint    int64 `json:"reorderPoint"`
		}
		if err := decodePayload(c.Payload, &p); err != nil {
			return outcome{}, err
		}
		sku, err := normalizeCode(p.SKU)
		if err != nil {
			return outcome{}, err
		}
		name, err := cleanText(p.Name, 120)
		if err != nil {
			return outcome{}, err
		}
		unit, err := cleanText(p.Unit, 16)
		if err != nil {
			return outcome{}, err
		}
		if p.Price < 0 || p.Cost < 0 || p.ReorderPoint < 0 {
			return outcome{}, domainError("validation", "Price, cost and reorder point cannot be negative")
		}
		for _, v := range s.Products {
			if v.SKU == sku {
				return outcome{}, domainError("conflict", "Product SKU already exists")
			}
		}
		id := s.id("product")
		s.Products[id] = &Product{id, sku, name, unit, p.Price, p.Cost, p.ReorderPoint, true, 1}
		return completed(id, "Product created")
	case "product.update":
		var p struct {
			ID, Name, Unit string
			Price, Cost    int64
			ReorderPoint   int64 `json:"reorderPoint"`
			Active         bool
		}
		if err := decodePayload(c.Payload, &p); err != nil {
			return outcome{}, err
		}
		v := s.Products[p.ID]
		if v == nil {
			return outcome{}, domainError("not_found", "Product was not found")
		}
		if err := checkVersion(c.ExpectedVersion, v.Version); err != nil {
			return outcome{}, err
		}
		name, err := cleanText(p.Name, 120)
		if err != nil {
			return outcome{}, err
		}
		unit, err := cleanText(p.Unit, 16)
		if err != nil {
			return outcome{}, err
		}
		if p.Price < 0 || p.Cost < 0 || p.ReorderPoint < 0 {
			return outcome{}, domainError("validation", "Price, cost and reorder point cannot be negative")
		}
		if unit != v.Unit {
			if err := validateRecipeUnitChange(s, v.ID, v.Unit, unit); err != nil {
				return outcome{}, err
			}
			for _, order := range s.SupplyOrders {
				for _, line := range order.Lines {
					if line.ProductID == v.ID {
						return outcome{}, domainError("conflict", "This unit is used on an outlet supply order. Create a new SKU for a different unit.")
					}
				}
			}
			for _, m := range s.Movements {
				if m.ProductID == v.ID {
					return outcome{}, domainError("conflict", "A product's base unit cannot change after stock movements")
				}
			}
		}
		v.Name, v.Unit, v.Price, v.Cost, v.ReorderPoint, v.Active = name, unit, p.Price, p.Cost, p.ReorderPoint, p.Active
		v.Version++
		return completed(v.ID, "Product updated")
	case "supplier.create":
		var p struct{ Code, Name string }
		if err := decodePayload(c.Payload, &p); err != nil {
			return outcome{}, err
		}
		code, err := normalizeCode(p.Code)
		if err != nil {
			return outcome{}, err
		}
		name, err := cleanText(p.Name, 120)
		if err != nil {
			return outcome{}, err
		}
		for _, v := range s.Suppliers {
			if v.Code == code {
				return outcome{}, domainError("conflict", "Supplier code already exists")
			}
		}
		id := s.id("supplier")
		s.Suppliers[id] = &Supplier{id, code, name, true, 1}
		return completed(id, "Supplier created")
	case "purchase.create":
		return s.createPurchase(c, at)
	case "purchase.submit", "purchase.receive", "purchase.cancel":
		return s.changePurchase(a, c, at)
	case "transfer.create":
		var p struct {
			FromID string         `json:"fromId"`
			ToID   string         `json:"toId"`
			Lines  []quantityLine `json:"lines"`
		}
		if err := decodePayload(c.Payload, &p); err != nil {
			return outcome{}, err
		}
		if err := validLines(p.Lines); err != nil {
			return outcome{}, err
		}
		if p.FromID == p.ToID {
			return outcome{}, domainError("validation", "Transfer locations must differ")
		}
		if _, err := s.activeLocation(p.FromID); err != nil {
			return outcome{}, err
		}
		if _, err := s.activeLocation(p.ToID); err != nil {
			return outcome{}, err
		}
		lines := make([]TransferLine, 0, len(p.Lines))
		for _, l := range p.Lines {
			if _, err := s.activeProduct(l.ProductID); err != nil {
				return outcome{}, err
			}
			lines = append(lines, TransferLine{ProductID: l.ProductID, Quantity: l.Quantity})
		}
		id := s.id("transfer")
		s.Transfers[id] = &Transfer{id, strings.ToUpper(id), p.FromID, p.ToID, "draft", lines, 1, at, at}
		return completed(id, "Transfer drafted", p.FromID, p.ToID)
	case "transfer.dispatch", "transfer.receive", "transfer.cancel":
		if err := guardSupplyTransferCommand(s, c); err != nil {
			return outcome{}, err
		}
		return s.changeTransfer(a, c, at)
	case "sale.post":
		return s.postSale(a, c, at)
	case "sale.return":
		return s.returnSale(a, c, at)
	case "stock.adjust":
		var p struct {
			LocationID string `json:"locationId"`
			ProductID  string `json:"productId"`
			Quantity   int64
			Reason     string
		}
		if err := decodePayload(c.Payload, &p); err != nil {
			return outcome{}, err
		}
		if _, err := s.activeLocation(p.LocationID); err != nil {
			return outcome{}, err
		}
		if _, err := s.activeProduct(p.ProductID); err != nil {
			return outcome{}, err
		}
		reason, err := cleanText(p.Reason, 200)
		if err != nil {
			return outcome{}, err
		}
		if p.Quantity == 0 {
			return outcome{}, domainError("validation", "Stock adjustment must be nonzero")
		}
		id := s.id("adjustment")
		if err := s.post(a, []Posting{{p.LocationID, p.ProductID, p.Quantity}}, "adjustment", id, at); err != nil {
			return outcome{}, err
		}
		return completed(id, "Stock adjusted: "+reason, p.LocationID)
	case "stock.count":
		var p struct {
			LocationID string `json:"locationId"`
			Lines      []struct {
				ProductID string `json:"productId"`
				Quantity  *int64 `json:"quantity"`
			} `json:"lines"`
			Reason string
		}
		if err := decodePayload(c.Payload, &p); err != nil {
			return outcome{}, err
		}
		if c.ExpectedVersion != s.Revision {
			return outcome{}, domainError("conflict", "Stock changed after this count began; refresh and count again")
		}
		if _, err := s.activeLocation(p.LocationID); err != nil {
			return outcome{}, err
		}
		reason, err := cleanText(p.Reason, 200)
		if err != nil {
			return outcome{}, err
		}
		if len(p.Lines) == 0 || len(p.Lines) > 200 {
			return outcome{}, domainError("validation", "Stock count requires between 1 and 200 lines")
		}
		seen := map[string]bool{}
		postings := []Posting{}
		for _, l := range p.Lines {
			if l.Quantity == nil || *l.Quantity < 0 || seen[l.ProductID] {
				return outcome{}, domainError("validation", "Each product needs an explicit nonnegative counted quantity")
			}
			seen[l.ProductID] = true
			if _, err := s.activeProduct(l.ProductID); err != nil {
				return outcome{}, err
			}
			postings = append(postings, Posting{p.LocationID, l.ProductID, *l.Quantity - s.Balances[StockKey(p.LocationID, l.ProductID)]})
		}
		id := s.id("count")
		if err := s.post(a, postings, "count", id, at); err != nil {
			return outcome{}, err
		}
		return completed(id, "Stock counted: "+reason, p.LocationID)
	case "demo.seed":
		var p struct{}
		if err := decodePayload(c.Payload, &p); err != nil {
			return outcome{}, err
		}
		if s.Revision != 0 || len(s.Products)+len(s.Locations)+len(s.Suppliers) != 0 {
			return outcome{}, domainError("conflict", "Demo data can only be created in an empty project")
		}
		return s.seed(a, at)
	default:
		return outcome{}, domainError("validation", "Unknown business action")
	}
}

func (s *coreState) createPurchase(c Command, at string) (outcome, error) {
	var p struct {
		SupplierID string `json:"supplierId"`
		LocationID string `json:"locationId"`
		Lines      []struct {
			ProductID string `json:"productId"`
			Quantity  int64
			UnitPrice int64 `json:"unitPrice"`
		} `json:"lines"`
	}
	if err := decodePayload(c.Payload, &p); err != nil {
		return outcome{}, err
	}
	if _, err := s.activeLocation(p.LocationID); err != nil {
		return outcome{}, err
	}
	supplier := s.Suppliers[p.SupplierID]
	if supplier == nil || !supplier.Active {
		return outcome{}, domainError("not_found", "Active supplier was not found")
	}
	qs := []quantityLine{}
	for _, l := range p.Lines {
		qs = append(qs, quantityLine{l.ProductID, l.Quantity})
	}
	if err := validLines(qs); err != nil {
		return outcome{}, err
	}
	lines := []PurchaseLine{}
	var total int64
	for _, l := range p.Lines {
		if _, err := s.activeProduct(l.ProductID); err != nil {
			return outcome{}, err
		}
		amount, err := checkedMultiply(l.Quantity, l.UnitPrice)
		if err != nil {
			return outcome{}, err
		}
		total, err = checkedAdd(total, amount)
		if err != nil {
			return outcome{}, err
		}
		lines = append(lines, PurchaseLine{ProductID: l.ProductID, Quantity: l.Quantity, UnitPrice: l.UnitPrice})
	}
	id := s.id("purchase")
	s.Purchases[id] = &Purchase{id, strings.ToUpper(id), p.SupplierID, p.LocationID, "draft", lines, total, 1, at, at}
	return completed(id, "Purchase drafted", p.LocationID)
}

func (s *coreState) changePurchase(a Actor, c Command, at string) (outcome, error) {
	var id string
	var receipt receiptPayload
	var cancel reasonPayload
	if c.Action == "purchase.receive" {
		if err := decodePayload(c.Payload, &receipt); err != nil {
			return outcome{}, err
		}
		id = receipt.ID
	} else if c.Action == "purchase.cancel" {
		if err := decodePayload(c.Payload, &cancel); err != nil {
			return outcome{}, err
		}
		id = cancel.ID
	} else {
		var p struct{ ID string }
		if err := decodePayload(c.Payload, &p); err != nil {
			return outcome{}, err
		}
		id = p.ID
	}
	v := s.Purchases[id]
	if v == nil {
		return outcome{}, domainError("not_found", "Purchase was not found")
	}
	if err := checkVersion(c.ExpectedVersion, v.Version); err != nil {
		return outcome{}, err
	}
	message := "Purchase submitted"
	switch c.Action {
	case "purchase.submit":
		if v.Status != "draft" {
			return outcome{}, domainError("conflict", "Only a draft purchase can be submitted")
		}
		v.Status = "submitted"
	case "purchase.receive":
		if v.Status != "submitted" && v.Status != "partial" {
			return outcome{}, domainError("conflict", "Purchase is not awaiting receipt")
		}
		if err := validLines(receipt.Lines); err != nil {
			return outcome{}, err
		}
		postings := []Posting{}
		for _, l := range receipt.Lines {
			idx := -1
			for i := range v.Lines {
				if v.Lines[i].ProductID == l.ProductID {
					idx = i
					break
				}
			}
			if idx < 0 || l.Quantity > v.Lines[idx].Quantity-v.Lines[idx].Received {
				return outcome{}, domainError("conflict", "Receipt exceeds a purchase line's remaining quantity")
			}
			if _, err := s.activeProduct(l.ProductID); err != nil {
				return outcome{}, err
			}
			v.Lines[idx].Received += l.Quantity
			postings = append(postings, Posting{v.LocationID, l.ProductID, l.Quantity})
		}
		if err := s.post(a, postings, "purchase.receipt", v.ID, at); err != nil {
			return outcome{}, err
		}
		v.Status = "received"
		for _, l := range v.Lines {
			if l.Received < l.Quantity {
				v.Status = "partial"
			}
		}
		if err := s.recordRecipeReceipt(v, receipt.Lines, at); err != nil {
			return outcome{}, err
		}
		message = "Purchase stock received"
	case "purchase.cancel":
		reason, err := cleanText(cancel.Reason, 200)
		if err != nil {
			return outcome{}, err
		}
		if v.Status != "draft" && v.Status != "submitted" {
			return outcome{}, domainError("conflict", "A purchase with received stock cannot be cancelled")
		}
		v.Status = "cancelled"
		message = "Purchase cancelled: " + reason
	}
	v.Version++
	v.UpdatedAt = at
	return completed(v.ID, message, v.LocationID)
}

func (s *coreState) changeTransfer(a Actor, c Command, at string) (outcome, error) {
	var id string
	var receipt receiptPayload
	var cancel reasonPayload
	if c.Action == "transfer.receive" {
		if err := decodePayload(c.Payload, &receipt); err != nil {
			return outcome{}, err
		}
		id = receipt.ID
	} else if c.Action == "transfer.cancel" {
		if err := decodePayload(c.Payload, &cancel); err != nil {
			return outcome{}, err
		}
		id = cancel.ID
	} else {
		var p struct{ ID string }
		if err := decodePayload(c.Payload, &p); err != nil {
			return outcome{}, err
		}
		id = p.ID
	}
	v := s.Transfers[id]
	if v == nil {
		return outcome{}, domainError("not_found", "Transfer was not found")
	}
	if err := checkVersion(c.ExpectedVersion, v.Version); err != nil {
		return outcome{}, err
	}
	postings := []Posting{}
	message := "Transfer dispatched"
	switch c.Action {
	case "transfer.dispatch":
		if v.Status != "draft" {
			return outcome{}, domainError("conflict", "Only a draft transfer can be dispatched")
		}
		for _, l := range v.Lines {
			postings = append(postings, Posting{v.FromID, l.ProductID, -l.Quantity})
		}
		v.Status = "dispatched"
	case "transfer.receive":
		if v.Status != "dispatched" && v.Status != "partial" {
			return outcome{}, domainError("conflict", "Transfer is not in transit")
		}
		if err := validLines(receipt.Lines); err != nil {
			return outcome{}, err
		}
		for _, l := range receipt.Lines {
			idx := -1
			for i := range v.Lines {
				if v.Lines[i].ProductID == l.ProductID {
					idx = i
					break
				}
			}
			if idx < 0 || l.Quantity > v.Lines[idx].Quantity-v.Lines[idx].Received {
				return outcome{}, domainError("conflict", "Receipt exceeds in-transit quantity")
			}
			v.Lines[idx].Received += l.Quantity
			postings = append(postings, Posting{v.ToID, l.ProductID, l.Quantity})
		}
		v.Status = "received"
		for _, l := range v.Lines {
			if l.Received != l.Quantity {
				v.Status = "partial"
			}
		}
		message = "Transfer stock received"
	case "transfer.cancel":
		reason, err := cleanText(cancel.Reason, 200)
		if err != nil {
			return outcome{}, err
		}
		if v.Status != "draft" && v.Status != "dispatched" && v.Status != "partial" {
			return outcome{}, domainError("conflict", "Transfer cannot be cancelled in its current state")
		}
		if v.Status != "draft" {
			for _, l := range v.Lines {
				if remaining := l.Quantity - l.Received; remaining > 0 {
					postings = append(postings, Posting{v.FromID, l.ProductID, remaining})
				}
			}
		}
		v.Status = "cancelled"
		message = "Transfer remaining stock returned: " + reason
	}
	if err := s.post(a, postings, c.Action, v.ID, at); err != nil {
		return outcome{}, err
	}
	v.Version++
	v.UpdatedAt = at
	return completed(v.ID, message, v.FromID, v.ToID)
}

func (s *coreState) postSale(a Actor, c Command, at string) (outcome, error) {
	var p struct {
		LocationID    string `json:"locationId"`
		PaymentMethod string `json:"paymentMethod"`
		Lines         []struct {
			ProductID    string `json:"productId"`
			Quantity     int64
			UnitDiscount int64 `json:"unitDiscount"`
		} `json:"lines"`
	}
	if err := decodePayload(c.Payload, &p); err != nil {
		return outcome{}, err
	}
	l, err := s.activeLocation(p.LocationID)
	if err != nil {
		return outcome{}, err
	}
	if l.Kind != "store" {
		return outcome{}, domainError("validation", "Sales must be posted at a store")
	}
	if err := checkScope(a, p.LocationID); err != nil {
		return outcome{}, err
	}
	if p.PaymentMethod != "cash" && p.PaymentMethod != "card" && p.PaymentMethod != "other" {
		return outcome{}, domainError("validation", "Payment method must be cash, card or other")
	}
	qs := []quantityLine{}
	for _, l := range p.Lines {
		qs = append(qs, quantityLine{l.ProductID, l.Quantity})
	}
	if err := validLines(qs); err != nil {
		return outcome{}, err
	}
	lines := []SaleLine{}
	postings := []Posting{}
	var total int64
	for _, l := range p.Lines {
		product, err := s.activeProduct(l.ProductID)
		if err != nil {
			return outcome{}, err
		}
		if l.UnitDiscount < 0 || l.UnitDiscount > product.Price {
			return outcome{}, domainError("validation", "Unit discount exceeds the original unit price")
		}
		amount, err := checkedMultiply(l.Quantity, product.Price-l.UnitDiscount)
		if err != nil {
			return outcome{}, err
		}
		total, err = checkedAdd(total, amount)
		if err != nil {
			return outcome{}, err
		}
		unitCost, err := s.recipeSaleUnitCost(product.ID)
		if err != nil {
			return outcome{}, err
		}
		lines = append(lines, SaleLine{ProductID: product.ID, Quantity: l.Quantity, UnitPrice: product.Price, UnitDiscount: l.UnitDiscount, UnitCost: unitCost})
		postings = append(postings, Posting{p.LocationID, product.ID, -l.Quantity})
	}
	id := s.id("sale")
	if err := s.post(a, postings, "sale", id, at); err != nil {
		return outcome{}, err
	}
	s.Sales[id] = &Sale{id, strings.ToUpper(id), p.LocationID, a.ID, "posted", p.PaymentMethod, lines, total, 0, 1, at, at}
	return completed(id, "Sale posted", p.LocationID)
}

func (s *coreState) returnSale(a Actor, c Command, at string) (outcome, error) {
	var p struct {
		ID, Reason string
		Lines      []quantityLine `json:"lines"`
	}
	if err := decodePayload(c.Payload, &p); err != nil {
		return outcome{}, err
	}
	v := s.Sales[p.ID]
	if v == nil {
		return outcome{}, domainError("not_found", "Sale was not found")
	}
	if err := checkScope(a, v.LocationID); err != nil {
		return outcome{}, err
	}
	if err := checkVersion(c.ExpectedVersion, v.Version); err != nil {
		return outcome{}, err
	}
	if v.Status == "returned" {
		return outcome{}, domainError("conflict", "Sale was already fully returned")
	}
	reason, err := cleanText(p.Reason, 200)
	if err != nil {
		return outcome{}, err
	}
	if err := validLines(p.Lines); err != nil {
		return outcome{}, err
	}
	postings := []Posting{}
	var refund int64
	for _, l := range p.Lines {
		idx := -1
		for i := range v.Lines {
			if v.Lines[i].ProductID == l.ProductID {
				idx = i
				break
			}
		}
		if idx < 0 || l.Quantity > v.Lines[idx].Quantity-v.Lines[idx].Returned {
			return outcome{}, domainError("conflict", "Return exceeds the sale's remaining quantity")
		}
		line := &v.Lines[idx]
		amount, err := checkedMultiply(l.Quantity, line.UnitPrice-line.UnitDiscount)
		if err != nil {
			return outcome{}, err
		}
		refund, err = checkedAdd(refund, amount)
		if err != nil {
			return outcome{}, err
		}
		line.Returned += l.Quantity
		postings = append(postings, Posting{v.LocationID, l.ProductID, l.Quantity})
	}
	if refund > v.Total-v.Refunded {
		return outcome{}, domainError("conflict", "Refund exceeds the original net sale")
	}
	if err := s.post(a, postings, "sale.return", v.ID, at); err != nil {
		return outcome{}, err
	}
	v.Refunded += refund
	v.Status = "returned"
	for _, l := range v.Lines {
		if l.Returned != l.Quantity {
			v.Status = "partial_return"
		}
	}
	v.Version++
	v.UpdatedAt = at
	return completed(v.ID, "Sale returned: "+reason, v.LocationID)
}

func (s *coreState) seed(a Actor, at string) (outcome, error) {
	run := func(action string, payload interface{}) (Result, error) {
		b, err := json.Marshal(payload)
		if err != nil {
			return Result{}, err
		}
		return applyCommand(s, a, Command{Action: action, Payload: b}, at)
	}
	w, err := run("location.create", map[string]interface{}{"code": "WH-01", "name": "Central warehouse", "kind": "warehouse"})
	if err != nil {
		return outcome{}, err
	}
	l, err := run("location.create", map[string]interface{}{"code": "ST-01", "name": "Sample store", "kind": "store"})
	if err != nil {
		return outcome{}, err
	}
	if _, err := run("supplier.create", map[string]interface{}{"code": "SUP-01", "name": "Sample supplier"}); err != nil {
		return outcome{}, err
	}
	for i, name := range []string{"Counter item", "Pantry item"} {
		product, err := run("product.create", map[string]interface{}{"sku": []string{"ITEM-A", "ITEM-B"}[i], "name": name, "unit": "unit", "price": int64(1200 + i*600), "cost": int64(700 + i*200), "reorderPoint": 10})
		if err != nil {
			return outcome{}, err
		}
		for _, stock := range []struct {
			id       string
			quantity int64
		}{{w.EntityID, 200}, {l.EntityID, 50}} {
			if _, err := run("stock.adjust", map[string]interface{}{"locationId": stock.id, "productId": product.EntityID, "quantity": stock.quantity, "reason": "Synthetic opening stock"}); err != nil {
				return outcome{}, err
			}
		}
	}
	return completed("demo", "Synthetic sample project created; no accounts were created")
}

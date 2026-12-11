package main

import (
	"sort"
	"strconv"
	"strings"
)

func sortedIDs[T any](values map[string]T) []string {
	ids := make([]string, 0, len(values))
	for id := range values {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids
}

func inScope(scope, location string) bool { return scope == "" || scope == location }

func summaryFor(s *coreState, actor Actor, scope string) (Summary, error) {
	var v Summary
	add := func(target *int64, amount int64) error {
		n, err := checkedAdd(*target, amount)
		if err == nil {
			*target = n
		}
		return err
	}
	for _, sale := range s.Sales {
		if !inScope(scope, sale.LocationID) {
			continue
		}
		if err := add(&v.SalesTotal, sale.Total); err != nil {
			return v, err
		}
		if err := add(&v.RefundTotal, sale.Refunded); err != nil {
			return v, err
		}
	}
	if actor.Role != "cashier" {
		for _, purchase := range s.Purchases {
			if !inScope(scope, purchase.LocationID) || purchase.Status == "cancelled" {
				continue
			}
			if err := add(&v.PurchaseTotal, purchase.Total); err != nil {
				return v, err
			}
			if purchase.Status != "received" {
				v.OpenPurchaseCount++
			}
		}
		for key, quantity := range s.Balances {
			parts := strings.SplitN(key, "\x1f", 2)
			if len(parts) != 2 || s.Products[parts[1]] == nil {
				return v, domainError("unavailable", "Stock references an unknown product")
			}
			if !inScope(scope, parts[0]) {
				continue
			}
			amount, err := checkedMultiply(quantity, s.Products[parts[1]].Cost)
			if err != nil {
				return v, err
			}
			if err := add(&v.StockValue, amount); err != nil {
				return v, err
			}
		}
		for _, transfer := range s.Transfers {
			if !inScope(scope, transfer.FromID) && !inScope(scope, transfer.ToID) {
				continue
			}
			if transfer.Status != "dispatched" && transfer.Status != "partial" {
				continue
			}
			for _, line := range transfer.Lines {
				if err := add(&v.InTransitQuantity, line.Quantity-line.Received); err != nil {
					return v, err
				}
			}
		}
	}
	for _, location := range s.Locations {
		if !location.Active || !inScope(scope, location.ID) {
			continue
		}
		for _, product := range s.Products {
			if product.Active && s.Balances[StockKey(location.ID, product.ID)] <= product.ReorderPoint {
				v.LowStockCount++
			}
		}
	}
	return v, nil
}

func (e *Engine) View(a Actor) (View, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if err := e.available(); err != nil {
		return View{}, err
	}
	if err := authorize(e.state, a, "view"); err != nil {
		return View{}, err
	}
	return viewFor(e.state, a)
}

func viewFor(s *coreState, a Actor) (View, error) {
	scope := scopeFor(a)
	v := View{
		Revision: s.Revision, Locations: []Location{}, Products: []Product{}, Suppliers: []Supplier{},
		Purchases: []Purchase{}, Transfers: []Transfer{}, Sales: []Sale{}, Balances: []Balance{},
		Movements: []Movement{}, Audit: []Audit{},
	}
	for _, id := range sortedIDs(s.Locations) {
		if inScope(scope, id) {
			v.Locations = append(v.Locations, *s.Locations[id])
		}
	}
	for _, id := range sortedIDs(s.Products) {
		p := *s.Products[id]
		if a.Role == "cashier" {
			p.Cost = 0
		}
		v.Products = append(v.Products, p)
	}
	if a.Role != "cashier" {
		for _, id := range sortedIDs(s.Suppliers) {
			v.Suppliers = append(v.Suppliers, *s.Suppliers[id])
		}
		for _, id := range sortedIDs(s.Purchases) {
			p := *s.Purchases[id]
			if inScope(scope, p.LocationID) {
				p.Lines = append([]PurchaseLine{}, p.Lines...)
				v.Purchases = append(v.Purchases, p)
			}
		}
		for _, id := range sortedIDs(s.Transfers) {
			t := *s.Transfers[id]
			if inScope(scope, t.FromID) || inScope(scope, t.ToID) {
				t.Lines = append([]TransferLine{}, t.Lines...)
				v.Transfers = append(v.Transfers, t)
			}
		}
	}
	for _, id := range sortedIDs(s.Sales) {
		sale := *s.Sales[id]
		if !inScope(scope, sale.LocationID) {
			continue
		}
		sale.Lines = append([]SaleLine{}, sale.Lines...)
		if a.Role == "cashier" {
			for i := range sale.Lines {
				sale.Lines[i].UnitCost = 0
			}
		}
		v.Sales = append(v.Sales, sale)
	}
	for _, location := range v.Locations {
		for _, product := range v.Products {
			v.Balances = append(v.Balances, Balance{location.ID, product.ID, s.Balances[StockKey(location.ID, product.ID)]})
		}
	}
	for _, m := range s.Movements {
		if inScope(scope, m.LocationID) {
			v.Movements = append(v.Movements, m)
		}
	}
	for _, row := range s.Audit {
		allowed := scope == ""
		for _, location := range s.AuditScopes[row.ID] {
			if location == scope {
				allowed = true
			}
		}
		if a.Role == "cashier" && !strings.HasPrefix(row.Action, "sale.") && !strings.HasPrefix(row.Action, "stock.") && !strings.HasPrefix(row.Action, "supply.") {
			allowed = false
		}
		if allowed {
			v.Audit = append(v.Audit, row)
		}
	}
	summary, err := summaryFor(s, a, scope)
	if err != nil {
		return View{}, err
	}
	populateSupplyView(s, a, &v)
	if err := populateRecipeView(s, a, &v); err != nil {
		return View{}, err
	}
	v.Summary = summary
	return v, nil
}

func number(v int64) string { return strconv.FormatInt(v, 10) }

func (e *Engine) Report(a Actor, name string) ([]string, [][]string, error) {
	if name == "purchases" && a.Role == "cashier" {
		return nil, nil, domainError("forbidden", "Cashiers cannot export purchase costs")
	}
	v, err := e.View(a)
	if err != nil {
		return nil, nil, err
	}
	rows := [][]string{}
	switch name {
	case "stock":
		headers := []string{"locationId", "productId", "sku", "product", "unit", "quantity"}
		if a.Role != "cashier" {
			headers = append(headers, "unitCost", "stockValue")
		}
		products := map[string]Product{}
		for _, p := range v.Products {
			products[p.ID] = p
		}
		for _, b := range v.Balances {
			p := products[b.ProductID]
			row := []string{b.LocationID, b.ProductID, p.SKU, p.Name, p.Unit, number(b.Quantity)}
			if a.Role != "cashier" {
				amount, err := checkedMultiply(b.Quantity, p.Cost)
				if err != nil {
					return nil, nil, err
				}
				row = append(row, number(p.Cost), number(amount))
			}
			rows = append(rows, row)
		}
		return headers, rows, nil
	case "sales":
		for _, sale := range v.Sales {
			rows = append(rows, []string{sale.ID, sale.Number, sale.LocationID, sale.Status, sale.PaymentMethod, number(sale.Total), number(sale.Refunded), number(sale.Total - sale.Refunded), sale.CreatedAt})
		}
		return []string{"id", "number", "locationId", "status", "paymentMethod", "total", "refunded", "netTotal", "createdAt"}, rows, nil
	case "purchases":
		for _, p := range v.Purchases {
			rows = append(rows, []string{p.ID, p.Number, p.SupplierID, p.LocationID, p.Status, number(p.Total), p.CreatedAt})
		}
		return []string{"id", "number", "supplierId", "locationId", "status", "total", "createdAt"}, rows, nil
	case "movements":
		for _, m := range v.Movements {
			rows = append(rows, []string{m.ID, strconv.FormatUint(m.Sequence, 10), m.LocationID, m.ProductID, number(m.Quantity), m.Kind, m.Reference, m.ActorID, m.At})
		}
		return []string{"id", "sequence", "locationId", "productId", "quantity", "kind", "reference", "actorId", "at"}, rows, nil
	case "audit":
		for _, row := range v.Audit {
			rows = append(rows, []string{row.ID, strconv.FormatUint(row.Sequence, 10), row.ActorID, row.Action, row.EntityID, row.Summary, row.At})
		}
		return []string{"id", "sequence", "actorId", "action", "entityId", "summary", "at"}, rows, nil
	default:
		return nil, nil, domainError("validation", "Unknown export report")
	}
}

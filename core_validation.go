package main

// Numeric DTOs are consumed by JavaScript clients. Business amounts retain their
// exact integer value in both Go and the browser; the reusable ledger primitive
// deliberately supports the wider checked int64 range independently.
const maxBusinessInteger int64 = 1<<53 - 1

func safeBusinessIntegers(values ...int64) error {
	for _, value := range values {
		if value > maxBusinessInteger || value < -maxBusinessInteger {
			return domainError("validation", "A business amount exceeds the exact browser integer range")
		}
	}
	return nil
}

// This validates the complete candidate before any WAL write, including totals
// that can exceed the limit even when every individual input is safe.
func validateBusinessState(s *coreState) error {
	if err := validateSupplyState(s); err != nil {
		return err
	}
	if err := validateRecipeState(s); err != nil {
		return err
	}
	for _, product := range s.Products {
		if err := safeBusinessIntegers(product.Price, product.Cost, product.ReorderPoint); err != nil {
			return err
		}
	}
	for _, purchase := range s.Purchases {
		if err := safeBusinessIntegers(purchase.Total); err != nil {
			return err
		}
		for _, line := range purchase.Lines {
			if err := safeBusinessIntegers(line.Quantity, line.Received, line.UnitPrice); err != nil {
				return err
			}
		}
	}
	for _, transfer := range s.Transfers {
		for _, line := range transfer.Lines {
			if err := safeBusinessIntegers(line.Quantity, line.Received); err != nil {
				return err
			}
		}
	}
	for _, sale := range s.Sales {
		if err := safeBusinessIntegers(sale.Total, sale.Refunded); err != nil {
			return err
		}
		for _, line := range sale.Lines {
			if err := safeBusinessIntegers(line.Quantity, line.Returned, line.UnitPrice, line.UnitDiscount, line.UnitCost); err != nil {
				return err
			}
		}
	}
	for _, quantity := range s.Balances {
		if err := safeBusinessIntegers(quantity); err != nil {
			return err
		}
	}
	for _, movement := range s.Movements {
		if err := safeBusinessIntegers(movement.Quantity); err != nil {
			return err
		}
	}
	summary, err := summaryFor(s, Actor{ID: "validation", Role: "admin"}, "")
	if err != nil {
		return err
	}
	return safeBusinessIntegers(summary.SalesTotal, summary.RefundTotal, summary.PurchaseTotal,
		summary.StockValue, summary.LowStockCount, summary.OpenPurchaseCount, summary.InTransitQuantity)
}

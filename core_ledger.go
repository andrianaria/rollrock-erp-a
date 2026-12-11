package main

import (
	"math"
	"strings"
)

type Posting struct {
	LocationID string
	ProductID  string
	Delta      int64
}

func StockKey(locationID, productID string) string { return locationID + "\x1f" + productID }

func domainError(code, message string) error { return &DomainError{Code: code, Message: message} }

func checkedAdd(a, b int64) (int64, error) {
	if (b > 0 && a > math.MaxInt64-b) || (b < 0 && a < math.MinInt64-b) {
		return 0, domainError("validation", "Integer addition exceeds the supported range")
	}
	return a + b, nil
}

func checkedMultiply(a, b int64) (int64, error) {
	if a < 0 || b < 0 {
		return 0, domainError("validation", "Money and unsigned quantities must be nonnegative")
	}
	if a != 0 && b > math.MaxInt64/a {
		return 0, domainError("validation", "Quantity multiplied by money exceeds the supported range")
	}
	return a * b, nil
}

// ApplyPostings validates the entire batch before modifying any balance. There is
// no partial debit when another leg is invalid, insufficient, or overflows.
func ApplyPostings(balances map[string]int64, postings []Posting) error {
	if balances == nil {
		return domainError("validation", "Balances must be initialized")
	}
	deltas := make(map[string]int64, len(postings))
	for _, p := range postings {
		if p.LocationID == "" || p.ProductID == "" || strings.ContainsRune(p.LocationID+p.ProductID, '\x1f') {
			return domainError("validation", "A posting needs unambiguous location and product identifiers")
		}
		key := StockKey(p.LocationID, p.ProductID)
		next, err := checkedAdd(deltas[key], p.Delta)
		if err != nil {
			return err
		}
		deltas[key] = next
	}
	for key, delta := range deltas {
		if balances[key] < 0 {
			return domainError("validation", "Existing stock cannot be negative")
		}
		next, err := checkedAdd(balances[key], delta)
		if err != nil {
			return err
		}
		if next < 0 {
			return domainError("conflict", "Insufficient stock for the complete transaction")
		}
	}
	for key, delta := range deltas {
		balances[key] += delta
	}
	return nil
}

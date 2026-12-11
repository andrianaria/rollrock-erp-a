package main

// Recipe quantities are integer product base units, or integer portions when
// RecipeID is set. Exactly one reference is required on every line.
type RecipeLine struct {
	ProductID string `json:"productId,omitempty"`
	RecipeID  string `json:"recipeId,omitempty"`
	Quantity  int64  `json:"quantity"`
}

type Recipe struct {
	ID            string       `json:"id"`
	Code          string       `json:"code"`
	Name          string       `json:"name"`
	YieldPortions int64        `json:"yieldPortions"`
	MenuProductID string       `json:"menuProductId"`
	Lines         []RecipeLine `json:"lines"`
	Active        bool         `json:"active"`
	Version       uint64       `json:"version"`
	CreatedAt     string       `json:"createdAt"`
	UpdatedAt     string       `json:"updatedAt"`
}

// IngredientCost is a costing reference, not an inventory valuation or a change
// to Product.Cost. The latest committed positive receipt wins globally.
type IngredientCost struct {
	ProductID       string `json:"productId"`
	UnitCost        int64  `json:"unitCost"`
	PurchaseID      string `json:"purchaseId"`
	ReceiptSequence uint64 `json:"receiptSequence"`
	UpdatedAt       string `json:"updatedAt"`
}

type RecipeCostLine struct {
	Kind           string `json:"kind"`
	ReferenceID    string `json:"referenceId"`
	Name           string `json:"name"`
	Quantity       int64  `json:"quantity"`
	Unit           string `json:"unit"`
	ExactUnitCost  string `json:"exactUnitCost"`
	ExactTotalCost string `json:"exactTotalCost"`
	CostSource     string `json:"costSource"`
}

type RecipeCost struct {
	RecipeID         string           `json:"recipeId"`
	BatchCost        int64            `json:"batchCost"`
	PortionCost      int64            `json:"portionCost"`
	ExactBatchCost   string           `json:"exactBatchCost"`
	ExactPortionCost string           `json:"exactPortionCost"`
	MenuPrice        int64            `json:"menuPrice"`
	MarginPerPortion int64            `json:"marginPerPortion"`
	Lines            []RecipeCostLine `json:"lines"`
}

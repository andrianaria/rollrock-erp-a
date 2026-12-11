package main

import (
	"math/big"
)

const maximumRecipeLines = 100
const maximumRecipeDepth = 32
const maximumRecipeCount = 1000
const maximumYieldPortions int64 = 1000000

// A changed unit would reinterpret saved recipe quantities or receipt prices.
// A separate SKU represents a different base unit; unchanged-unit edits remain
// available, and pre-feature products retain their previous behavior.
func validateRecipeUnitChange(s *coreState, productID, oldUnit, newUnit string) error {
	if oldUnit == newUnit {
		return nil
	}
	if _, tracked := s.IngredientCosts[productID]; tracked {
		return domainError("validation", "This base unit has a recipe receipt cost reference; create a new SKU for a different unit")
	}
	for _, recipe := range s.Recipes {
		if recipe.MenuProductID == productID {
			return domainError("validation", "This base unit is bound to a recipe portion; create a new SKU for a different unit")
		}
		for _, line := range recipe.Lines {
			if line.ProductID == productID {
				return domainError("validation", "This base unit is used by recipe quantities; create a new SKU for a different unit")
			}
		}
	}
	return nil
}

// Final monetary values use nearest-half-up. Nested recipes retain their full
// rational cost: rounding a subrecipe portion before multiplying would drift.
func roundedRecipeMoney(value *big.Rat) (int64, error) {
	if value.Sign() < 0 || value.Cmp(new(big.Rat).SetInt64(maxBusinessInteger)) > 0 {
		return 0, domainError("validation", "Recipe cost exceeds the exact monetary range")
	}
	quotient, remainder := new(big.Int), new(big.Int)
	quotient.QuoRem(value.Num(), value.Denom(), remainder)
	if new(big.Int).Lsh(remainder, 1).Cmp(value.Denom()) >= 0 {
		quotient.Add(quotient, big.NewInt(1))
	}
	if !quotient.IsInt64() || quotient.Int64() > maxBusinessInteger {
		return 0, domainError("validation", "Rounded recipe cost exceeds the exact monetary range")
	}
	return quotient.Int64(), nil
}

type recipeCalculator struct {
	state    *coreState
	visiting map[string]bool
	portions map[string]*big.Rat
	batches  map[string]*big.Rat
	heights  map[string]int
}

func newRecipeCalculator(state *coreState) *recipeCalculator {
	return &recipeCalculator{state: state, visiting: map[string]bool{}, portions: map[string]*big.Rat{}, batches: map[string]*big.Rat{}, heights: map[string]int{}}
}

func (s *coreState) ingredientUnitCost(productID string) (int64, string, error) {
	product := s.Products[productID]
	if product == nil {
		return 0, "", domainError("validation", "Recipe ingredient product was not found")
	}
	if cost, exists := s.IngredientCosts[productID]; exists {
		return cost.UnitCost, "latest receipt", nil
	}
	return product.Cost, "catalog fallback", nil
}

func (calculator *recipeCalculator) portion(id string, depth int) (*big.Rat, error) {
	if depth > maximumRecipeDepth {
		return nil, domainError("validation", "Recipe nesting exceeds 32 levels")
	}
	if calculator.visiting[id] {
		return nil, domainError("validation", "A recipe cannot contain itself through any subrecipe path")
	}
	if cached := calculator.portions[id]; cached != nil {
		if depth+calculator.heights[id] > maximumRecipeDepth {
			return nil, domainError("validation", "Recipe nesting exceeds 32 levels")
		}
		return new(big.Rat).Set(cached), nil
	}
	recipe := calculator.state.Recipes[id]
	if recipe == nil || recipe.YieldPortions <= 0 {
		return nil, domainError("validation", "A referenced recipe is missing or has an invalid yield")
	}
	calculator.visiting[id] = true
	defer delete(calculator.visiting, id)
	batch := new(big.Rat)
	height := 0
	for _, line := range recipe.Lines {
		var unitCost *big.Rat
		if line.ProductID != "" {
			cost, _, err := calculator.state.ingredientUnitCost(line.ProductID)
			if err != nil {
				return nil, err
			}
			unitCost = new(big.Rat).SetInt64(cost)
		} else {
			var err error
			unitCost, err = calculator.portion(line.RecipeID, depth+1)
			if err != nil {
				return nil, err
			}
			if childHeight := calculator.heights[line.RecipeID] + 1; childHeight > height {
				height = childHeight
			}
		}
		lineCost := new(big.Rat).Mul(unitCost, new(big.Rat).SetInt64(line.Quantity))
		batch.Add(batch, lineCost)
	}
	if _, err := roundedRecipeMoney(batch); err != nil {
		return nil, err
	}
	portion := new(big.Rat).Quo(batch, new(big.Rat).SetInt64(recipe.YieldPortions))
	if _, err := roundedRecipeMoney(portion); err != nil {
		return nil, err
	}
	calculator.batches[id] = new(big.Rat).Set(batch)
	calculator.portions[id] = new(big.Rat).Set(portion)
	calculator.heights[id] = height
	return portion, nil
}

func (calculator *recipeCalculator) costLine(line RecipeLine) (RecipeCostLine, error) {
	detail := RecipeCostLine{Quantity: line.Quantity}
	var unitCost *big.Rat
	if line.ProductID != "" {
		product := calculator.state.Products[line.ProductID]
		cost, source, err := calculator.state.ingredientUnitCost(line.ProductID)
		if err != nil {
			return detail, err
		}
		detail.Kind, detail.ReferenceID, detail.Name, detail.Unit, detail.CostSource = "product", product.ID, product.Name, product.Unit, source
		unitCost = new(big.Rat).SetInt64(cost)
	} else {
		recipe := calculator.state.Recipes[line.RecipeID]
		var err error
		unitCost, err = calculator.portion(line.RecipeID, 1)
		if err != nil {
			return detail, err
		}
		detail.Kind, detail.ReferenceID, detail.Name, detail.Unit, detail.CostSource = "recipe", recipe.ID, recipe.Name, "portion", "exact subrecipe"
	}
	detail.ExactUnitCost = unitCost.RatString()
	detail.ExactTotalCost = new(big.Rat).Mul(unitCost, new(big.Rat).SetInt64(line.Quantity)).RatString()
	return detail, nil
}

func validateRecipeState(s *coreState) error {
	if len(s.Recipes) > maximumRecipeCount {
		return domainError("validation", "The local recipe limit has been reached")
	}
	if len(s.Recipes) == 0 {
		if len(s.IngredientCosts) != 0 {
			return domainError("validation", "Ingredient cost references require a recipe workspace")
		}
		return nil
	}
	codes, menus := map[string]bool{}, map[string]bool{}
	for id, recipe := range s.Recipes {
		if recipe == nil || recipe.ID != id || !localCode.MatchString(recipe.Code) || recipe.Version == 0 || recipe.YieldPortions < 1 || recipe.YieldPortions > maximumYieldPortions || len(recipe.Lines) == 0 || len(recipe.Lines) > maximumRecipeLines {
			return domainError("validation", "Recipe identity, yield, version or component count is invalid")
		}
		if _, err := cleanText(recipe.Name, 120); err != nil {
			return err
		}
		if codes[recipe.Code] {
			return domainError("conflict", "Recipe code already exists")
		}
		codes[recipe.Code] = true
		if recipe.MenuProductID != "" {
			product := s.Products[recipe.MenuProductID]
			if product == nil || (recipe.Active && !product.Active) {
				return domainError("validation", "An active recipe requires an active menu product")
			}
			if recipe.Active && menus[recipe.MenuProductID] {
				return domainError("conflict", "A menu product can have only one active recipe")
			}
			if recipe.Active {
				menus[recipe.MenuProductID] = true
			}
		}
		seen := map[string]bool{}
		for _, line := range recipe.Lines {
			if (line.ProductID == "") == (line.RecipeID == "") || line.Quantity <= 0 || line.Quantity > maxBusinessInteger {
				return domainError("validation", "Each recipe line requires one reference and a positive exact whole quantity")
			}
			key := "product:" + line.ProductID
			if line.RecipeID != "" {
				key = "recipe:" + line.RecipeID
			}
			if seen[key] {
				return domainError("validation", "Combine duplicate ingredient or subrecipe quantities")
			}
			seen[key] = true
			if line.ProductID != "" {
				product := s.Products[line.ProductID]
				if product == nil || (recipe.Active && !product.Active) || line.ProductID == recipe.MenuProductID {
					return domainError("validation", "Use existing active ingredients distinct from the recipe's menu product")
				}
			} else {
				subrecipe := s.Recipes[line.RecipeID]
				if subrecipe == nil || (recipe.Active && !subrecipe.Active) {
					return domainError("validation", "An active recipe requires active subrecipes")
				}
			}
		}
	}
	for productID, cost := range s.IngredientCosts {
		if productID != cost.ProductID || s.Products[productID] == nil || cost.UnitCost < 0 || cost.UnitCost > maxBusinessInteger || s.Purchases[cost.PurchaseID] == nil || cost.ReceiptSequence == 0 || cost.ReceiptSequence > s.Sequence {
			return domainError("validation", "Ingredient receipt cost reference is invalid")
		}
	}
	calculator := newRecipeCalculator(s)
	for _, id := range sortedIDs(s.Recipes) {
		if _, err := calculator.portion(id, 1); err != nil {
			return err
		}
	}
	return nil
}

// Existing journals receive no new state or changed catalog costs until the
// first recipe command. At activation, actual receipt movement sequence provides
// the deterministic latest-price order, even when timestamps are identical.
func (s *coreState) initializeRecipeReceiptCosts() error {
	if s.IngredientCosts == nil {
		s.IngredientCosts = map[string]IngredientCost{}
	}
	for _, movement := range s.Movements {
		if movement.Kind != "purchase.receipt" || movement.Quantity <= 0 {
			continue
		}
		previous, exists := s.IngredientCosts[movement.ProductID]
		if exists && previous.ReceiptSequence >= movement.Sequence {
			continue
		}
		purchase := s.Purchases[movement.Reference]
		if purchase == nil {
			return domainError("validation", "Historical receipt is missing its purchase reference")
		}
		matched := false
		for _, line := range purchase.Lines {
			if line.ProductID == movement.ProductID {
				s.IngredientCosts[movement.ProductID] = IngredientCost{ProductID: movement.ProductID, UnitCost: line.UnitPrice, PurchaseID: purchase.ID, ReceiptSequence: movement.Sequence, UpdatedAt: movement.At}
				matched = true
				break
			}
		}
		if !matched {
			return domainError("validation", "Historical receipt has no matching purchase line")
		}
	}
	return nil
}

func (s *coreState) recordRecipeReceipt(purchase *Purchase, received []quantityLine, at string) error {
	if len(s.Recipes) == 0 {
		return nil
	}
	if s.IngredientCosts == nil {
		s.IngredientCosts = map[string]IngredientCost{}
	}
	needed := make(map[string]bool, len(received))
	for _, line := range received {
		needed[line.ProductID] = true
	}
	receiptMovements := make(map[string]Movement, len(received))
	for index := len(s.Movements) - 1; index >= 0 && len(receiptMovements) < len(needed); index-- {
		movement := s.Movements[index]
		if movement.Kind == "purchase.receipt" && movement.Reference == purchase.ID && movement.Quantity > 0 && movement.At == at && needed[movement.ProductID] {
			if _, exists := receiptMovements[movement.ProductID]; !exists {
				receiptMovements[movement.ProductID] = movement
			}
		}
	}
	for _, receivedLine := range received {
		if receivedLine.Quantity <= 0 {
			return domainError("validation", "A recipe cost update requires a positive receipt")
		}
		found := false
		for _, line := range purchase.Lines {
			if line.ProductID == receivedLine.ProductID {
				movement, exists := receiptMovements[line.ProductID]
				if !exists {
					return domainError("validation", "A receipt cost update requires its committed stock movement")
				}
				s.IngredientCosts[line.ProductID] = IngredientCost{ProductID: line.ProductID, UnitCost: line.UnitPrice, PurchaseID: purchase.ID, ReceiptSequence: movement.Sequence, UpdatedAt: movement.At}
				found = true
				break
			}
		}
		if !found {
			return domainError("validation", "Receipt product is absent from its purchase")
		}
	}
	return validateRecipeState(s)
}

func (s *coreState) recipeSaleUnitCost(productID string) (int64, error) {
	product := s.Products[productID]
	if product == nil {
		return 0, domainError("not_found", "Menu product was not found")
	}
	for _, id := range sortedIDs(s.Recipes) {
		recipe := s.Recipes[id]
		if recipe.Active && recipe.MenuProductID == productID {
			portion, err := newRecipeCalculator(s).portion(recipe.ID, 1)
			if err != nil {
				return 0, err
			}
			return roundedRecipeMoney(portion)
		}
	}
	return product.Cost, nil
}

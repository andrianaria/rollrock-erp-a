package main

func (s *coreState) applyRecipeCommand(actor Actor, command Command, at string) (outcome, error) {
	if actor.Role != "admin" && actor.Role != "manager" {
		return outcome{}, domainError("forbidden", "Only administrators and managers can edit recipes")
	}
	var payload struct {
		ID            string       `json:"id"`
		Code          string       `json:"code"`
		Name          string       `json:"name"`
		YieldPortions int64        `json:"yieldPortions"`
		MenuProductID string       `json:"menuProductId"`
		Lines         []RecipeLine `json:"lines"`
		Active        *bool        `json:"active"`
	}
	if err := decodePayload(command.Payload, &payload); err != nil {
		return outcome{}, err
	}
	name, err := cleanText(payload.Name, 120)
	if err != nil {
		return outcome{}, err
	}
	if payload.YieldPortions < 1 || payload.YieldPortions > maximumYieldPortions {
		return outcome{}, domainError("validation", "Yield must be between 1 and 1,000,000 whole portions")
	}
	switch command.Action {
	case "recipe.create":
		if payload.ID != "" || payload.Active != nil || command.ExpectedVersion != 0 {
			return outcome{}, domainError("validation", "A new recipe cannot specify an ID, active state or existing version")
		}
		code, err := normalizeCode(payload.Code)
		if err != nil {
			return outcome{}, err
		}
		if len(s.Recipes) == 0 {
			if err := s.initializeRecipeReceiptCosts(); err != nil {
				return outcome{}, err
			}
		}
		if s.Recipes == nil {
			s.Recipes = map[string]*Recipe{}
		}
		id := s.id("recipe")
		s.Recipes[id] = &Recipe{ID: id, Code: code, Name: name, YieldPortions: payload.YieldPortions, MenuProductID: payload.MenuProductID, Lines: append([]RecipeLine{}, payload.Lines...), Active: true, Version: 1, CreatedAt: at, UpdatedAt: at}
		if err := validateRecipeState(s); err != nil {
			return outcome{}, err
		}
		return completed(id, "Recipe created")
	case "recipe.update":
		recipe := s.Recipes[payload.ID]
		if recipe == nil {
			return outcome{}, domainError("not_found", "Recipe was not found")
		}
		if payload.Code != "" && payload.Code != recipe.Code {
			return outcome{}, domainError("validation", "Recipe codes remain fixed after creation")
		}
		if payload.Active == nil {
			return outcome{}, domainError("validation", "Specify whether the recipe is active")
		}
		if err := checkVersion(command.ExpectedVersion, recipe.Version); err != nil {
			return outcome{}, err
		}
		recipe.Name, recipe.YieldPortions, recipe.MenuProductID = name, payload.YieldPortions, payload.MenuProductID
		recipe.Lines, recipe.Active = append([]RecipeLine{}, payload.Lines...), *payload.Active
		recipe.Version++
		recipe.UpdatedAt = at
		if err := validateRecipeState(s); err != nil {
			return outcome{}, err
		}
		return completed(recipe.ID, "Recipe updated")
	default:
		return outcome{}, domainError("validation", "Unknown recipe action")
	}
}

func populateRecipeView(s *coreState, actor Actor, view *View) error {
	view.Recipes, view.RecipeCosts, view.IngredientCosts = []Recipe{}, []RecipeCost{}, []IngredientCost{}
	if actor.Role == "cashier" || (actor.Role == "viewer" && actor.LocationID != "") {
		return nil
	}
	calculator := newRecipeCalculator(s)
	for _, id := range sortedIDs(s.Recipes) {
		recipe := *s.Recipes[id]
		recipe.Lines = append([]RecipeLine{}, recipe.Lines...)
		portion, err := calculator.portion(id, 1)
		if err != nil {
			return err
		}
		batch := calculator.batches[id]
		batchCost, err := roundedRecipeMoney(batch)
		if err != nil {
			return err
		}
		portionCost, err := roundedRecipeMoney(portion)
		if err != nil {
			return err
		}
		cost := RecipeCost{RecipeID: id, BatchCost: batchCost, PortionCost: portionCost, ExactBatchCost: batch.RatString(), ExactPortionCost: portion.RatString(), Lines: []RecipeCostLine{}}
		if menu := s.Products[recipe.MenuProductID]; menu != nil {
			cost.MenuPrice, cost.MarginPerPortion = menu.Price, menu.Price-portionCost
		}
		for _, line := range recipe.Lines {
			detail, err := calculator.costLine(line)
			if err != nil {
				return err
			}
			cost.Lines = append(cost.Lines, detail)
		}
		view.Recipes = append(view.Recipes, recipe)
		view.RecipeCosts = append(view.RecipeCosts, cost)
	}
	for _, id := range sortedIDs(s.IngredientCosts) {
		view.IngredientCosts = append(view.IngredientCosts, s.IngredientCosts[id])
	}
	return nil
}

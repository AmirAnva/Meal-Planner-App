package main

import (
	"database/sql"
	"errors"
	"math"
	"sort"
	"strings"
)

var (
	ErrInvalidGroceryItem          = errors.New("invalid grocery item")
	ErrIncompleteRecipeIngredients = errors.New("selected recipe has ingredients without quantity or unit")
)

type GroceryRequirement struct {
	Ingredient       Ingredient `json:"ingredient"`
	RequiredQuantity float64    `json:"required_quantity"`
	Unit             string     `json:"unit"`
	PantryQuantity   float64    `json:"pantry_quantity"`
	PantryComparable bool       `json:"pantry_comparable"`
	MissingQuantity  float64    `json:"missing_quantity"`
	Status           string     `json:"status"`
}

func (r *SQLiteRepository) GetGroceryItem(id int) (GroceryItem, error) {
	return r.GetGroceryItemForAccount(0, id)
}

func (r *SQLiteRepository) GetGroceryItemForAccount(accountID int64, id int) (GroceryItem, error) {
	var item GroceryItem
	var ingredientID sql.NullInt64
	var name, unit sql.NullString
	var quantity sql.NullFloat64
	var purchased int
	err := r.db.QueryRow(`SELECT grocery_item_id, ingredient_id, name, quantity, unit, purchased FROM grocery_items WHERE account_id=? AND grocery_item_id=?`, accountID, id).Scan(&item.ID, &ingredientID, &name, &quantity, &unit, &purchased)
	if err != nil {
		return GroceryItem{}, err
	}
	if ingredientID.Valid {
		value := int(ingredientID.Int64)
		item.IngredientID = &value
	}
	if name.Valid {
		item.Name = &name.String
	}
	if quantity.Valid {
		item.Quantity = &quantity.Float64
	}
	if unit.Valid {
		item.Unit = &unit.String
	}
	item.Purchased = purchased != 0
	return item, nil
}

type unitInfo struct {
	family string
	factor float64
}

var units = map[string]unitInfo{
	"g": {"mass", 1}, "gram": {"mass", 1}, "grams": {"mass", 1}, "kg": {"mass", 1000}, "kilogram": {"mass", 1000}, "kilograms": {"mass", 1000},
	"mg": {"mass", .001}, "oz": {"mass", 28.349523125}, "ounce": {"mass", 28.349523125}, "ounces": {"mass", 28.349523125}, "lb": {"mass", 453.59237}, "lbs": {"mass", 453.59237}, "pound": {"mass", 453.59237}, "pounds": {"mass", 453.59237},
	"ml": {"volume", 1}, "milliliter": {"volume", 1}, "milliliters": {"volume", 1}, "l": {"volume", 1000}, "liter": {"volume", 1000}, "liters": {"volume", 1000},
	"tsp": {"volume", 4.92892159375}, "teaspoon": {"volume", 4.92892159375}, "teaspoons": {"volume", 4.92892159375}, "tbsp": {"volume", 14.78676478125}, "tablespoon": {"volume", 14.78676478125}, "tablespoons": {"volume", 14.78676478125}, "cup": {"volume", 236.5882365}, "cups": {"volume", 236.5882365},
	"each": {"count", 1}, "ea": {"count", 1}, "piece": {"count", 1}, "pieces": {"count", 1}, "whole": {"count", 1}, "pcs": {"count", 1}, "pc": {"count", 1}, "count": {"count", 1},
}

func unitConversion(from, to string) (float64, bool) {
	a, b := strings.ToLower(strings.TrimSpace(from)), strings.ToLower(strings.TrimSpace(to))
	if a == b {
		return 1, true
	}
	ua, oka := units[a]
	ub, okb := units[b]
	if oka && okb && ua.family == ub.family {
		return ua.factor / ub.factor, true
	}
	return 0, false
}

func (r *SQLiteRepository) GenerateGroceryRequirements(recipeIDs []int) ([]GroceryRequirement, error) {
	return r.GenerateGroceryRequirementsForAccount(0, recipeIDs)
}

func (r *SQLiteRepository) GenerateGroceryRequirementsForAccount(accountID int64, recipeIDs []int) ([]GroceryRequirement, error) {
	if len(recipeIDs) == 0 {
		return nil, ErrInvalidGroceryItem
	}
	occurrences := map[int]int{}
	orderedIDs := make([]int, 0, len(recipeIDs))
	for _, id := range recipeIDs {
		if id < 1 {
			return nil, ErrInvalidGroceryItem
		}
		if occurrences[id] == 0 {
			if _, err := r.GetRecipeForAccount(accountID, id); err != nil {
				return nil, err
			}
			orderedIDs = append(orderedIDs, id)
		}
		occurrences[id]++
	}
	grouped := map[int][]*GroceryRequirement{}
	for _, id := range orderedIDs {
		items, err := r.ListRecipeIngredientsForAccount(accountID, id)
		if err != nil {
			return nil, err
		}
		for _, item := range items {
			if item.Quantity == nil || item.Unit == nil || *item.Quantity <= 0 || math.IsNaN(*item.Quantity) || math.IsInf(*item.Quantity, 0) || strings.TrimSpace(*item.Unit) == "" {
				return nil, ErrIncompleteRecipeIngredients
			}
			requiredQuantity := *item.Quantity * float64(occurrences[id])
			var current *GroceryRequirement
			var factor float64
			for _, candidate := range grouped[item.IngredientID] {
				if converted, ok := unitConversion(*item.Unit, candidate.Unit); ok {
					current, factor = candidate, converted
					break
				}
			}
			if current == nil {
				grouped[item.IngredientID] = append(grouped[item.IngredientID], &GroceryRequirement{Ingredient: item.Ingredient, RequiredQuantity: requiredQuantity, Unit: strings.TrimSpace(*item.Unit), PantryComparable: true})
			} else {
				current.RequiredQuantity += requiredQuantity * factor
			}
		}
	}
	pantry, err := r.ListPantryItemsForAccount(accountID)
	if err != nil {
		return nil, err
	}
	for _, item := range pantry {
		requirements := grouped[item.IngredientID]
		if len(requirements) == 0 {
			continue
		}
		for _, req := range requirements {
			if item.Quantity == 0 {
				continue
			}
			pantryUnit := "each"
			if item.Unit != nil {
				pantryUnit = *item.Unit
			}
			if factor, ok := unitConversion(pantryUnit, req.Unit); ok {
				req.PantryQuantity = item.Quantity * factor
				continue
			}
			req.PantryComparable = false
			req.Status = "incomparable"
		}
	}
	result := []GroceryRequirement{}
	for _, requirements := range grouped {
		for _, req := range requirements {
			if !req.PantryComparable {
				req.MissingQuantity = 0
				result = append(result, *req)
				continue
			}
			req.MissingQuantity = math.Max(req.RequiredQuantity-req.PantryQuantity, 0)
			if req.MissingQuantity <= 1e-9 {
				req.MissingQuantity = 0
				req.Status = "available"
			} else if req.PantryQuantity > 0 {
				req.Status = "insufficient"
			} else {
				req.Status = "missing"
			}
			result = append(result, *req)
		}
	}
	sort.Slice(result, func(i, j int) bool {
		if result[i].Ingredient.Name == result[j].Ingredient.Name {
			return result[i].Unit < result[j].Unit
		}
		return strings.ToLower(result[i].Ingredient.Name) < strings.ToLower(result[j].Ingredient.Name)
	})
	return result, nil
}

func (r *SQLiteRepository) AddMissingRequirements(items []GroceryRequirement) ([]GroceryItem, error) {
	return r.AddMissingRequirementsForAccount(0, items)
}

func (r *SQLiteRepository) AddMissingRequirementsForAccount(accountID int64, items []GroceryRequirement) ([]GroceryItem, error) {
	tx, err := r.db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	added := make([]GroceryItem, 0, len(items))
	for _, req := range items {
		if req.MissingQuantity <= 0 || req.Status == "incomparable" {
			continue
		}
		ingredientID, quantity, unit, name := req.Ingredient.ID, req.MissingQuantity, req.Unit, req.Ingredient.Name
		item, err := upsertUnpurchasedGroceryItemTx(tx, accountID, GroceryItem{IngredientID: &ingredientID, Name: &name, Quantity: &quantity, Unit: &unit})
		if err != nil {
			return nil, err
		}
		added = append(added, item)
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return added, nil
}

func createGroceryItemTx(tx *sql.Tx, accountID int64, item GroceryItem) (GroceryItem, error) {
	validated, err := normalizeGroceryItem(item)
	if err != nil {
		return GroceryItem{}, err
	}
	if validated.IngredientID != nil {
		if err := ensureAccountIngredient(tx, accountID, *validated.IngredientID); err != nil {
			return GroceryItem{}, err
		}
	}
	result, err := tx.Exec(`INSERT INTO grocery_items(account_id,ingredient_id,name,quantity,unit,purchased) VALUES(?,?,?,?,?,?)`, accountID, validated.IngredientID, validated.Name, validated.Quantity, validated.Unit, validated.Purchased)
	if err != nil {
		return GroceryItem{}, err
	}
	id, err := result.LastInsertId()
	if err != nil {
		return GroceryItem{}, err
	}
	validated.ID = int(id)
	return validated, nil
}

func upsertUnpurchasedGroceryItemTx(tx *sql.Tx, accountID int64, item GroceryItem) (GroceryItem, error) {
	validated, err := normalizeGroceryItem(item)
	if err != nil {
		return GroceryItem{}, err
	}
	if validated.Purchased {
		return createGroceryItemTx(tx, accountID, validated)
	}

	nameKey := ""
	if validated.Name != nil {
		nameKey = strings.TrimSpace(*validated.Name)
	}
	var rows *sql.Rows
	if validated.IngredientID != nil {
		rows, err = tx.Query(
			`SELECT grocery_item_id, ingredient_id, name, quantity, unit, purchased
			 FROM grocery_items
			 WHERE account_id=? AND purchased=0
			   AND (ingredient_id=? OR (ingredient_id IS NULL AND ?!='' AND lower(trim(name))=lower(?)))
			 ORDER BY grocery_item_id`,
			accountID, *validated.IngredientID, nameKey, nameKey,
		)
	} else {
		rows, err = tx.Query(
			`SELECT grocery_item_id, ingredient_id, name, quantity, unit, purchased
			 FROM grocery_items
			 WHERE account_id=? AND purchased=0 AND lower(trim(name))=lower(?)
			 ORDER BY grocery_item_id`,
			accountID, nameKey,
		)
	}
	if err != nil {
		return GroceryItem{}, err
	}
	var candidates []GroceryItem
	for rows.Next() {
		var candidate GroceryItem
		var ingredientID sql.NullInt64
		var name, unit sql.NullString
		var quantity sql.NullFloat64
		var purchased int
		if err := rows.Scan(&candidate.ID, &ingredientID, &name, &quantity, &unit, &purchased); err != nil {
			rows.Close()
			return GroceryItem{}, err
		}
		if ingredientID.Valid {
			value := int(ingredientID.Int64)
			candidate.IngredientID = &value
		}
		if name.Valid {
			candidate.Name = &name.String
		}
		if quantity.Valid {
			candidate.Quantity = &quantity.Float64
		}
		if unit.Valid {
			candidate.Unit = &unit.String
		}
		candidate.Purchased = purchased != 0
		candidates = append(candidates, candidate)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return GroceryItem{}, err
	}
	if err := rows.Close(); err != nil {
		return GroceryItem{}, err
	}

	for _, candidate := range candidates {
		compatible := false
		factor := 1.0
		switch {
		case candidate.Quantity == nil && candidate.Unit == nil,
			validated.Quantity == nil && validated.Unit == nil,
			candidate.Unit == nil && validated.Unit == nil:
			compatible = true
		case candidate.Unit != nil && validated.Unit != nil:
			if converted, ok := unitConversion(*validated.Unit, *candidate.Unit); ok {
				compatible = true
				factor = converted
			}
		}
		if !compatible {
			continue
		}

		merged := candidate
		if merged.IngredientID == nil && validated.IngredientID != nil {
			merged.IngredientID = validated.IngredientID
		}
		if merged.Name == nil && validated.Name != nil {
			merged.Name = validated.Name
		}
		if merged.Unit == nil && validated.Unit != nil {
			merged.Unit = validated.Unit
		}
		if candidate.Quantity != nil && validated.Quantity != nil {
			sum := *candidate.Quantity + *validated.Quantity*factor
			merged.Quantity = &sum
		} else if validated.Quantity != nil {
			quantity := *validated.Quantity
			merged.Quantity = &quantity
		}
		if _, err := tx.Exec(
			`UPDATE grocery_items SET ingredient_id=?, name=?, quantity=?, unit=?
			 WHERE account_id=? AND grocery_item_id=?`,
			merged.IngredientID, merged.Name, merged.Quantity, merged.Unit, accountID, merged.ID,
		); err != nil {
			return GroceryItem{}, err
		}
		return merged, nil
	}
	return createGroceryItemTx(tx, accountID, validated)
}

func (r *SQLiteRepository) MovePurchasedGrocery(id int) error {
	return r.MovePurchasedGroceryForAccount(0, id)
}

func (r *SQLiteRepository) MovePurchasedGroceryForAccount(accountID int64, id int) error {
	tx, err := r.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	var ingredientID sql.NullInt64
	var name, unit sql.NullString
	var quantity sql.NullFloat64
	var purchased bool
	err = tx.QueryRow(
		`SELECT ingredient_id, name, quantity, unit, purchased
		 FROM grocery_items WHERE account_id=? AND grocery_item_id=?`,
		accountID, id,
	).Scan(&ingredientID, &name, &quantity, &unit, &purchased)
	if err != nil {
		return err
	}
	if !purchased {
		return errors.New("item is not purchased")
	}
	if !ingredientID.Valid {
		ingredientName := strings.TrimSpace(name.String)
		if ingredientName == "" {
			return ErrInvalidGroceryItem
		}
		if _, err := tx.Exec(`INSERT OR IGNORE INTO ingredients(account_id, name) VALUES (?, ?)`, accountID, ingredientName); err != nil {
			return err
		}
		if err := tx.QueryRow(`SELECT ingredient_id FROM ingredients WHERE account_id=? AND name=? COLLATE NOCASE`, accountID, ingredientName).Scan(&ingredientID.Int64); err != nil {
			return err
		}
	} else if err := ensureAccountIngredient(tx, accountID, int(ingredientID.Int64)); err != nil {
		return err
	}
	amount := 1.0
	if quantity.Valid {
		amount = quantity.Float64
	}
	if amount <= 0 || math.IsNaN(amount) || math.IsInf(amount, 0) {
		return ErrInvalidGroceryItem
	}
	incomingUnit := strings.TrimSpace(unit.String)
	if incomingUnit == "" {
		incomingUnit = "each"
	}
	var existingQuantity float64
	var existingUnit sql.NullString
	err = tx.QueryRow(
		`SELECT quantity, unit FROM pantry_items WHERE account_id=? AND ingredient_id=?`,
		accountID, ingredientID.Int64,
	).Scan(&existingQuantity, &existingUnit)
	if err == nil && existingQuantity > 0 {
		targetUnit := strings.TrimSpace(existingUnit.String)
		if targetUnit == "" {
			targetUnit = "each"
		}
		factor, ok := unitConversion(incomingUnit, targetUnit)
		if !ok {
			return errors.New("incompatible pantry unit")
		}
		amount = existingQuantity + amount*factor
		incomingUnit = targetUnit
	} else if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if _, err := tx.Exec(
		`INSERT INTO pantry_items(account_id, ingredient_id, quantity, unit) VALUES (?, ?, ?, ?)
		 ON CONFLICT(account_id, ingredient_id) DO UPDATE SET quantity=excluded.quantity, unit=excluded.unit`,
		accountID, ingredientID.Int64, amount, incomingUnit,
	); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM grocery_items WHERE account_id=? AND grocery_item_id=?`, accountID, id); err != nil {
		return err
	}
	return tx.Commit()
}

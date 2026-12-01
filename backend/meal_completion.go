package main

import (
	"database/sql"
	"encoding/json"
	"errors"
	"math"
	"net/http"
	"sort"
	"strings"
)

func migrateMealCompletion(db *sql.DB) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	result, err := tx.Exec(`INSERT OR IGNORE INTO schema_migrations(version) VALUES(5)`)
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if n != 0 {
		if _, err = tx.Exec(`ALTER TABLE meals ADD COLUMN completed INTEGER NOT NULL DEFAULT 0 CHECK(completed IN (0,1))`); err != nil {
			return err
		}
	}
	return tx.Commit()
}

type rankedRecipe struct {
	Recipe
	Matched int `json:"matched_ingredients"`
	Total   int `json:"searched_ingredients"`
}

func (api *API) rankedRecipes(w http.ResponseWriter, r *http.Request) {
	filter, err := recipeFilter(r)
	if err != nil {
		writeError(w, 400, err.Error())
		return
	}
	terms := map[string]bool{}
	for _, v := range strings.Split(r.URL.Query().Get("q"), ",") {
		if v = normalizeIngredientSearchName(v); v != "" {
			terms[v] = true
		}
	}
	account := api.optionalAccountID(r)
	recipes, err := api.store.FilterRecipesForAccount(account, filter)
	if err != nil {
		writeError(w, 500, "could not search recipes")
		return
	}
	out := []rankedRecipe{}
	for _, recipe := range recipes {
		items, err := api.store.ListRecipeIngredientsForAccount(account, recipe.ID)
		if err != nil {
			writeError(w, 500, "could not search ingredients")
			return
		}
		count := 0
		for term := range terms {
			for _, item := range items {
				if normalizeIngredientSearchName(item.Ingredient.Name) == term {
					count++
					break
				}
			}
		}
		if count > 0 {
			out = append(out, rankedRecipe{recipe, count, len(terms)})
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Matched > out[j].Matched })
	writeJSON(w, 200, out)
}

// Read requirements and pantry in the same transaction as any deduction.
func mealUsage(tx *sql.Tx, account int64, recipe int, deduct bool) ([]string, error) {
	rows, err := tx.Query(`SELECT ri.ingredient_id,i.name,ri.quantity,ri.unit,p.quantity,p.unit FROM recipe_ingredients ri JOIN ingredients i ON i.ingredient_id=ri.ingredient_id JOIN recipes r ON r.recipe_id=ri.recipe_id LEFT JOIN pantry_items p ON p.ingredient_id=ri.ingredient_id AND p.account_id=r.account_id WHERE r.account_id=? AND i.account_id=? AND ri.recipe_id=? ORDER BY i.name`, account, account, recipe)
	if err != nil {
		return nil, err
	}
	type usage struct {
		id               int
		name             string
		need, have       sql.NullFloat64
		unit, pantryUnit sql.NullString
	}
	items := []usage{}
	for rows.Next() {
		var u usage
		if err = rows.Scan(&u.id, &u.name, &u.need, &u.unit, &u.have, &u.pantryUnit); err != nil {
			rows.Close()
			return nil, err
		}
		items = append(items, u)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return nil, err
	}
	notices := []string{}
	for _, u := range items {
		if !u.need.Valid || u.need.Float64 <= 0 || !u.unit.Valid || strings.TrimSpace(u.unit.String) == "" {
			notices = append(notices, u.name+" (quantity unknown)")
			continue
		}
		if !u.have.Valid || u.have.Float64 <= 0 {
			notices = append(notices, u.name+" (missing)")
			continue
		}
		pu := u.pantryUnit.String
		if pu == "" {
			pu = "each"
		}
		factor, ok := unitConversion(u.unit.String, pu)
		if !ok {
			notices = append(notices, u.name+" (incompatible units)")
			continue
		}
		need := u.need.Float64 * factor
		if u.have.Float64+1e-9 < need {
			notices = append(notices, u.name+" (insufficient)")
		}
		if deduct {
			remaining := math.Max(0, u.have.Float64-need)
			if remaining < 1e-9 {
				remaining = 0
			}
			if _, err = tx.Exec(`UPDATE pantry_items SET quantity=? WHERE account_id=? AND ingredient_id=?`, remaining, account, u.id); err != nil {
				return nil, err
			}
		}
	}
	return notices, nil
}
func (r *SQLiteRepository) mealPantryNotice(account int64, recipe int) string {
	tx, err := r.db.Begin()
	if err != nil {
		return "Pantry availability could not be checked."
	}
	defer tx.Rollback()
	notes, err := mealUsage(tx, account, recipe, false)
	if err != nil {
		return "Pantry availability could not be checked."
	}
	if len(notes) > 0 {
		return "Pantry: " + strings.Join(notes, ", ")
	}
	return ""
}
func (r *SQLiteRepository) completeMealForAccount(account int64, id int) ([]string, bool, error) {
	tx, err := r.db.Begin()
	if err != nil {
		return nil, false, err
	}
	defer tx.Rollback()
	var recipe int
	var completed bool
	err = tx.QueryRow(`SELECT m.recipe_id,m.completed FROM meals m JOIN days d ON d.day_id=m.day_id WHERE d.account_id=? AND m.meal_id=?`, account, id).Scan(&recipe, &completed)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, false, ErrMealNotFound
	}
	if err != nil {
		return nil, false, err
	}
	if completed {
		return nil, true, nil
	}
	notes, err := mealUsage(tx, account, recipe, true)
	if err != nil {
		return nil, false, err
	}
	if _, err = tx.Exec(`UPDATE meals SET completed=1 WHERE meal_id=?`, id); err != nil {
		return nil, false, err
	}
	return notes, false, tx.Commit()
}
func (api *API) completeMeal(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ID int `json:"meal_id"`
	}
	if json.NewDecoder(r.Body).Decode(&req) != nil || req.ID < 1 {
		writeError(w, 400, "meal_id is required")
		return
	}
	notes, already, err := api.store.completeMealForAccount(api.optionalAccountID(r), req.ID)
	if errors.Is(err, ErrMealNotFound) {
		writeError(w, 404, "meal not found")
		return
	}
	if err != nil {
		writeError(w, 500, "could not complete meal")
		return
	}
	writeJSON(w, 200, map[string]any{"completed": true, "already_completed": already, "notices": notes})
}

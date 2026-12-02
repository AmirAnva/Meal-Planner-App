package main

import (
	"database/sql"
	"encoding/json"
	"errors"
	"math"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"testing"
)

func TestStructuredRecipeMetadataAndIngredientsAreAccountScoped(t *testing.T) {
	repo := newTestRepository(t)
	accountID := int64(7)
	recipe, err := repo.CreateRecipeForAccount(accountID, Recipe{
		Name:         "Tomato Soup",
		Category:     "Dinner",
		Tags:         "Quick",
		Dietary:      "Vegan",
		Instructions: []string{"Simmer gently"},
		StructuredIngredients: []RecipeIngredientInput{
			{Name: "Tomato", Quantity: 2, Unit: "cups"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	got, err := repo.GetRecipeForAccount(accountID, recipe.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Category != "Dinner" || got.Tags != "Quick" || got.Dietary != "Vegan" ||
		len(got.StructuredIngredients) != 0 || len(got.Ingredients) != 1 || got.Ingredients[0] != "2 cups Tomato" {
		t.Fatalf("persisted recipe = %+v", got)
	}
	items, err := repo.ListRecipeIngredientsForAccount(accountID, recipe.ID)
	if err != nil || len(items) != 1 || items[0].Quantity == nil || *items[0].Quantity != 2 || items[0].Unit == nil || *items[0].Unit != "cups" {
		t.Fatalf("structured associations = %+v, %v", items, err)
	}
	if _, err := repo.GetRecipeForAccount(accountID+1, recipe.ID); !errors.Is(err, ErrRecipeNotFound) {
		t.Fatalf("cross-account recipe lookup error = %v, want not found", err)
	}
	otherAccountItems, err := repo.ListRecipeIngredientsForAccount(accountID+1, recipe.ID)
	if err != nil || len(otherAccountItems) != 0 {
		t.Fatalf("cross-account recipe ingredients = %+v, %v; want none", otherAccountItems, err)
	}
}

func TestGeneratedGroceryRequirementsMergeWithinAccountOnly(t *testing.T) {
	repo := newTestRepository(t)
	accountID := int64(11)
	flour, err := repo.CreateIngredientForAccount(accountID, Ingredient{Name: "Flour"})
	if err != nil {
		t.Fatal(err)
	}
	otherFlour, err := repo.CreateIngredientForAccount(accountID+1, Ingredient{Name: "Flour"})
	if err != nil {
		t.Fatal(err)
	}

	cups, milliliters := "cups", "ml"
	firstQuantity, otherQuantity := 2.0, 10.0
	first, err := repo.CreateGroceryItemForAccount(accountID, GroceryItem{
		IngredientID: &flour.ID, Name: &flour.Name, Quantity: &firstQuantity, Unit: &cups,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := repo.CreateGroceryItemForAccount(accountID+1, GroceryItem{
		IngredientID: &otherFlour.ID, Name: &otherFlour.Name, Quantity: &otherQuantity, Unit: &cups,
	}); err != nil {
		t.Fatal(err)
	}

	added, err := repo.AddMissingRequirementsForAccount(accountID, []GroceryRequirement{{
		Ingredient: flour, RequiredQuantity: 250, Unit: milliliters, MissingQuantity: 250, Status: "missing",
	}})
	if err != nil || len(added) != 1 || added[0].ID != first.ID {
		t.Fatalf("merged grocery item = %+v, %v; want existing item %d", added, err, first.ID)
	}
	items, err := repo.ListGroceryItemsForAccount(accountID)
	wantQuantity := 2 + 250/236.5882365
	if err != nil || len(items) != 1 || items[0].Quantity == nil || math.Abs(*items[0].Quantity-wantQuantity) > 1e-9 {
		t.Fatalf("account grocery items = %+v, %v; want one merged item at %.9f cups", items, err, wantQuantity)
	}
	otherItems, err := repo.ListGroceryItemsForAccount(accountID + 1)
	if err != nil || len(otherItems) != 1 || otherItems[0].Quantity == nil || *otherItems[0].Quantity != otherQuantity {
		t.Fatalf("other account grocery items = %+v, %v; want unchanged item", otherItems, err)
	}
}

func TestInventoryWritesRejectAnotherAccountsIngredient(t *testing.T) {
	repo := newTestRepository(t)
	ownerID := int64(15)
	ingredient, err := repo.CreateIngredientForAccount(ownerID, Ingredient{Name: "Rice"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := repo.CreateGroceryItemForAccount(ownerID+1, GroceryItem{IngredientID: &ingredient.ID}); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("cross-account grocery create error = %v, want not found", err)
	}
	if err := repo.PutPantryItemForAccount(ownerID+1, PantryItem{IngredientID: ingredient.ID, Quantity: 1}); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("cross-account pantry write error = %v, want not found", err)
	}
	item, err := repo.CreateGroceryItemForAccount(ownerID, GroceryItem{IngredientID: &ingredient.ID})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := repo.UpdateGroceryItemForAccount(ownerID+1, item); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("cross-account grocery update error = %v, want not found", err)
	}
}

func TestPurchasedGroceryTransferIsAccountScopedAndConvertsUnits(t *testing.T) {
	repo := newTestRepository(t)
	accountID := int64(20)
	flour, err := repo.CreateIngredientForAccount(accountID, Ingredient{Name: "Flour"})
	if err != nil {
		t.Fatal(err)
	}
	grams, kilograms := "g", "kg"
	if err := repo.PutPantryItemForAccount(accountID, PantryItem{
		IngredientID: flour.ID, Quantity: 500, Unit: &grams,
	}); err != nil {
		t.Fatal(err)
	}
	quantity := 1.0
	item, err := repo.CreateGroceryItemForAccount(accountID, GroceryItem{
		IngredientID: &flour.ID, Quantity: &quantity, Unit: &kilograms, Purchased: true,
	})
	if err != nil {
		t.Fatal(err)
	}

	if err := repo.MovePurchasedGroceryForAccount(accountID+1, item.ID); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("cross-account transfer error = %v, want not found", err)
	}
	if err := repo.MovePurchasedGroceryForAccount(accountID, item.ID); err != nil {
		t.Fatal(err)
	}
	if err := repo.MovePurchasedGroceryForAccount(accountID, item.ID); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("repeat transfer error = %v, want not found", err)
	}
	pantry, err := repo.ListPantryItemsForAccount(accountID)
	if err != nil || len(pantry) != 1 || pantry[0].Quantity != 1500 || pantry[0].Unit == nil || *pantry[0].Unit != grams {
		t.Fatalf("pantry after transfer = %+v, %v; want 1500 g", pantry, err)
	}
	items, err := repo.ListGroceryItemsForAccount(accountID)
	if err != nil || len(items) != 0 {
		t.Fatalf("grocery after transfer = %+v, %v; want empty", items, err)
	}
}

func TestMeal12RecipeIngredientAndGroceryTransferRoutes(t *testing.T) {
	repo := newTestRepository(t)
	recipe, err := repo.CreateRecipe(Recipe{
		Name:         "Soup",
		Instructions: []string{"Simmer"},
		StructuredIngredients: []RecipeIngredientInput{
			{Name: "Tomato", Quantity: 2, Unit: "cups"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	handler := newLegacyScopedTestAPI(t, repo)
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/api/recipes/"+strconv.Itoa(recipe.ID)+"/ingredients", nil))
	if response.Code != http.StatusOK {
		t.Fatalf("GET recipe ingredients status = %d: %s", response.Code, response.Body.String())
	}
	var result struct {
		Ingredients []RecipeIngredient `json:"ingredients"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil || len(result.Ingredients) != 1 || result.Ingredients[0].Quantity == nil || *result.Ingredients[0].Quantity != 2 {
		t.Fatalf("GET recipe ingredients = %+v, %v", result, err)
	}

	ingredientID := result.Ingredients[0].IngredientID
	quantity, unit := 1.0, "cups"
	item, err := repo.CreateGroceryItem(GroceryItem{IngredientID: &ingredientID, Quantity: &quantity, Unit: &unit, Purchased: true})
	if err != nil {
		t.Fatal(err)
	}
	response = httptest.NewRecorder()
	handler.ServeHTTP(response, httptest.NewRequest(http.MethodPost, "/api/grocery-list/"+strconv.Itoa(item.ID)+"/transfer", nil))
	if response.Code != http.StatusNoContent {
		t.Fatalf("POST grocery transfer status = %d: %s", response.Code, response.Body.String())
	}
	if _, err := repo.GetGroceryItem(item.ID); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("grocery item after transfer: got error %v, want sql.ErrNoRows", err)
	}
	pantry, err := repo.ListPantryItems()
	if err != nil || len(pantry) != 1 || pantry[0].IngredientID != ingredientID ||
		pantry[0].Quantity != quantity || pantry[0].Unit == nil || *pantry[0].Unit != unit {
		t.Fatalf("pantry after transfer = %+v, %v; want one cup of transferred ingredient %d", pantry, err, ingredientID)
	}
}

func TestMeal12SchemaMigrationPreservesDataAndScopesUniqueValues(t *testing.T) {
	path := filepath.Join(t.TempDir(), "meal12.db")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec(`
CREATE TABLE recipes (
	recipe_id INTEGER PRIMARY KEY AUTOINCREMENT,
	name TEXT NOT NULL,
	ingredients TEXT NOT NULL DEFAULT '[]',
	instructions TEXT NOT NULL DEFAULT '[]',
	category TEXT NOT NULL DEFAULT '',
	tags TEXT NOT NULL DEFAULT '',
	dietary TEXT NOT NULL DEFAULT ''
);
CREATE TABLE days (day_id INTEGER PRIMARY KEY AUTOINCREMENT, date TEXT NOT NULL UNIQUE);
CREATE TABLE meals (
	meal_id INTEGER PRIMARY KEY AUTOINCREMENT,
	day_id INTEGER NOT NULL REFERENCES days(day_id) ON DELETE CASCADE,
	recipe_id INTEGER NOT NULL REFERENCES recipes(recipe_id) ON DELETE CASCADE,
	meal_type TEXT NOT NULL CHECK (meal_type IN ('breakfast', 'lunch', 'dinner')),
	UNIQUE(day_id, meal_type)
);
CREATE TABLE ingredients (
	ingredient_id INTEGER PRIMARY KEY,
	name TEXT NOT NULL UNIQUE COLLATE NOCASE
);
CREATE TABLE recipe_ingredients (
	recipe_id INTEGER NOT NULL REFERENCES recipes(recipe_id) ON DELETE CASCADE,
	ingredient_id INTEGER NOT NULL REFERENCES ingredients(ingredient_id),
	quantity REAL,
	unit TEXT,
	PRIMARY KEY (recipe_id, ingredient_id)
);
CREATE TABLE grocery_items (
	grocery_item_id INTEGER PRIMARY KEY,
	ingredient_id INTEGER REFERENCES ingredients(ingredient_id),
	name TEXT,
	quantity REAL,
	unit TEXT,
	purchased INTEGER NOT NULL DEFAULT 0
);
CREATE TABLE pantry_items (
	ingredient_id INTEGER PRIMARY KEY REFERENCES ingredients(ingredient_id),
	quantity REAL NOT NULL DEFAULT 0,
	unit TEXT
);
CREATE TABLE schema_migrations (version INTEGER PRIMARY KEY);
INSERT INTO recipes(name, ingredients, instructions, category, tags, dietary)
VALUES ('Bread', '["flour"]', '["Bake"]', 'Dinner', 'Quick', 'Vegan');
INSERT INTO days(date) VALUES ('2026-12-01');
INSERT INTO meals(day_id, recipe_id, meal_type) VALUES (1, 1, 'dinner');
INSERT INTO ingredients(name) VALUES ('flour');
INSERT INTO recipe_ingredients(recipe_id, ingredient_id, quantity, unit) VALUES (1, 1, 2, 'cup');
INSERT INTO grocery_items(ingredient_id, name, quantity, unit) VALUES (1, 'flour', 1, 'cup');
INSERT INTO pantry_items(ingredient_id, quantity, unit) VALUES (1, 3, 'cup');`)
	if err != nil {
		_ = db.Close()
		t.Fatalf("create meal12 schema: %v", err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	repo, err := OpenSQLiteRepository(path)
	if err != nil {
		t.Fatal(err)
	}
	defer repo.Close()
	recipe, err := repo.GetRecipeForAccount(0, 1)
	if err != nil || recipe.Category != "Dinner" || recipe.Tags != "Quick" || recipe.Dietary != "Vegan" {
		t.Fatalf("migrated recipe = %+v, %v", recipe, err)
	}
	meal, err := repo.GetMealForAccount(0, 1, Dinner)
	if err != nil || meal.RecipeID != 1 || meal.Recipe.Category != "Dinner" {
		t.Fatalf("migrated calendar meal = %+v, %v", meal, err)
	}
	requirements, err := repo.ListRecipeIngredientsForAccount(0, 1)
	if err != nil || len(requirements) != 1 || requirements[0].Quantity == nil || *requirements[0].Quantity != 2 {
		t.Fatalf("migrated recipe ingredients = %+v, %v", requirements, err)
	}
	grocery, err := repo.ListGroceryItemsForAccount(0)
	if err != nil || len(grocery) != 1 || grocery[0].Quantity == nil || *grocery[0].Quantity != 1 {
		t.Fatalf("migrated grocery items = %+v, %v", grocery, err)
	}
	pantry, err := repo.ListPantryItemsForAccount(0)
	if err != nil || len(pantry) != 1 || pantry[0].Quantity != 3 {
		t.Fatalf("migrated pantry = %+v, %v", pantry, err)
	}
	day, err := repo.GetOrCreateDayForAccount(42, "2026-12-01")
	if err != nil || day.ID == 1 {
		t.Fatalf("second account day = %+v, %v; want a separate day", day, err)
	}
	ingredient, err := repo.CreateIngredientForAccount(42, Ingredient{Name: "Flour"})
	if err != nil || ingredient.ID == 1 {
		t.Fatalf("second account ingredient = %+v, %v; want separate ingredient", ingredient, err)
	}
}

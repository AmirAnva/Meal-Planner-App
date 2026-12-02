package main

import (
	"encoding/json"
	"net/http/httptest"
	"testing"
)

func TestRankedIngredientSearch(t *testing.T) {
	r := newTestRepository(t)
	for _, v := range []Recipe{{Name: "One", Ingredients: []string{"Egg"}}, {Name: "Two", Ingredients: []string{"Egg", "Milk"}}, {Name: "None", Ingredients: []string{"Rice"}}} {
		if _, err := r.CreateRecipe(v); err != nil {
			t.Fatal(err)
		}
	}
	w := httptest.NewRecorder()
	newLegacyScopedTestAPI(t, r).ServeHTTP(w, httptest.NewRequest("GET", "/api/recipes?ingredients=egg,milk,EGG&rank=true", nil))
	var got []Recipe
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &got) != nil || len(got) != 2 || got[0].Name != "Two" || got[0].Matched != 2 || got[0].Total != 2 || got[1].Matched != 1 {
		t.Fatalf("unexpected response %d %s", w.Code, w.Body.String())
	}
}
func TestMealCompletionDeductsOnce(t *testing.T) {
	r := newTestRepository(t)
	recipe, err := r.CreateRecipe(Recipe{Name: "Meal", Ingredients: []string{"200 g flour", "2 eggs"}})
	if err != nil {
		t.Fatal(err)
	}
	ingredients, err := r.ListRecipeIngredients(recipe.ID)
	if err != nil {
		t.Fatal(err)
	}
	kg := "kg"
	for _, i := range ingredients {
		if i.Ingredient.Name == "flour" {
			if err = r.PutPantryItem(PantryItem{IngredientID: i.IngredientID, Quantity: 1, Unit: &kg}); err != nil {
				t.Fatal(err)
			}
		}
	}
	day, err := r.GetOrCreateDay("2026-11-30")
	if err != nil {
		t.Fatal(err)
	}
	meal, err := r.AssignMeal(day.ID, recipe.ID, Dinner)
	if err != nil {
		t.Fatal(err)
	}
	if notice := r.mealPantryNotice(0, recipe.ID); notice == "" {
		t.Fatal("expected missing eggs notice")
	}
	if _, already, err := r.completeMealForAccount(0, meal.ID); err != nil || already {
		t.Fatalf("completion: %v %v", already, err)
	}
	if _, already, err := r.completeMealForAccount(0, meal.ID); err != nil || !already {
		t.Fatalf("repeat: %v %v", already, err)
	}
	stock, err := r.ListPantryItems()
	if err != nil || len(stock) != 1 || stock[0].Quantity < .799999 || stock[0].Quantity > .800001 {
		t.Fatalf("stock: %+v %v", stock, err)
	}
	saved, err := r.GetMeal(day.ID, Dinner)
	if err != nil || !saved.Completed {
		t.Fatalf("meal: %+v %v", saved, err)
	}
}

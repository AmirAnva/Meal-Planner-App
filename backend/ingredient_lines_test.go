package main

import "testing"

func TestRecipeIngredientMixedFractions(t *testing.T) {
	for _, line := range []string{"1 1/2 cups flour", "1\t1/2 cups flour", "1½ cups flour", "1 ½ cups flour"} {
		got := parseRecipeIngredientLine(line)
		if got.name != "flour" || got.quantity == nil || *got.quantity != 1.5 ||
			got.unit == nil || *got.unit != "cup" {
			t.Errorf("parse %q = %+v, want 1.5 cup flour", line, got)
		}
	}
}

func TestRecipeIngredientNamesPersist(t *testing.T) {
	repo := newTestRepository(t)
	recipe, err := repo.CreateRecipeForAccount(42, Recipe{
		Name:        "Dinner",
		Ingredients: []string{"1 1/2 cups hummus", "1 piece fish", "2 tomatoes", "3 carrots"},
	})
	if err != nil {
		t.Fatal(err)
	}
	items, err := repo.ListRecipeIngredientsForAccount(42, recipe.ID)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]float64{"hummus": 1.5, "fish": 1, "tomato": 2, "carrot": 3}
	for _, item := range items {
		name := item.Ingredient.Name
		if quantity, ok := want[name]; !ok || item.Quantity == nil || *item.Quantity != quantity {
			t.Errorf("unexpected ingredient: %+v", item)
		}
		delete(want, name)
	}
	if len(want) != 0 {
		t.Errorf("missing ingredients: %v", want)
	}
}

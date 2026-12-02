package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
)

func TestRecipeIngredientFilter(t *testing.T) {
	repo := newTestRepository(t)
	for _, recipe := range []Recipe{
		{Name: "Breakfast pancakes", Ingredients: []string{"Egg", "Milk", "Flour"}},
		{Name: "Breakfast omelette", Ingredients: []string{"Egg"}, Instructions: []string{"Serve with milk"}},
		{Name: "Custard", Ingredients: []string{"Egg", "Milk"}},
		{Name: "Breakfast milkshake", Ingredients: []string{"Milk"}},
		{Name: "Breakfast alternatives", Ingredients: []string{"Eggplant", "Milk"}},
		{Name: "Breakfast crêpes", Ingredients: []string{"Œuf", "Milk"}},
	} {
		if _, err := repo.CreateRecipe(recipe); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := repo.CreateRecipeForAccount(42, Recipe{
		Name: "Private breakfast", Ingredients: []string{"Egg", "Milk"},
	}); err != nil {
		t.Fatal(err)
	}

	api := newLegacyScopedTestAPI(t, repo)
	for _, test := range []struct {
		path string
		want []int
	}{
		{"/api/recipes?ingredients=egg,milk", []int{1, 3}},
		{"/api/recipes?ingredients=+EGG+,%09milk+,egg", []int{1, 3}},
		{"/api/recipes/search?q=breakfast&ingredients=egg,milk", []int{1}},
		{"/api/recipes/search?ingredients=egg,milk", []int{1, 3}},
		{"/api/recipes?ingredients=%C5%93uf,MILK", []int{6}},
		{"/api/recipes?ingredients=egg,unknown", []int{}},
		{"/api/recipes/search?q=breakfast&ingredients=egg,unknown", []int{}},
		{"/api/recipes?ingredients=,+,", []int{1, 2, 3, 4, 5, 6}},
		{"/api/recipes/search?ingredients=,+,", []int{}},
	} {
		t.Run(test.path, func(t *testing.T) {
			response := httptest.NewRecorder()
			api.ServeHTTP(response, httptest.NewRequest(http.MethodGet, test.path, nil))
			if response.Code != http.StatusOK {
				t.Fatalf("status = %d, body = %s", response.Code, response.Body)
			}
			var recipes []Recipe
			if err := json.Unmarshal(response.Body.Bytes(), &recipes); err != nil {
				t.Fatal(err)
			}
			if recipes == nil {
				t.Fatal("expected a JSON array")
			}
			ids := make([]int, 0, len(recipes))
			for _, recipe := range recipes {
				ids = append(ids, recipe.ID)
			}
			if !slices.Equal(ids, test.want) {
				t.Errorf("recipe IDs = %v, want %v", ids, test.want)
			}
		})
	}
}

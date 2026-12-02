package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
)

func TestRecipePantryFilter(t *testing.T) {
	repo := newTestRepository(t)
	// Account 42 stocks the same lentil ID used by recipe 3. Account 0
	// stocks a similarly named ingredient under a different ID.
	if _, err := repo.db.Exec(`
		INSERT INTO ingredients (ingredient_id, account_id, name) VALUES
			(1, 0, 'Carrot'), (2, 0, 'Onion'), (3, 0, 'Lentil'),
			(4, 0, 'Lentils'), (5, 0, 'Bean'), (6, 42, 'Carrot');
		INSERT INTO pantry_items (account_id, ingredient_id, quantity, unit) VALUES
			(0, 1, 0.5, 'g'), (0, 2, 1, NULL), (0, 4, 1, NULL),
			(0, 5, 0, NULL), (42, 3, 1, NULL), (42, 6, 1, NULL);
		INSERT INTO recipes (recipe_id, account_id, name, ingredients, instructions, difficulty, prep_time_minutes) VALUES
			(1, 0, 'Zesty soup', '[]', '[]', 'easy', 15),
			(2, 0, 'Apple soup', '[]', '[]', 'hard', 15),
			(3, 0, 'Lentil soup', '[]', '[]', 'easy', 15),
			(4, 0, 'Bean soup', '[]', '[]', 'easy', 15),
			(5, 0, 'Empty soup', '["Carrot"]', '[]', 'easy', 15),
			(6, 0, 'Slow soup', '[]', '[]', 'easy', 30),
			(7, 0, 'Quick soup', '[]', '[]', 'easy', 5),
			(8, 0, 'Carrot salad', '[]', '[]', 'easy', 15),
			(9, 42, 'Private soup', '[]', '[]', 'easy', 15);
		INSERT INTO recipe_ingredients (recipe_id, ingredient_id, quantity, unit) VALUES
			(1, 1, 2, 'kg'), (1, 2, 1, NULL),
			(2, 1, 1, NULL), (3, 1, 1, NULL), (3, 3, 1, NULL),
			(4, 5, 1, NULL), (6, 1, 1, NULL), (7, 1, 1, NULL),
			(8, 1, 1, NULL), (9, 6, 1, NULL);
	`); err != nil {
		t.Fatal(err)
	}

	api := newLegacyScopedTestAPI(t, repo)
	const metadata = "&difficulty=easy&min_prep_time_minutes=10&max_prep_time_minutes=20"
	for _, test := range []struct {
		path string
		want []int
	}{
		{"/api/recipes?pantry_only=true", []int{1, 2, 6, 7, 8}},
		{"/api/recipes?pantry_only=true" + metadata, []int{1, 8}},
		{"/api/recipes/search?q=soup&pantry_only=true", []int{1, 2, 6, 7}},
		{"/api/recipes/search?q=soup&pantry_only=true" + metadata, []int{1}},
		{"/api/recipes/search?q=bean&pantry_only=true", []int{}},
		{"/api/recipes", []int{1, 2, 3, 4, 5, 6, 7, 8}},
		{"/api/recipes?pantry_only=false", []int{1, 2, 3, 4, 5, 6, 7, 8}},
		{"/api/recipes/search?q=soup", []int{1, 2, 3, 4, 5, 6, 7}},
		{"/api/recipes/search?q=soup&pantry_only=false", []int{1, 2, 3, 4, 5, 6, 7}},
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

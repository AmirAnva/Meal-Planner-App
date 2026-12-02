package main

import (
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
)

func TestRecipeMetadataMigrationAndPersistence(t *testing.T) {
	path := filepath.Join(t.TempDir(), "legacy.db")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec(`
CREATE TABLE recipes (
  recipe_id INTEGER PRIMARY KEY AUTOINCREMENT,
  name TEXT NOT NULL,
  ingredients TEXT NOT NULL,
  instructions TEXT NOT NULL
);
CREATE TABLE days (
  day_id INTEGER PRIMARY KEY AUTOINCREMENT,
  date TEXT NOT NULL UNIQUE
);
CREATE TABLE schema_migrations (version INTEGER PRIMARY KEY);
INSERT INTO schema_migrations VALUES (2);
INSERT INTO recipes VALUES (7, 'Soup', '["carrot"]', '["Simmer"]');`)
	db.Close()
	if err != nil {
		t.Fatal(err)
	}
	open := func() *SQLiteRepository {
		t.Helper()
		repo, err := OpenSQLiteRepository(path)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { repo.Close() })
		return repo
	}
	repo := open()
	if _, err := repo.GetOrCreateDayForAccount(0, "2026-11-28"); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.GetOrCreateDayForAccount(42, "2026-11-28"); err != nil {
		t.Fatalf("same date for a second account: %v", err)
	}
	legacy, err := repo.GetRecipe(7)
	if err != nil || legacy.Name != "Soup" || strings.Join(legacy.Ingredients, ",") != "carrot" ||
		strings.Join(legacy.Instructions, ",") != "Simmer" || legacy.Description != "" ||
		legacy.PrepTimeMinutes != nil || legacy.Difficulty != "" {
		t.Fatalf("legacy recipe = %+v, error = %v", legacy, err)
	}
	zero := 0
	created, err := repo.CreateRecipe(Recipe{
		Name: "Salad", Description: "Fresh greens", PrepTimeMinutes: &zero, Difficulty: "easy",
	})
	if err != nil {
		t.Fatal(err)
	}
	reopened := open()
	got, err := reopened.GetRecipe(created.ID)
	if err != nil || got.Description != "Fresh greens" || got.PrepTimeMinutes == nil ||
		*got.PrepTimeMinutes != 0 || got.Difficulty != "easy" {
		t.Fatalf("created recipe = %+v, error = %v", got, err)
	}
	got.Description, got.PrepTimeMinutes, got.Difficulty = "", nil, "medium"
	if _, err := reopened.UpdateRecipe(got); err != nil {
		t.Fatal(err)
	}
	got, err = reopened.GetRecipe(created.ID)
	if err != nil || got.Description != "" || got.PrepTimeMinutes != nil || got.Difficulty != "medium" {
		t.Fatalf("updated recipe = %+v, error = %v", got, err)
	}
}

func TestRecipeMetadataFilters(t *testing.T) {
	repo := newTestRepository(t)
	ten, twenty := 10, 20
	for _, recipe := range []Recipe{
		{Name: "Carrot salad", PrepTimeMinutes: &ten, Difficulty: "easy"},
		{Name: "Carrot soup", PrepTimeMinutes: &twenty, Difficulty: "easy"},
		{Name: "Bean soup", PrepTimeMinutes: &ten, Difficulty: "hard"},
		{Name: "Cabbage soup", Difficulty: "easy"},
	} {
		if _, err := repo.CreateRecipe(recipe); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := repo.CreateRecipeForAccount(42, Recipe{
		Name: "Private carrot soup", PrepTimeMinutes: &ten, Difficulty: "easy",
	}); err != nil {
		t.Fatal(err)
	}
	api := newLegacyScopedTestAPI(t, repo)
	for _, test := range []struct {
		query string
		names string
	}{
		{"/api/recipes?difficulty=easy", "Carrot salad,Carrot soup,Cabbage soup"},
		{"/api/recipes?max_prep_time_minutes=10", "Carrot salad,Bean soup"},
		{"/api/recipes?min_prep_time_minutes=20", "Carrot soup"},
		{"/api/recipes/search?q=carrot+soup&difficulty=easy&min_prep_time_minutes=10&max_prep_time_minutes=10", "Carrot salad"},
	} {
		response := httptest.NewRecorder()
		api.ServeHTTP(response, httptest.NewRequest(http.MethodGet, test.query, nil))
		var recipes []Recipe
		if response.Code != http.StatusOK || json.Unmarshal(response.Body.Bytes(), &recipes) != nil {
			t.Fatalf("%s returned %d: %s", test.query, response.Code, response.Body)
		}
		var names []string
		for _, recipe := range recipes {
			names = append(names, recipe.Name)
		}
		if got := strings.Join(names, ","); got != test.names {
			t.Errorf("%s returned %q, want %q", test.query, got, test.names)
		}
	}
}

func TestRecipeMetadataValidation(t *testing.T) {
	api := newLegacyScopedTestAPI(t, newTestRepository(t))
	for _, test := range []struct {
		method string
		path   string
		body   string
	}{
		{http.MethodPost, "/api/recipes", `{"name":"Soup","prep_time_minutes":-1}`},
		{http.MethodPost, "/api/recipes", `{"name":"Soup","prep_time_minutes":1.5}`},
		{http.MethodPut, "/api/recipes/1", `{"name":"Soup","difficulty":"expert"}`},
		{http.MethodGet, "/api/recipes?max_prep_time_minutes=fast", ""},
		{http.MethodGet, "/api/recipes?min_prep_time_minutes=-1", ""},
		{http.MethodGet, "/api/recipes?min_prep_time_minutes=20&max_prep_time_minutes=10", ""},
		{http.MethodGet, "/api/recipes/search?q=soup&difficulty=expert", ""},
	} {
		response := httptest.NewRecorder()
		api.ServeHTTP(response, httptest.NewRequest(test.method, test.path, strings.NewReader(test.body)))
		if response.Code != http.StatusBadRequest {
			t.Errorf("%s %s with %s returned %d: %s", test.method, test.path, test.body, response.Code, response.Body)
		}
	}
}

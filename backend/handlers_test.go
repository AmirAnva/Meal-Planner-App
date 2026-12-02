package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"
)

func newTestAPI(t *testing.T) (http.Handler, string) {
	t.Helper()

	dataPath := filepath.Join(t.TempDir(), "recipes.db")
	store, err := OpenSQLiteRepository(dataPath)
	if err != nil {
		t.Fatalf("NewRecipeStore() error = %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	return newLegacyScopedTestAPI(t, store), dataPath
}

// The legacy fixtures seed rows directly in scope zero. Only these fixtures
// register a guest token for that scope, which is unreachable in production.
func newLegacyScopedTestAPI(t *testing.T, store *SQLiteRepository) http.Handler {
	t.Helper()
	const token = "legacy-fixture"
	if _, err := store.db.Exec(`INSERT OR IGNORE INTO guest_sessions(guest_id,token_hash,expires_at) VALUES(0,?,?)`, hashSessionToken(token), time.Now().Add(time.Hour).Unix()); err != nil {
		t.Fatal(err)
	}
	api := NewAPI(store)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.AddCookie(&http.Cookie{Name: guestSessionCookie, Value: token})
		api.ServeHTTP(w, r)
	})
}

// Chelsea Zhuang: checks the recipe collection lifecycle.
func TestRecipeAPIListCreateAndDelete(t *testing.T) {
	handler, _ := newTestAPI(t)

	listRequest := httptest.NewRequest(http.MethodGet, "/api/recipes", nil)
	listResponse := httptest.NewRecorder()
	handler.ServeHTTP(listResponse, listRequest)
	if listResponse.Code != http.StatusOK {
		t.Fatalf("GET status = %d, want %d", listResponse.Code, http.StatusOK)
	}
	var empty []Recipe
	if err := json.Unmarshal(listResponse.Body.Bytes(), &empty); err != nil {
		t.Fatalf("decode empty list: %v", err)
	}
	if len(empty) != 0 {
		t.Fatalf("GET returned %d recipes, want 0", len(empty))
	}

	createRequest := httptest.NewRequest(http.MethodPost, "/api/recipes", strings.NewReader(`{"name":"Oatmeal","ingredients":[],"instructions":[]}`))
	createRequest.Header.Set("Content-Type", "application/json")
	createResponse := httptest.NewRecorder()
	handler.ServeHTTP(createResponse, createRequest)
	if createResponse.Code != http.StatusCreated {
		t.Fatalf("POST status = %d, want %d: %s", createResponse.Code, http.StatusCreated, createResponse.Body.String())
	}
	var created Recipe
	if err := json.Unmarshal(createResponse.Body.Bytes(), &created); err != nil {
		t.Fatalf("decode created recipe: %v", err)
	}
	if created.ID != 1 || created.Name != "Oatmeal" {
		t.Fatalf("unexpected created recipe: %+v", created)
	}

	deleteRequest := httptest.NewRequest(http.MethodDelete, "/api/recipes/1", nil)
	deleteResponse := httptest.NewRecorder()
	handler.ServeHTTP(deleteResponse, deleteRequest)
	if deleteResponse.Code != http.StatusNoContent {
		t.Fatalf("DELETE status = %d, want %d", deleteResponse.Code, http.StatusNoContent)
	}

	listResponse = httptest.NewRecorder()
	handler.ServeHTTP(listResponse, httptest.NewRequest(http.MethodGet, "/api/recipes", nil))
	if listResponse.Code != http.StatusOK || strings.TrimSpace(listResponse.Body.String()) != "[]" {
		t.Fatalf("GET after DELETE = (%d, %s), want (200, [])", listResponse.Code, listResponse.Body.String())
	}
}

// Chelsea Zhuang: checks that created recipes survive a reload.
func TestRecipeAPIPersistsRecipes(t *testing.T) {
	handler, dataPath := newTestAPI(t)
	request := httptest.NewRequest(http.MethodPost, "/api/recipes", strings.NewReader(`{"name":"Soup","ingredients":[],"instructions":[]}`))
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != http.StatusCreated {
		t.Fatalf("POST status = %d, want %d", response.Code, http.StatusCreated)
	}

	reloaded, err := OpenSQLiteRepository(dataPath)
	if err != nil {
		t.Fatalf("reload recipe store: %v", err)
	}
	defer reloaded.Close()
	recipes, err := reloaded.ListRecipes()
	if err != nil {
		t.Fatalf("list persisted recipes: %v", err)
	}
	if got := recipes; len(got) != 1 || got[0].Name != "Soup" {
		t.Fatalf("reloaded recipes = %+v, want one Soup recipe", got)
	}
}

// Chelsea Zhuang: checks the response for an unknown recipe ID.
func TestRecipeAPIDeleteMissingRecipe(t *testing.T) {
	handler, _ := newTestAPI(t)
	request := httptest.NewRequest(http.MethodDelete, "/api/recipes/42", nil)
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != http.StatusNotFound {
		t.Fatalf("DELETE status = %d, want %d", response.Code, http.StatusNotFound)
	}
}

func TestRecipeAPISearch(t *testing.T) {
	handler, _ := newTestAPI(t)
	request := httptest.NewRequest(http.MethodPost, "/api/recipes", strings.NewReader(`{"name":"Tomato Soup","ingredients":["tomato"]}`))
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != http.StatusCreated {
		t.Fatalf("create recipe status = %d, want %d", response.Code, http.StatusCreated)
	}
	response = httptest.NewRecorder()
	handler.ServeHTTP(response, httptest.NewRequest(http.MethodPost, "/api/recipes", strings.NewReader(`{"name":"Onion Salad","ingredients":["onion"]}`)))
	if response.Code != http.StatusCreated {
		t.Fatalf("create second recipe status = %d, want %d", response.Code, http.StatusCreated)
	}

	response = httptest.NewRecorder()
	handler.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/api/recipes/search?q=TOMATO&q=onion", nil))
	if response.Code != http.StatusOK {
		t.Fatalf("search status = %d, want %d", response.Code, http.StatusOK)
	}
	var recipes []Recipe
	if err := json.Unmarshal(response.Body.Bytes(), &recipes); err != nil {
		t.Fatalf("decode search results: %v", err)
	}
	if len(recipes) != 2 || recipes[0].Name != "Tomato Soup" || recipes[1].Name != "Onion Salad" {
		t.Fatalf("search results = %+v, want Tomato Soup and Onion Salad", recipes)
	}
}

// Chelsea Zhuang
func TestRecipeAPIUpdatePersistsAllFields(t *testing.T) {
	databasePath := filepath.Join(t.TempDir(), "recipes.db")
	store, err := OpenSQLiteRepository(databasePath)
	if err != nil {
		t.Fatalf("open SQLite repository: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	handler := newLegacyScopedTestAPI(t, store)

	createResponse := httptest.NewRecorder()
	handler.ServeHTTP(createResponse, httptest.NewRequest(http.MethodPost, "/api/recipes", strings.NewReader(`{"name":"Old name","ingredients":["old ingredient"],"instructions":["old instruction"]}`)))
	if createResponse.Code != http.StatusCreated {
		_ = store.Close()
		t.Fatalf("POST status = %d, want %d: %s", createResponse.Code, http.StatusCreated, createResponse.Body.String())
	}
	var created Recipe
	if err := json.Unmarshal(createResponse.Body.Bytes(), &created); err != nil {
		_ = store.Close()
		t.Fatalf("decode created recipe: %v", err)
	}

	updateResponse := httptest.NewRecorder()
	updateBody := `{"name":"New name","ingredients":["new ingredient","fresh herbs"],"instructions":["Updated first step","Updated second step"]}`
	handler.ServeHTTP(updateResponse, httptest.NewRequest(http.MethodPut, "/api/recipes/"+strconv.Itoa(created.ID), strings.NewReader(updateBody)))
	if updateResponse.Code != http.StatusOK {
		_ = store.Close()
		t.Fatalf("PUT status = %d, want %d: %s", updateResponse.Code, http.StatusOK, updateResponse.Body.String())
	}

	getResponse := httptest.NewRecorder()
	handler.ServeHTTP(getResponse, httptest.NewRequest(http.MethodGet, "/api/recipes", nil))
	if getResponse.Code != http.StatusOK {
		_ = store.Close()
		t.Fatalf("GET status = %d, want %d: %s", getResponse.Code, http.StatusOK, getResponse.Body.String())
	}
	var recipes []Recipe
	if err := json.Unmarshal(getResponse.Body.Bytes(), &recipes); err != nil {
		_ = store.Close()
		t.Fatalf("decode recipes after PUT: %v", err)
	}
	want := Recipe{ID: created.ID, Name: "New name", Ingredients: []string{"new ingredient", "fresh herbs"}, Instructions: []string{"Updated first step", "Updated second step"}}
	if len(recipes) != 1 || !reflect.DeepEqual(recipes[0], want) {
		_ = store.Close()
		t.Fatalf("GET after PUT = %+v, want [%+v]", recipes, want)
	}

	if err := store.Close(); err != nil {
		t.Fatalf("close SQLite repository before reopening: %v", err)
	}
	reopened, err := OpenSQLiteRepository(databasePath)
	if err != nil {
		t.Fatalf("reopen SQLite repository: %v", err)
	}
	defer reopened.Close()
	persisted, err := reopened.GetRecipe(created.ID)
	if err != nil {
		t.Fatalf("read updated recipe from reopened SQLite: %v", err)
	}
	if !reflect.DeepEqual(persisted, want) {
		t.Fatalf("reopened SQLite recipe = %+v, want %+v", persisted, want)
	}
}

// Chelsea Zhuang
func TestRecipeAPISearchEmptyAndCaseInsensitive(t *testing.T) {
	handler, _ := newTestAPI(t)

	createResponse := httptest.NewRecorder()
	handler.ServeHTTP(createResponse, httptest.NewRequest(http.MethodPost, "/api/recipes", strings.NewReader(`{"name":"Creamy Tomato Soup","ingredients":["tomato"],"instructions":["Simmer gently"]}`)))
	if createResponse.Code != http.StatusCreated {
		t.Fatalf("POST status = %d, want %d: %s", createResponse.Code, http.StatusCreated, createResponse.Body.String())
	}

	tests := []struct {
		name string
		path string
		want int
	}{
		{name: "empty input returns no results", path: "/api/recipes/search", want: 0},
		{name: "uppercase query matches lowercase recipe text", path: "/api/recipes/search?q=TOMATO", want: 1},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			response := httptest.NewRecorder()
			handler.ServeHTTP(response, httptest.NewRequest(http.MethodGet, test.path, nil))
			if response.Code != http.StatusOK {
				t.Fatalf("GET %s status = %d, want %d", test.path, response.Code, http.StatusOK)
			}
			var recipes []Recipe
			if err := json.Unmarshal(response.Body.Bytes(), &recipes); err != nil {
				t.Fatalf("decode search results: %v", err)
			}
			if len(recipes) != test.want {
				t.Fatalf("GET %s returned %d recipes, want %d: %+v", test.path, len(recipes), test.want, recipes)
			}
			if test.want == 1 && recipes[0].Name != "Creamy Tomato Soup" {
				t.Fatalf("case-insensitive search returned %+v, want Creamy Tomato Soup", recipes)
			}
		})
	}
}

// Amir Anvarkhujaev: exercises the recipe update endpoint (PUT /api/recipes/{id})
// covering happy path, empty names, non-existent recipes, invalid IDs, and malformed JSON.
func TestRecipeAPIUpdate(t *testing.T) {
	handler, _ := newTestAPI(t)

	// 1. Create a recipe to update
	createReq := httptest.NewRequest(
		http.MethodPost,
		"/api/recipes",
		strings.NewReader(`{"name":"Toast","ingredients":["bread"],"instructions":["toast it"]}`),
	)
	createReq.Header.Set("Content-Type", "application/json")
	createRec := httptest.NewRecorder()
	handler.ServeHTTP(createRec, createReq)
	if createRec.Code != http.StatusCreated {
		t.Fatalf("setup recipe failed: %d", createRec.Code)
	}

	testCases := []struct {
		name       string
		path       string
		body       string
		wantStatus int
	}{
		{
			name:       "successful recipe update",
			path:       "/api/recipes/1",
			body:       `{"name":"Avocado Toast","ingredients":["bread","avocado"],"instructions":["toast","spread"]}`,
			wantStatus: http.StatusOK,
		},
		{
			name:       "reject empty recipe name",
			path:       "/api/recipes/1",
			body:       `{"name":""}`,
			wantStatus: http.StatusBadRequest,
		},
		{
			name:       "reject whitespace-only recipe name",
			path:       "/api/recipes/1",
			body:       `{"name":"    "}`,
			wantStatus: http.StatusBadRequest,
		},
		{
			name:       "update non-existent recipe returns 404",
			path:       "/api/recipes/999",
			body:       `{"name":"Ghost Recipe"}`,
			wantStatus: http.StatusNotFound,
		},
		{
			name:       "reject non-numeric recipe ID",
			path:       "/api/recipes/not-a-number",
			body:       `{"name":"Invalid ID"}`,
			wantStatus: http.StatusBadRequest,
		},
		{
			name:       "reject zero or negative recipe ID",
			path:       "/api/recipes/0",
			body:       `{"name":"Zero ID"}`,
			wantStatus: http.StatusBadRequest,
		},
		{
			name:       "reject malformed JSON payload",
			path:       "/api/recipes/1",
			body:       `{"name":"broken`,
			wantStatus: http.StatusBadRequest,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPut, tc.path, strings.NewReader(tc.body))
			req.Header.Set("Content-Type", "application/json")
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, req)

			if rec.Code != tc.wantStatus {
				t.Errorf("%s: status = %d, want %d (body: %s)", tc.name, rec.Code, tc.wantStatus, rec.Body.String())
			}

			if tc.wantStatus == http.StatusOK {
				var updated Recipe
				if err := json.Unmarshal(rec.Body.Bytes(), &updated); err != nil {
					t.Fatalf("failed to decode updated recipe: %v", err)
				}
				if updated.Name != "Avocado Toast" || len(updated.Ingredients) != 2 {
					t.Errorf("unexpected updated recipe payload: %+v", updated)
				}
			}
		})
	}
}

// Amir Anvarkhujaev: checks that deleting a recipe with an invalid ID string returns 400 Bad Request.
func TestRecipeAPIDeleteInvalidID(t *testing.T) {
	handler, _ := newTestAPI(t)

	req := httptest.NewRequest(http.MethodDelete, "/api/recipes/invalid-id", nil)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusBadRequest {
		t.Fatalf("DELETE invalid ID status = %d, want %d", rec.Code, http.StatusBadRequest)
	}
}

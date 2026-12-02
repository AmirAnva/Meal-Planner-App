package main

import (
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
)

func TestIngredientRepositoryLifecycleAndHTTPRoutes(t *testing.T) {
	repository := newTestRepository(t)

	first, err := repository.CreateIngredient(Ingredient{Name: "  Rice  "})
	if err != nil {
		t.Fatalf("CreateIngredient(): %v", err)
	}
	if first.Name != "Rice" {
		t.Fatalf("CreateIngredient() name = %q, want Rice", first.Name)
	}
	got, err := repository.GetIngredient(first.ID)
	if err != nil || got.Name != "Rice" {
		t.Fatalf("GetIngredient() = %+v, %v", got, err)
	}
	list, err := repository.ListIngredients()
	if err != nil || len(list) != 1 {
		t.Fatalf("ListIngredients() = %+v, %v", list, err)
	}
	accountItems, err := repository.ListIngredientsForAccount(44)
	if err != nil || len(accountItems) != 0 {
		t.Fatalf("ListIngredientsForAccount() = %+v, %v", accountItems, err)
	}

	first.Name = "Basmati rice"
	updated, err := repository.UpdateIngredient(first)
	if err != nil || updated.Name != "Basmati rice" {
		t.Fatalf("UpdateIngredient() = %+v, %v", updated, err)
	}
	second, err := repository.CreateIngredientForAccount(44, Ingredient{Name: "Noodles"})
	if err != nil {
		t.Fatal(err)
	}
	accountUpdated, err := repository.UpdateIngredientForAccount(44, Ingredient{ID: second.ID, Name: "Rice noodles"})
	if err != nil || accountUpdated.Name != "Rice noodles" {
		t.Fatalf("UpdateIngredientForAccount() = %+v, %v", accountUpdated, err)
	}
	if err := repository.DeleteIngredientForAccount(44, second.ID); err != nil {
		t.Fatalf("DeleteIngredientForAccount(): %v", err)
	}

	handler := newLegacyScopedTestAPI(t, repository)

	listResponse := httptest.NewRecorder()
	handler.ServeHTTP(listResponse, httptest.NewRequest(http.MethodGet, "/api/ingredients", nil))
	if listResponse.Code != http.StatusOK {
		t.Fatalf("GET ingredients status = %d: %s", listResponse.Code, listResponse.Body.String())
	}

	deleteResponse := httptest.NewRecorder()
	handler.ServeHTTP(deleteResponse, httptest.NewRequest(http.MethodDelete, "/api/ingredients/"+strconv.Itoa(first.ID), nil))
	if deleteResponse.Code != http.StatusNoContent {
		t.Fatalf("DELETE ingredient status = %d: %s", deleteResponse.Code, deleteResponse.Body.String())
	}
	if err := repository.DeleteIngredient(first.ID); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("DeleteIngredient() after deletion error = %v, want sql.ErrNoRows", err)
	}

	inUse, err := repository.CreateIngredient(Ingredient{Name: "Flour"})
	if err != nil {
		t.Fatal(err)
	}
	quantity, unit := 1.0, "cups"
	if err := repository.PutPantryItem(PantryItem{IngredientID: inUse.ID, Quantity: quantity, Unit: &unit}); err != nil {
		t.Fatal(err)
	}
	if err := repository.DeleteIngredient(inUse.ID); !errors.Is(err, ErrIngredientInUse) {
		t.Fatalf("DeleteIngredient() in-use error = %v, want ErrIngredientInUse", err)
	}
}

func TestSetRecipeIngredientsAndDeleteIngredientHTTPErrors(t *testing.T) {
	repository := newTestRepository(t)
	handler := newLegacyScopedTestAPI(t, repository)

	recipe, err := repository.CreateRecipe(Recipe{Name: "Soup", Instructions: []string{"Simmer"}})
	if err != nil {
		t.Fatal(err)
	}
	ingredient, err := repository.CreateIngredient(Ingredient{Name: "Tomato"})
	if err != nil {
		t.Fatal(err)
	}
	quantity, unit := 2.0, "cups"
	body := `{"ingredients":[{"recipe_id":` + strconv.Itoa(recipe.ID) +
		`,"ingredient_id":` + strconv.Itoa(ingredient.ID) +
		`,"quantity":` + strconv.FormatFloat(quantity, 'f', -1, 64) +
		`,"unit":"` + unit + `"}]}`
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, httptest.NewRequest(http.MethodPut, "/api/recipes/"+strconv.Itoa(recipe.ID)+"/ingredients", strings.NewReader(body)))
	if response.Code != http.StatusOK {
		t.Fatalf("PUT recipe ingredients status = %d: %s", response.Code, response.Body.String())
	}

	invalid := httptest.NewRecorder()
	handler.ServeHTTP(invalid, httptest.NewRequest(http.MethodPut, "/api/recipes/"+strconv.Itoa(recipe.ID)+"/ingredients", strings.NewReader(`{"ingredients":"no"}`)))
	if invalid.Code != http.StatusBadRequest {
		t.Fatalf("PUT malformed recipe ingredients status = %d, want 400", invalid.Code)
	}

	inUse := httptest.NewRecorder()
	handler.ServeHTTP(inUse, httptest.NewRequest(http.MethodDelete, "/api/ingredients/"+strconv.Itoa(ingredient.ID), nil))
	if inUse.Code != http.StatusConflict {
		t.Fatalf("DELETE in-use ingredient status = %d, want 409: %s", inUse.Code, inUse.Body.String())
	}

	missing := httptest.NewRecorder()
	handler.ServeHTTP(missing, httptest.NewRequest(http.MethodDelete, "/api/ingredients/999", nil))
	if missing.Code != http.StatusNotFound {
		t.Fatalf("DELETE missing ingredient status = %d, want 404", missing.Code)
	}
}

func TestGroceryRepositoryGetAndHTTPLifecycle(t *testing.T) {
	repository := newTestRepository(t)
	handler := newLegacyScopedTestAPI(t, repository)

	listResponse := httptest.NewRecorder()
	handler.ServeHTTP(listResponse, httptest.NewRequest(http.MethodGet, "/api/grocery-list", nil))
	if listResponse.Code != http.StatusOK {
		t.Fatalf("GET grocery list status = %d: %s", listResponse.Code, listResponse.Body.String())
	}

	createResponse := httptest.NewRecorder()
	handler.ServeHTTP(createResponse, httptest.NewRequest(http.MethodPost, "/api/grocery-list", strings.NewReader(`{"name":"Tea","quantity":2,"unit":"can"}`)))
	if createResponse.Code != http.StatusCreated {
		t.Fatalf("POST grocery item status = %d: %s", createResponse.Code, createResponse.Body.String())
	}
	var created GroceryItem
	if err := json.Unmarshal(createResponse.Body.Bytes(), &created); err != nil {
		t.Fatalf("decode grocery item: %v", err)
	}
	got, err := repository.GetGroceryItem(created.ID)
	if err != nil || got.ID != created.ID {
		t.Fatalf("GetGroceryItem() = %+v, %v", got, err)
	}
	accountGot, err := repository.GetGroceryItemForAccount(0, created.ID)
	if err != nil || accountGot.ID != created.ID {
		t.Fatalf("GetGroceryItemForAccount() = %+v, %v", accountGot, err)
	}

	updateResponse := httptest.NewRecorder()
	updateBody := `{"name":"Green tea","quantity":3,"unit":"can"}`
	handler.ServeHTTP(updateResponse, httptest.NewRequest(http.MethodPut, "/api/grocery-list/"+strconv.Itoa(created.ID), strings.NewReader(updateBody)))
	if updateResponse.Code != http.StatusOK {
		t.Fatalf("PUT grocery item status = %d: %s", updateResponse.Code, updateResponse.Body.String())
	}

	deleteResponse := httptest.NewRecorder()
	handler.ServeHTTP(deleteResponse, httptest.NewRequest(http.MethodDelete, "/api/grocery-list/"+strconv.Itoa(created.ID), nil))
	if deleteResponse.Code != http.StatusNoContent {
		t.Fatalf("DELETE grocery item status = %d: %s", deleteResponse.Code, deleteResponse.Body.String())
	}

	missing := httptest.NewRecorder()
	handler.ServeHTTP(missing, httptest.NewRequest(http.MethodDelete, "/api/grocery-list/999", nil))
	if missing.Code != http.StatusNotFound {
		t.Fatalf("DELETE missing grocery item status = %d, want 404", missing.Code)
	}
}

func TestGroceryGenerationHTTPRoute(t *testing.T) {
	repository := newTestRepository(t)
	handler := newLegacyScopedTestAPI(t, repository)
	recipe, err := repository.CreateRecipe(Recipe{
		Name:         "Toast",
		Instructions: []string{"Toast"},
		StructuredIngredients: []RecipeIngredientInput{
			{Name: "Bread", Quantity: 2, Unit: "slice"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	response := httptest.NewRecorder()
	body := `{"recipe_ids":[` + strconv.Itoa(recipe.ID) + `],"add_to_list":true}`
	handler.ServeHTTP(response, httptest.NewRequest(http.MethodPost, "/api/grocery-list/generate", strings.NewReader(body)))
	if response.Code != http.StatusOK {
		t.Fatalf("generate grocery list status = %d: %s", response.Code, response.Body.String())
	}
	var result struct {
		Requirements []GroceryRequirement `json:"requirements"`
		Added        []GroceryItem        `json:"added"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if len(result.Requirements) != 1 || len(result.Added) != 1 {
		t.Fatalf("generated grocery result = %+v", result)
	}

	invalid := httptest.NewRecorder()
	handler.ServeHTTP(invalid, httptest.NewRequest(http.MethodPost, "/api/grocery-list/generate", strings.NewReader(`{"recipe_ids":[0]}`)))
	if invalid.Code != http.StatusBadRequest {
		t.Fatalf("invalid grocery generation status = %d, want 400", invalid.Code)
	}
}

func TestRecipeFilterAndSearchWithFilter(t *testing.T) {
	repository := newTestRepository(t)
	easy := Recipe{Name: "Easy Soup", Category: "Dinner", Difficulty: "easy", Instructions: []string{"Cook"}}
	hard := Recipe{Name: "Hard Soup", Category: "Dinner", Difficulty: "hard", Instructions: []string{"Cook"}}
	if _, err := repository.CreateRecipe(easy); err != nil {
		t.Fatal(err)
	}
	if _, err := repository.CreateRecipe(hard); err != nil {
		t.Fatal(err)
	}

	filtered, err := repository.FilterRecipes(RecipeFilter{Difficulty: "easy"})
	if err != nil || len(filtered) != 1 || filtered[0].Name != "Easy Soup" {
		t.Fatalf("FilterRecipes() = %+v, %v", filtered, err)
	}
	searched, err := repository.SearchRecipesWithFilter("Soup", RecipeFilter{Difficulty: "hard"})
	if err != nil || len(searched) != 1 || searched[0].Name != "Hard Soup" {
		t.Fatalf("SearchRecipesWithFilter() = %+v, %v", searched, err)
	}
}

func TestIngredientAndRecipeAssociationEdgeCases(t *testing.T) {
	repository := newTestRepository(t)
	handler := newLegacyScopedTestAPI(t, repository)

	if _, err := repository.CreateIngredient(Ingredient{Name: "  "}); err == nil {
		t.Fatal("CreateIngredient() with blank name returned nil error")
	}
	if _, err := repository.UpdateIngredient(Ingredient{ID: 999, Name: "Rice"}); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("UpdateIngredient() missing item error = %v, want sql.ErrNoRows", err)
	}
	if _, err := repository.UpdateIngredient(Ingredient{ID: 1, Name: " "}); err == nil {
		t.Fatal("UpdateIngredient() with blank name returned nil error")
	}
	if _, err := repository.GetIngredient(999); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("GetIngredient() missing item error = %v, want sql.ErrNoRows", err)
	}

	for _, test := range []struct {
		name   string
		method string
		path   string
		body   string
		status int
	}{
		{name: "malformed ingredient JSON", method: http.MethodPost, path: "/api/ingredients", body: `{"name":`, status: http.StatusBadRequest},
		{name: "unknown ingredient field", method: http.MethodPost, path: "/api/ingredients", body: `{"name":"Rice","extra":true}`, status: http.StatusBadRequest},
		{name: "blank ingredient", method: http.MethodPost, path: "/api/ingredients", body: `{"name":"  "}`, status: http.StatusBadRequest},
		{name: "invalid ingredient id", method: http.MethodDelete, path: "/api/ingredients/not-an-id", status: http.StatusBadRequest},
		{name: "zero ingredient id", method: http.MethodDelete, path: "/api/ingredients/0", status: http.StatusBadRequest},
	} {
		t.Run(test.name, func(t *testing.T) {
			response := httptest.NewRecorder()
			request := httptest.NewRequest(test.method, test.path, strings.NewReader(test.body))
			handler.ServeHTTP(response, request)
			if response.Code != test.status {
				t.Fatalf("status = %d, want %d: %s", response.Code, test.status, response.Body.String())
			}
		})
	}

	recipe, err := repository.CreateRecipe(Recipe{Name: "Soup", Instructions: []string{"Simmer"}})
	if err != nil {
		t.Fatal(err)
	}
	ingredient, err := repository.CreateIngredient(Ingredient{Name: "Tomato"})
	if err != nil {
		t.Fatal(err)
	}

	for _, test := range []struct {
		name   string
		path   string
		body   string
		status int
	}{
		{name: "invalid recipe id", path: "/api/recipes/not-an-id/ingredients", body: `{"ingredients":[]}`, status: http.StatusBadRequest},
		{name: "ingredients not array", path: "/api/recipes/" + strconv.Itoa(recipe.ID) + "/ingredients", body: `{"ingredients":"Tomato"}`, status: http.StatusBadRequest},
		{name: "missing ingredients field", path: "/api/recipes/" + strconv.Itoa(recipe.ID) + "/ingredients", body: `{}`, status: http.StatusBadRequest},
		{name: "mismatched recipe id", path: "/api/recipes/" + strconv.Itoa(recipe.ID) + "/ingredients", body: `{"ingredients":[{"recipe_id":999,"ingredient_id":` + strconv.Itoa(ingredient.ID) + `}]}`, status: http.StatusBadRequest},
		{name: "missing ingredient", path: "/api/recipes/" + strconv.Itoa(recipe.ID) + "/ingredients", body: `{"ingredients":[{"recipe_id":` + strconv.Itoa(recipe.ID) + `,"ingredient_id":999}]}`, status: http.StatusBadRequest},
		{name: "missing recipe", path: "/api/recipes/999/ingredients", body: `{"ingredients":[{"ingredient_id":` + strconv.Itoa(ingredient.ID) + `}]}`, status: http.StatusNotFound},
	} {
		t.Run(test.name, func(t *testing.T) {
			response := httptest.NewRecorder()
			handler.ServeHTTP(response, httptest.NewRequest(http.MethodPut, test.path, strings.NewReader(test.body)))
			if response.Code != test.status {
				t.Fatalf("status = %d, want %d: %s", response.Code, test.status, response.Body.String())
			}
		})
	}
}

func TestGroceryAndPantryEdgeCases(t *testing.T) {
	repository := newTestRepository(t)
	handler := newLegacyScopedTestAPI(t, repository)

	ingredient, err := repository.CreateIngredient(Ingredient{Name: "Rice"})
	if err != nil {
		t.Fatal(err)
	}

	for _, test := range []struct {
		name   string
		method string
		path   string
		body   string
		status int
	}{
		{name: "malformed grocery JSON", method: http.MethodPost, path: "/api/grocery-list", body: `{"name":`, status: http.StatusBadRequest},
		{name: "grocery missing identity", method: http.MethodPost, path: "/api/grocery-list", body: `{"quantity":1}`, status: http.StatusBadRequest},
		{name: "grocery unknown ingredient", method: http.MethodPost, path: "/api/grocery-list", body: `{"ingredient_id":999}`, status: http.StatusBadRequest},
		{name: "grocery unknown field", method: http.MethodPost, path: "/api/grocery-list", body: `{"name":"Rice","unexpected":true}`, status: http.StatusBadRequest},
		{name: "update invalid grocery id", method: http.MethodPut, path: "/api/grocery-list/not-an-id", body: `{"name":"Rice"}`, status: http.StatusBadRequest},
		{name: "update missing grocery id", method: http.MethodPut, path: "/api/grocery-list/999", body: `{"name":"Rice"}`, status: http.StatusNotFound},
		{name: "delete invalid grocery id", method: http.MethodDelete, path: "/api/grocery-list/not-an-id", status: http.StatusBadRequest},
		{name: "delete zero grocery id", method: http.MethodDelete, path: "/api/grocery-list/0", status: http.StatusBadRequest},
		{name: "generate malformed JSON", method: http.MethodPost, path: "/api/grocery-list/generate", body: `{"recipe_ids":`, status: http.StatusBadRequest},
		{name: "generate no positive recipe", method: http.MethodPost, path: "/api/grocery-list/generate", body: `{"recipe_ids":[0]}`, status: http.StatusBadRequest},
		{name: "generate missing recipe", method: http.MethodPost, path: "/api/grocery-list/generate", body: `{"recipe_ids":[999]}`, status: http.StatusNotFound},
		{name: "malformed pantry JSON", method: http.MethodPut, path: "/api/pantry-items", body: `{"ingredient_id":`, status: http.StatusBadRequest},
		{name: "pantry unknown ingredient", method: http.MethodPut, path: "/api/pantry-items", body: `{"ingredient_id":999,"quantity":1,"unit":"kg"}`, status: http.StatusNotFound},
	} {
		t.Run(test.name, func(t *testing.T) {
			response := httptest.NewRecorder()
			request := httptest.NewRequest(test.method, test.path, strings.NewReader(test.body))
			handler.ServeHTTP(response, request)
			if response.Code != test.status {
				t.Fatalf("status = %d, want %d: %s", response.Code, test.status, response.Body.String())
			}
		})
	}

	validPantry := httptest.NewRecorder()
	handler.ServeHTTP(validPantry, httptest.NewRequest(http.MethodPut, "/api/pantry-items",
		strings.NewReader(`{"ingredient_id":`+strconv.Itoa(ingredient.ID)+`,"quantity":2,"unit":"kg"}`)))
	if validPantry.Code != http.StatusNoContent {
		t.Fatalf("PUT valid pantry status = %d: %s", validPantry.Code, validPantry.Body.String())
	}

	if _, err := repository.GetGroceryItem(999); err == nil {
		t.Fatal("GetGroceryItem() missing item returned nil error")
	}
	if _, err := repository.CreateGroceryItem(GroceryItem{Quantity: ptrFloat(1)}); err == nil {
		t.Fatal("CreateGroceryItem() without ingredient or name returned nil error")
	}
	if _, err := repository.CreateGroceryItem(GroceryItem{IngredientID: ptrInt(-1)}); err == nil {
		t.Fatal("CreateGroceryItem() with negative ingredient ID returned nil error")
	}
	if _, err := repository.UpdateGroceryItem(GroceryItem{ID: 999, Name: ptrString("Rice")}); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("UpdateGroceryItem() missing item error = %v, want sql.ErrNoRows", err)
	}
	if err := repository.DeleteGroceryItem(999); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("DeleteGroceryItem() missing item error = %v, want sql.ErrNoRows", err)
	}
	if err := repository.DeleteIngredientForAccount(0, 999); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("DeleteIngredientForAccount() missing item error = %v, want sql.ErrNoRows", err)
	}
}

func ptrFloat(value float64) *float64 { return &value }
func ptrInt(value int) *int           { return &value }
func ptrString(value string) *string  { return &value }

func TestInventoryHandlerErrorPaths(t *testing.T) {
	repository := newTestRepository(t)
	handler := newLegacyScopedTestAPI(t, repository)

	for _, test := range []struct {
		name   string
		method string
		path   string
		body   string
		status int
	}{
		{name: "invalid pantry update id", method: http.MethodPut, path: "/api/pantry-items/not-an-id", body: `{"quantity":1,"unit":"g"}`, status: http.StatusBadRequest},
		{name: "missing pantry update item", method: http.MethodPut, path: "/api/pantry-items/999", body: `{"quantity":1,"unit":"g"}`, status: http.StatusNotFound},
		{name: "invalid pantry delete id", method: http.MethodDelete, path: "/api/pantry-items/not-an-id", status: http.StatusBadRequest},
		{name: "missing pantry delete item", method: http.MethodDelete, path: "/api/pantry-items/999", status: http.StatusNotFound},
		{name: "invalid recipe ingredient id", method: http.MethodGet, path: "/api/recipes/not-an-id/ingredients", status: http.StatusBadRequest},
		{name: "missing recipe ingredients", method: http.MethodGet, path: "/api/recipes/999/ingredients", status: http.StatusNotFound},
	} {
		t.Run(test.name, func(t *testing.T) {
			response := httptest.NewRecorder()
			handler.ServeHTTP(response, httptest.NewRequest(test.method, test.path, strings.NewReader(test.body)))
			if response.Code != test.status {
				t.Fatalf("status = %d, want %d: %s", response.Code, test.status, response.Body.String())
			}
		})
	}

	if err := repository.Close(); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{
		"/api/ingredients",
		"/api/pantry-items",
		"/api/grocery-list",
		"/api/recipes/1/ingredients",
		"/api/pantry-items/1",
	} {
		t.Run("database error "+path, func(t *testing.T) {
			method := http.MethodGet
			if path == "/api/pantry-items/1" {
				method = http.MethodDelete
			}
			response := httptest.NewRecorder()
			handler.ServeHTTP(response, httptest.NewRequest(method, path, nil))
			if response.Code != http.StatusInternalServerError {
				t.Fatalf("%s %s status = %d, want 500: %s", method, path, response.Code, response.Body.String())
			}
		})
	}
}

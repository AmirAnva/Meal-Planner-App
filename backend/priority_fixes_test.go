package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestGuestSessionsIsolateData(t *testing.T) {
	store := newTestRepository(t)
	api := NewAPI(store)
	request := func(method, path, body string, cookies ...*http.Cookie) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, "https://meal-planner.example"+path, strings.NewReader(body))
		for _, cookie := range cookies {
			req.AddCookie(cookie)
		}
		response := httptest.NewRecorder()
		api.ServeHTTP(response, req)
		return response
	}
	const draft = `{"name":"Guest recipe","ingredients":["Rice"]}`
	if res := request("POST", "/api/recipes", draft); res.Code != http.StatusUnauthorized {
		t.Fatalf("anonymous write status = %d: %s", res.Code, res.Body)
	}
	guest := func() *http.Cookie {
		res := request("POST", "/api/guest-session", "")
		cookies := res.Result().Cookies()
		if res.Code != http.StatusNoContent || len(cookies) != 1 || !cookies[0].HttpOnly || !cookies[0].Secure {
			t.Fatalf("guest session status = %d, cookies = %v", res.Code, cookies)
		}
		return cookies[0]
	}
	first, second := guest(), guest()
	if res := request("POST", "/api/recipes", draft, first); res.Code != http.StatusCreated {
		t.Fatalf("guest create status = %d: %s", res.Code, res.Body)
	}
	for _, cookie := range []*http.Cookie{first, second} {
		res := request("GET", "/api/recipes", "", cookie)
		if res.Code != http.StatusOK || strings.Contains(res.Body.String(), "Guest recipe") != (cookie == first) {
			t.Fatalf("guest list status = %d: %s", res.Code, res.Body)
		}
	}
	invalid := &http.Cookie{Name: accountSessionCookie, Value: "expired"}
	if res := request("POST", "/api/recipes", draft, first, invalid); res.Code != http.StatusUnauthorized {
		t.Fatalf("expired account write status = %d: %s", res.Code, res.Body)
	}
}

func TestRescheduleProtectsTargetAndRollsBackOnFailure(t *testing.T) {
	store := newTestRepository(t)
	api := newLegacyScopedTestAPI(t, store)
	assign := func(date, name string) Meal {
		recipe, err := store.CreateRecipe(Recipe{Name: name})
		if err != nil {
			t.Fatal(err)
		}
		day, err := store.GetOrCreateDay(date)
		if err != nil {
			t.Fatal(err)
		}
		meal, err := store.AssignMeal(day.ID, recipe.ID, Dinner)
		if err != nil {
			t.Fatal(err)
		}
		return meal
	}
	source := assign("2026-12-02", "Source")
	target := assign("2026-12-03", "Target")
	input := rescheduleMealRequest{
		Source:     mealSlotVersion{ID: source.ID, RecipeID: source.RecipeID},
		SourceDate: "2026-12-02", SourceType: Dinner,
		TargetDate: "2026-12-03", TargetType: Dinner,
	}
	send := func(status int) *httptest.ResponseRecorder {
		body, err := json.Marshal(input)
		if err != nil {
			t.Fatal(err)
		}
		response := httptest.NewRecorder()
		api.ServeHTTP(response, httptest.NewRequest("POST", "/api/calendar/meals/reschedule", strings.NewReader(string(body))))
		if response.Code != status {
			t.Fatalf("reschedule status = %d, want %d: %s", response.Code, status, response.Body)
		}
		return response
	}
	conflict := send(http.StatusConflict)
	var response struct {
		Target occupiedMealSlot `json:"target"`
	}
	if err := json.Unmarshal(conflict.Body.Bytes(), &response); err != nil || response.Target.ID != target.ID || response.Target.RecipeID != target.RecipeID {
		t.Fatalf("unexpected conflict: %s", conflict.Body)
	}
	input.Replace = &response.Target.mealSlotVersion
	if _, err := store.db.Exec(`CREATE TRIGGER reject_move BEFORE UPDATE OF day_id ON meals
		BEGIN SELECT RAISE(ABORT, 'forced move failure'); END`); err != nil {
		t.Fatal(err)
	}
	send(http.StatusInternalServerError)
	for _, expected := range []Meal{source, target} {
		meal, err := store.GetMeal(expected.DayID, Dinner)
		if err != nil || meal.ID != expected.ID {
			t.Fatalf("failed move changed slot: %+v, %v", meal, err)
		}
	}
	if _, err := store.db.Exec(`DROP TRIGGER reject_move`); err != nil {
		t.Fatal(err)
	}
	send(http.StatusOK)
	meal, err := store.GetMeal(target.DayID, Dinner)
	if err != nil || meal.ID != source.ID {
		t.Fatalf("target after move = %+v, %v", meal, err)
	}
	send(http.StatusConflict)
}

func TestMixedGroceryGenerationUsesOnePantryBalance(t *testing.T) {
	store := newTestRepository(t)
	grams := "g"
	first, ingredient := createRecipeWithIngredient(t, store, "Measured", "Flour", floatPointer(100), &grams)
	second, _ := createRecipeWithIngredient(t, store, "Estimated", "Flour", nil, &grams)
	if err := store.PutPantryItem(PantryItem{IngredientID: ingredient.ID, Quantity: 100, Unit: &grams}); err != nil {
		t.Fatal(err)
	}
	api := newLegacyScopedTestAPI(t, store)
	for _, add := range []bool{false, true} {
		body := fmt.Sprintf(`{"recipe_ids":[%d,%d],"estimate_missing":true,"add_to_list":%t}`, first.ID, second.ID, add)
		response := httptest.NewRecorder()
		api.ServeHTTP(response, httptest.NewRequest("POST", "/api/grocery-list/generate", strings.NewReader(body)))
		var result groceryGeneration
		if response.Code != http.StatusOK || json.Unmarshal(response.Body.Bytes(), &result) != nil ||
			!result.Estimated || len(result.Requirements) != 1 || result.Requirements[0].MissingQuantity != 1 {
			t.Fatalf("unexpected mixed generation result: %d %s", response.Code, response.Body)
		}
		items, err := store.ListGroceryItems()
		if err != nil || (!add && len(items) != 0) || (add && (len(items) != 1 || items[0].Quantity == nil || *items[0].Quantity != 1)) {
			t.Fatalf("unexpected grocery writes for add=%t: %+v, %v", add, items, err)
		}
	}
}

func TestAuthAndRequestLimits(t *testing.T) {
	api := NewAPI(newTestRepository(t))
	request := func(path, body string, expected int) {
		t.Helper()
		response := httptest.NewRecorder()
		api.ServeHTTP(response, httptest.NewRequest("POST", path, strings.NewReader(body)))
		if response.Code != expected {
			t.Fatalf("%s status = %d, want %d: %s", path, response.Code, expected, response.Body)
		}
	}
	request("/api/accounts", strings.Repeat(" ", apiBodyLimit+1), http.StatusRequestEntityTooLarge)
	for i := 0; i < 15; i++ {
		request("/api/accounts/login", "{}", http.StatusBadRequest)
	}
	request("/api/accounts", "{}", http.StatusTooManyRequests)
}

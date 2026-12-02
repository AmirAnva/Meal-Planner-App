package main

import (
	"database/sql"
	"errors"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestAccountHTTPAdditionalEdgeCases(t *testing.T) {
	handler, _ := newTestAPI(t)

	for _, test := range []struct {
		name   string
		method string
		path   string
		body   string
		status int
	}{
		{name: "malformed registration JSON", method: http.MethodPost, path: "/api/accounts", body: `{"name":`, status: http.StatusBadRequest},
		{name: "unknown registration field", method: http.MethodPost, path: "/api/accounts", body: `{"name":"Jamie","password":"correct horse","typical_servings":2,"extra":true}`, status: http.StatusBadRequest},
	} {
		t.Run(test.name, func(t *testing.T) {
			response := httptest.NewRecorder()
			handler.ServeHTTP(response, httptest.NewRequest(test.method, test.path, strings.NewReader(test.body)))
			if response.Code != test.status {
				t.Fatalf("status = %d, want %d: %s", response.Code, test.status, response.Body.String())
			}
		})
	}

	logout := httptest.NewRecorder()
	handler.ServeHTTP(logout, httptest.NewRequest(http.MethodPost, "/api/accounts/logout", nil))
	if logout.Code != http.StatusNoContent {
		t.Fatalf("logout without cookie status = %d, want 204", logout.Code)
	}
	if cookies := logout.Result().Cookies(); len(cookies) != 1 || cookies[0].MaxAge >= 0 {
		t.Fatalf("logout cookie = %+v, want expired session cookie", cookies)
	}

	register := httptest.NewRecorder()
	handler.ServeHTTP(register, httptest.NewRequest(http.MethodPost, "/api/accounts",
		strings.NewReader(`{"name":"Jamie","password":"correct horse","typical_servings":2}`)))
	if register.Code != http.StatusCreated {
		t.Fatalf("registration status = %d: %s", register.Code, register.Body.String())
	}
	cookies := register.Result().Cookies()
	if len(cookies) != 1 {
		t.Fatalf("registration returned %d cookies, want one", len(cookies))
	}
	update := httptest.NewRequest(http.MethodPut, "/api/account", strings.NewReader(`{"name":"Jamie","typical_servings":2,"extra":true}`))
	update.AddCookie(cookies[0])
	updateResponse := httptest.NewRecorder()
	handler.ServeHTTP(updateResponse, update)
	if updateResponse.Code != http.StatusBadRequest {
		t.Fatalf("unknown profile update field status = %d, want 400: %s", updateResponse.Code, updateResponse.Body.String())
	}
}

func TestAccountHTTPDatabaseFailures(t *testing.T) {
	repository := newTestRepository(t)
	account, err := repository.CreateAccount(Account{Name: "Failure User", TypicalServings: 2}, "not-used")
	if err != nil {
		t.Fatal(err)
	}
	const token = "session-token"
	if err := repository.CreateAccountSession(account.ID, hashSessionToken(token), time.Now().Add(time.Hour).Unix()); err != nil {
		t.Fatal(err)
	}
	handler := newLegacyScopedTestAPI(t, repository)
	if err := repository.Close(); err != nil {
		t.Fatal(err)
	}

	for _, test := range []struct {
		name    string
		request *http.Request
		status  int
	}{
		{
			name:    "login database failure",
			request: httptest.NewRequest(http.MethodPost, "/api/accounts/login", strings.NewReader(`{"name":"Failure User","password":"correct horse"}`)),
			status:  http.StatusInternalServerError,
		},
		{
			name:    "profile session lookup failure",
			request: httptest.NewRequest(http.MethodGet, "/api/account", nil),
			status:  http.StatusInternalServerError,
		},
		{
			name:    "logout database failure",
			request: httptest.NewRequest(http.MethodPost, "/api/accounts/logout", nil),
			status:  http.StatusInternalServerError,
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			if test.name != "login database failure" {
				test.request.AddCookie(&http.Cookie{Name: accountSessionCookie, Value: token})
			}
			response := httptest.NewRecorder()
			handler.ServeHTTP(response, test.request)
			if response.Code != test.status {
				t.Fatalf("status = %d, want %d: %s", response.Code, test.status, response.Body.String())
			}
		})
	}

	register := httptest.NewRecorder()
	handler.ServeHTTP(register, httptest.NewRequest(http.MethodPost, "/api/accounts", strings.NewReader(`{"name":"New User","password":"correct horse","typical_servings":2}`)))
	if register.Code != http.StatusInternalServerError {
		t.Fatalf("registration database failure status = %d, want 500: %s", register.Code, register.Body.String())
	}
}

func TestGroceryHTTPTransferAndGenerationEdges(t *testing.T) {
	repository := newTestRepository(t)
	handler := newLegacyScopedTestAPI(t, repository)

	recipe, err := repository.CreateRecipe(Recipe{
		Name:         "Soup",
		Instructions: []string{"Cook"},
		StructuredIngredients: []RecipeIngredientInput{
			{Name: "Rice", Quantity: 1, Unit: "kg"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	incompleteRecipe, err := repository.CreateRecipe(Recipe{Name: "Plain rice", Ingredients: []string{"Rice"}})
	if err != nil {
		t.Fatal(err)
	}
	incomplete := httptest.NewRecorder()
	handler.ServeHTTP(incomplete, httptest.NewRequest(http.MethodPost, "/api/grocery-list/generate",
		strings.NewReader(`{"recipe_ids":[`+strconv.Itoa(incompleteRecipe.ID)+`]}`)))
	if incomplete.Code != http.StatusUnprocessableEntity {
		t.Fatalf("incomplete recipe generation status = %d, want 422: %s", incomplete.Code, incomplete.Body.String())
	}

	noAdd := httptest.NewRecorder()
	handler.ServeHTTP(noAdd, httptest.NewRequest(http.MethodPost, "/api/grocery-list/generate",
		strings.NewReader(`{"recipe_ids":[`+strconv.Itoa(recipe.ID)+`]}`)))
	if noAdd.Code != http.StatusOK {
		t.Fatalf("generation without adding status = %d: %s", noAdd.Code, noAdd.Body.String())
	}
	items, err := repository.ListGroceryItems()
	if err != nil || len(items) != 0 {
		t.Fatalf("grocery list after generation without add = %+v, %v; want empty", items, err)
	}

	name, quantity, unit := "Loose rice", 1.0, "kg"
	notPurchased, err := repository.CreateGroceryItem(GroceryItem{Name: &name, Quantity: &quantity, Unit: &unit})
	if err != nil {
		t.Fatal(err)
	}
	notPurchasedResponse := httptest.NewRecorder()
	handler.ServeHTTP(notPurchasedResponse, httptest.NewRequest(http.MethodPost, "/api/grocery-list/"+strconv.Itoa(notPurchased.ID)+"/transfer", nil))
	if notPurchasedResponse.Code != http.StatusConflict {
		t.Fatalf("transfer unpurchased item status = %d, want 409: %s", notPurchasedResponse.Code, notPurchasedResponse.Body.String())
	}

	purchased, err := repository.CreateGroceryItem(GroceryItem{Name: &name, Quantity: &quantity, Unit: &unit, Purchased: true})
	if err != nil {
		t.Fatal(err)
	}
	cups := "cup"
	ingredient, err := repository.CreateIngredient(Ingredient{Name: "Loose rice"})
	if err != nil {
		t.Fatal(err)
	}
	if err := repository.PutPantryItem(PantryItem{IngredientID: ingredient.ID, Quantity: 1, Unit: &cups}); err != nil {
		t.Fatal(err)
	}
	incompatible := httptest.NewRecorder()
	handler.ServeHTTP(incompatible, httptest.NewRequest(http.MethodPost, "/api/grocery-list/"+strconv.Itoa(purchased.ID)+"/transfer", nil))
	if incompatible.Code != http.StatusConflict {
		t.Fatalf("transfer incompatible item status = %d, want 409: %s", incompatible.Code, incompatible.Body.String())
	}
	stillThere, err := repository.GetGroceryItem(purchased.ID)
	if err != nil || !stillThere.Purchased {
		t.Fatalf("incompatible transfer item = %+v, %v; want retained purchased item", stillThere, err)
	}

	missing := httptest.NewRecorder()
	handler.ServeHTTP(missing, httptest.NewRequest(http.MethodPost, "/api/grocery-list/999/transfer", nil))
	if missing.Code != http.StatusNotFound {
		t.Fatalf("transfer missing item status = %d, want 404: %s", missing.Code, missing.Body.String())
	}
	invalidID := httptest.NewRecorder()
	handler.ServeHTTP(invalidID, httptest.NewRequest(http.MethodPost, "/api/grocery-list/not-an-id/transfer", nil))
	if invalidID.Code != http.StatusBadRequest {
		t.Fatalf("transfer invalid ID status = %d, want 400: %s", invalidID.Code, invalidID.Body.String())
	}
}

func TestGroceryAccountScopeAndInvalidUpdates(t *testing.T) {
	repository := newTestRepository(t)
	owner, err := repository.CreateAccount(Account{Name: "Grocery owner", TypicalServings: 2}, "hash")
	if err != nil {
		t.Fatal(err)
	}
	other, err := repository.CreateAccount(Account{Name: "Other owner", TypicalServings: 2}, "hash")
	if err != nil {
		t.Fatal(err)
	}
	ownerID, otherID := owner.ID, other.ID
	ingredient, err := repository.CreateIngredientForAccount(ownerID, Ingredient{Name: "Tea"})
	if err != nil {
		t.Fatal(err)
	}
	quantity, unit := 1.0, "cup"
	item, err := repository.CreateGroceryItemForAccount(ownerID, GroceryItem{
		IngredientID: &ingredient.ID, Name: &ingredient.Name, Quantity: &quantity, Unit: &unit,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := repository.GetGroceryItemForAccount(otherID, item.ID); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("cross-account grocery lookup error = %v, want sql.ErrNoRows", err)
	}

	handler := newLegacyScopedTestAPI(t, repository)
	token := "owner-session-token"
	if err := repository.CreateAccountSession(ownerID, hashSessionToken(token), time.Now().Add(time.Hour).Unix()); err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		name string
		body string
	}{
		{name: "malformed JSON", body: `{"name":`},
		{name: "unknown field", body: `{"name":"Tea","unexpected":true}`},
		{name: "missing identity", body: `{"quantity":1}`},
		{name: "invalid quantity", body: `{"name":"Tea","quantity":-1}`},
		{name: "unknown ingredient", body: `{"ingredient_id":999}`},
	} {
		t.Run(test.name, func(t *testing.T) {
			request := httptest.NewRequest(http.MethodPut, "/api/grocery-list/"+strconv.Itoa(item.ID), strings.NewReader(test.body))
			request.AddCookie(&http.Cookie{Name: accountSessionCookie, Value: token})
			response := httptest.NewRecorder()
			handler.ServeHTTP(response, request)
			if response.Code != http.StatusBadRequest {
				t.Fatalf("status = %d, want 400: %s", response.Code, response.Body.String())
			}
		})
	}

	crossAccount := httptest.NewRecorder()
	crossRequest := httptest.NewRequest(http.MethodPut, "/api/grocery-list/"+strconv.Itoa(item.ID), strings.NewReader(`{"name":"Tea","quantity":2}`))
	if err := repository.CreateAccountSession(otherID, hashSessionToken("other-session"), time.Now().Add(time.Hour).Unix()); err != nil {
		t.Fatal(err)
	}
	crossRequest.AddCookie(&http.Cookie{Name: accountSessionCookie, Value: "other-session"})
	handler.ServeHTTP(crossAccount, crossRequest)
	if crossAccount.Code != http.StatusNotFound {
		t.Fatalf("cross-account grocery update status = %d, want 404: %s", crossAccount.Code, crossAccount.Body.String())
	}
}

func TestGroceryCreateRejectsContentAfterJSON(t *testing.T) {
	repository := newTestRepository(t)
	handler := newLegacyScopedTestAPI(t, repository)
	const item = `{"name":"Rice","quantity":1,"unit":"kg"}`

	for _, tc := range []struct {
		name   string
		suffix string
	}{
		{"second JSON object", ` {"name":"Beans"}`},
		{"second JSON value", " null"},
		{"malformed trailing content", " garbage"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			response := httptest.NewRecorder()
			handler.ServeHTTP(response, httptest.NewRequest(http.MethodPost, "/api/grocery-list", strings.NewReader(item+tc.suffix)))
			if response.Code != http.StatusBadRequest {
				t.Fatalf("create grocery item status = %d, want 400: %s", response.Code, response.Body)
			}
		})
	}
	items, err := repository.ListGroceryItems()
	if err != nil || len(items) != 0 {
		t.Fatalf("grocery list after rejected requests = %+v, %v; want empty", items, err)
	}

	response := httptest.NewRecorder()
	handler.ServeHTTP(response, httptest.NewRequest(http.MethodPost, "/api/grocery-list", strings.NewReader(item+" \n\t")))
	if response.Code != http.StatusCreated {
		t.Fatalf("create grocery item with trailing whitespace status = %d, want 201: %s", response.Code, response.Body)
	}
}

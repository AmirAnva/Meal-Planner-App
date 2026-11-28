package main

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/bcrypt"
)

func TestAccountRegistrationProfileAndLoginLifecycle(t *testing.T) {
	handler, dataPath := newTestAPI(t)
	register := httptest.NewRequest(http.MethodPost, "/api/accounts", strings.NewReader(`{
		"name":"Jamie",
		"password":"correct horse",
		"dietary_preferences":["vegetarian"],
		"dietary_restrictions":["peanuts"],
		"typical_servings":4
	}`))
	registerResponse := httptest.NewRecorder()
	handler.ServeHTTP(registerResponse, register)
	if registerResponse.Code != http.StatusCreated {
		t.Fatalf("register status = %d, want %d: %s", registerResponse.Code, http.StatusCreated, registerResponse.Body.String())
	}
	if strings.Contains(registerResponse.Body.String(), "password") || strings.Contains(registerResponse.Body.String(), "correct horse") {
		t.Fatalf("registration response exposed password data: %s", registerResponse.Body.String())
	}
	var created Account
	if err := json.Unmarshal(registerResponse.Body.Bytes(), &created); err != nil {
		t.Fatalf("decode account response: %v", err)
	}
	if created.Name != "Jamie" || created.TypicalServings != 4 || len(created.DietaryPreferences) != 1 || created.DietaryPreferences[0] != "vegetarian" {
		t.Fatalf("unexpected registered profile: %+v", created)
	}
	persisted, err := OpenSQLiteRepository(dataPath)
	if err != nil {
		t.Fatalf("reopen account database: %v", err)
	}
	defer persisted.Close()
	_, passwordHash, err := persisted.GetAccountByName("Jamie")
	if err != nil {
		t.Fatalf("load persisted account: %v", err)
	}
	if passwordHash == "correct horse" {
		t.Fatal("account password was persisted in plain text")
	}
	if err := bcrypt.CompareHashAndPassword([]byte(passwordHash), []byte("correct horse")); err != nil {
		t.Fatalf("verify stored password hash: %v", err)
	}
	cookies := registerResponse.Result().Cookies()
	if len(cookies) != 1 || cookies[0].Name != accountSessionCookie || !cookies[0].HttpOnly || cookies[0].SameSite != http.SameSiteStrictMode {
		t.Fatalf("registration session cookie = %+v, want HttpOnly account cookie", cookies)
	}

	profileRequest := httptest.NewRequest(http.MethodGet, "/api/account", nil)
	profileRequest.AddCookie(cookies[0])
	profileResponse := httptest.NewRecorder()
	handler.ServeHTTP(profileResponse, profileRequest)
	if profileResponse.Code != http.StatusOK || strings.Contains(profileResponse.Body.String(), "password") {
		t.Fatalf("GET profile = (%d, %s), want password-free 200 response", profileResponse.Code, profileResponse.Body.String())
	}

	updateRequest := httptest.NewRequest(http.MethodPut, "/api/account", strings.NewReader(`{
		"name":"Jamie C",
		"password":"new password",
		"dietary_preferences":["vegan"],
		"dietary_restrictions":[],
		"typical_servings":2
	}`))
	updateRequest.AddCookie(cookies[0])
	updateResponse := httptest.NewRecorder()
	handler.ServeHTTP(updateResponse, updateRequest)
	if updateResponse.Code != http.StatusOK {
		t.Fatalf("PUT profile status = %d, want %d: %s", updateResponse.Code, http.StatusOK, updateResponse.Body.String())
	}
	var updated Account
	if err := json.Unmarshal(updateResponse.Body.Bytes(), &updated); err != nil {
		t.Fatalf("decode updated profile: %v", err)
	}
	if updated.Name != "Jamie C" || updated.TypicalServings != 2 || len(updated.DietaryPreferences) != 1 || updated.DietaryPreferences[0] != "vegan" || len(updated.DietaryRestrictions) != 0 {
		t.Fatalf("updated profile = %+v", updated)
	}

	logoutRequest := httptest.NewRequest(http.MethodPost, "/api/accounts/logout", nil)
	logoutRequest.AddCookie(cookies[0])
	logoutResponse := httptest.NewRecorder()
	handler.ServeHTTP(logoutResponse, logoutRequest)
	if logoutResponse.Code != http.StatusNoContent {
		t.Fatalf("logout status = %d, want %d", logoutResponse.Code, http.StatusNoContent)
	}
	profileRequest = httptest.NewRequest(http.MethodGet, "/api/account", nil)
	profileRequest.AddCookie(cookies[0])
	profileResponse = httptest.NewRecorder()
	handler.ServeHTTP(profileResponse, profileRequest)
	if profileResponse.Code != http.StatusUnauthorized {
		t.Fatalf("GET profile after logout status = %d, want %d", profileResponse.Code, http.StatusUnauthorized)
	}

	wrongPasswordRequest := httptest.NewRequest(http.MethodPost, "/api/accounts/login", strings.NewReader(`{"name":"jamie c","password":"correct horse"}`))
	wrongPasswordResponse := httptest.NewRecorder()
	handler.ServeHTTP(wrongPasswordResponse, wrongPasswordRequest)
	if wrongPasswordResponse.Code != http.StatusUnauthorized {
		t.Fatalf("old password login status = %d, want %d", wrongPasswordResponse.Code, http.StatusUnauthorized)
	}

	loginRequest := httptest.NewRequest(http.MethodPost, "/api/accounts/login", strings.NewReader(`{"name":"jamie c","password":"new password"}`))
	loginResponse := httptest.NewRecorder()
	handler.ServeHTTP(loginResponse, loginRequest)
	if loginResponse.Code != http.StatusOK || strings.Contains(loginResponse.Body.String(), "password") {
		t.Fatalf("login response = (%d, %s), want password-free 200 response", loginResponse.Code, loginResponse.Body.String())
	}
}

func TestAccountRegistrationValidationAndDuplicate(t *testing.T) {
	handler, _ := newTestAPI(t)
	for _, body := range []string{
		`{"name":"Jamie","password":"short","typical_servings":2}`,
		`{"name":"Jamie","password":"correct horse","typical_servings":0}`,
		`{"name":"Jamie","password":"correct horse","dietary_preferences":["  "],"typical_servings":2}`,
	} {
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, httptest.NewRequest(http.MethodPost, "/api/accounts", strings.NewReader(body)))
		if response.Code != http.StatusBadRequest {
			t.Errorf("registration with %s status = %d, want %d", body, response.Code, http.StatusBadRequest)
		}
	}
	for _, name := range []string{"Jamie", "jamie"} {
		response := httptest.NewRecorder()
		body := `{"name":"` + name + `","password":"correct horse","typical_servings":2}`
		handler.ServeHTTP(response, httptest.NewRequest(http.MethodPost, "/api/accounts", strings.NewReader(body)))
		wantStatus := http.StatusCreated
		if name == "jamie" {
			wantStatus = http.StatusConflict
		}
		if response.Code != wantStatus {
			t.Errorf("registration for %q status = %d, want %d: %s", name, response.Code, wantStatus, response.Body.String())
		}
	}
}

func TestAccountProfileRequiresSession(t *testing.T) {
	handler, _ := newTestAPI(t)
	for _, method := range []string{http.MethodGet, http.MethodPut} {
		response := httptest.NewRecorder()
		request := httptest.NewRequest(method, "/api/account", strings.NewReader(`{"name":"Jamie","typical_servings":2}`))
		handler.ServeHTTP(response, request)
		if response.Code != http.StatusUnauthorized {
			t.Errorf("%s profile without session status = %d, want %d", method, response.Code, http.StatusUnauthorized)
		}
	}
}

func TestNormalizeAndValidateAccountUnitCases(t *testing.T) {
	account := normalizeAccount(Account{
		Name:                "  Jamie  ",
		DietaryPreferences:  []string{" vegetarian ", "  "},
		DietaryRestrictions: nil,
		TypicalServings:     4,
	})
	if account.Name != "Jamie" {
		t.Fatalf("normalized name = %q, want Jamie", account.Name)
	}
	if len(account.DietaryPreferences) != 2 || account.DietaryPreferences[0] != "vegetarian" {
		t.Fatalf("normalized preferences = %#v", account.DietaryPreferences)
	}
	if account.DietaryRestrictions == nil || len(account.DietaryRestrictions) != 0 {
		t.Fatalf("nil restrictions normalized to %#v, want empty slice", account.DietaryRestrictions)
	}

	tests := []struct {
		name    string
		account Account
		want    bool
	}{
		{name: "valid", account: Account{Name: "Jamie", TypicalServings: 1}, want: true},
		{name: "empty name", account: Account{Name: " ", TypicalServings: 2}},
		{name: "servings below range", account: Account{Name: "Jamie", TypicalServings: 0}},
		{name: "servings above range", account: Account{Name: "Jamie", TypicalServings: 21}},
		{name: "empty preference", account: Account{Name: "Jamie", TypicalServings: 2, DietaryPreferences: []string{""}}},
		{name: "too many preferences", account: Account{Name: "Jamie", TypicalServings: 2, DietaryPreferences: make([]string, maxPreferenceCount+1)}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := test.account.validate(); got != test.want {
				t.Fatalf("validate() = %v, want %v", got, test.want)
			}
		})
	}
}

func TestValidPasswordUnitCases(t *testing.T) {
	tests := []struct {
		password string
		want     bool
	}{
		{password: strings.Repeat("a", minPasswordLength-1), want: false},
		{password: strings.Repeat("a", minPasswordLength), want: true},
		{password: strings.Repeat("a", maxPasswordLength), want: true},
		{password: strings.Repeat("a", maxPasswordLength+1), want: false},
		{password: "1234567", want: false},
		{password: "", want: false},
	}
	for _, test := range tests {
		if got := validPassword(test.password); got != test.want {
			t.Errorf("validPassword(%q) = %v, want %v", test.password, got, test.want)
		}
	}
}

func TestSessionTokenHashAndLifecycleUnit(t *testing.T) {
	first := hashSessionToken("token")
	if first != hashSessionToken("token") {
		t.Fatal("hashSessionToken is not deterministic")
	}
	if first == hashSessionToken("other-token") {
		t.Fatal("different session tokens produced the same hash")
	}

	repository := newTestRepository(t)
	account, err := repository.CreateAccount(Account{Name: "Session User", TypicalServings: 2}, "hash")
	if err != nil {
		t.Fatalf("CreateAccount(): %v", err)
	}

	validHash := "valid-session-hash"
	if err := repository.CreateAccountSession(account.ID, validHash, time.Now().Add(time.Hour).Unix()); err != nil {
		t.Fatalf("CreateAccountSession(): %v", err)
	}
	gotAccountID, err := repository.GetAccountIDBySession(validHash)
	if err != nil || gotAccountID != account.ID {
		t.Fatalf("GetAccountIDBySession() = (%d, %v), want (%d, nil)", gotAccountID, err, account.ID)
	}
	if err := repository.DeleteAccountSession(validHash); err != nil {
		t.Fatalf("DeleteAccountSession(): %v", err)
	}
	if _, err := repository.GetAccountIDBySession(validHash); !errors.Is(err, ErrSessionNotFound) {
		t.Fatalf("session lookup after logout error = %v, want ErrSessionNotFound", err)
	}

	expiredHash := "expired-session-hash"
	if err := repository.CreateAccountSession(account.ID, expiredHash, time.Now().Add(-time.Hour).Unix()); err != nil {
		t.Fatalf("CreateAccountSession(expired): %v", err)
	}
	if _, err := repository.GetAccountIDBySession(expiredHash); !errors.Is(err, ErrSessionNotFound) {
		t.Fatalf("expired session lookup error = %v, want ErrSessionNotFound", err)
	}
}

func TestAccountRepositoryDuplicateAndUpdateUnit(t *testing.T) {
	repository := newTestRepository(t)
	alice, err := repository.CreateAccount(Account{
		Name:                "Alice",
		DietaryPreferences:  []string{"vegetarian"},
		DietaryRestrictions: []string{"peanuts"},
		TypicalServings:     2,
	}, "alice-hash")
	if err != nil {
		t.Fatalf("create Alice: %v", err)
	}
	if _, err := repository.CreateAccount(Account{Name: "alice", TypicalServings: 3}, "duplicate-hash"); !errors.Is(err, ErrAccountExists) {
		t.Fatalf("case-insensitive duplicate error = %v, want ErrAccountExists", err)
	}

	bob, err := repository.CreateAccount(Account{Name: "Bob", TypicalServings: 4}, "bob-hash")
	if err != nil {
		t.Fatalf("create Bob: %v", err)
	}
	_, err = repository.UpdateAccount(Account{
		ID:                  bob.ID,
		Name:                "ALICE",
		DietaryPreferences:  []string{"vegan"},
		DietaryRestrictions: []string{},
		TypicalServings:     1,
	}, "")
	if !errors.Is(err, ErrAccountExists) {
		t.Fatalf("Bob rename to Alice error = %v, want ErrAccountExists", err)
	}

	alice.Name = "Alice Updated"
	alice.DietaryPreferences = []string{"vegan"}
	alice.TypicalServings = 5
	updated, err := repository.UpdateAccount(alice, "")
	if err != nil {
		t.Fatalf("UpdateAccount(): %v", err)
	}
	if updated.Name != "Alice Updated" || updated.TypicalServings != 5 {
		t.Fatalf("updated account = %+v", updated)
	}
	got, err := repository.GetAccount(alice.ID)
	if err != nil {
		t.Fatalf("GetAccount(): %v", err)
	}
	if got.Name != "Alice Updated" || len(got.DietaryPreferences) != 1 || got.DietaryPreferences[0] != "vegan" {
		t.Fatalf("persisted account = %+v", got)
	}
	if _, err := repository.GetAccount(999999); !errors.Is(err, ErrAccountNotFound) {
		t.Fatalf("unknown account error = %v, want ErrAccountNotFound", err)
	}
}

func TestLoginAndUpdateEdgeCases(t *testing.T) {
	handler, _ := newTestAPI(t)

	register := func(name, password string) *http.Cookie {
		t.Helper()
		body := `{"name":"` + name + `","password":"` + password + `","typical_servings":2}`
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, httptest.NewRequest(http.MethodPost, "/api/accounts", strings.NewReader(body)))
		if response.Code != http.StatusCreated {
			t.Fatalf("register %s status = %d: %s", name, response.Code, response.Body.String())
		}
		return response.Result().Cookies()[0]
	}

	aliceCookie := register("Alice", "alice password")
	_ = register("Bob", "bob password")

	loginCases := []struct {
		name string
		body string
	}{
		{name: "malformed JSON", body: `{"name":`},
		{name: "missing name", body: `{"password":"alice password"}`},
		{name: "missing password", body: `{"name":"Alice"}`},
		{name: "unknown account", body: `{"name":"Nobody","password":"alice password"}`},
		{name: "wrong password", body: `{"name":"Alice","password":"wrong password"}`},
	}
	for _, test := range loginCases {
		t.Run(test.name, func(t *testing.T) {
			response := httptest.NewRecorder()
			handler.ServeHTTP(response, httptest.NewRequest(http.MethodPost, "/api/accounts/login", strings.NewReader(test.body)))
			if test.name == "malformed JSON" || test.name == "missing name" || test.name == "missing password" {
				if response.Code != http.StatusBadRequest {
					t.Fatalf("login status = %d, want %d: %s", response.Code, http.StatusBadRequest, response.Body.String())
				}
			} else if response.Code != http.StatusUnauthorized {
				t.Fatalf("login status = %d, want %d: %s", response.Code, http.StatusUnauthorized, response.Body.String())
			}
		})
	}

	loginResponse := httptest.NewRecorder()
	handler.ServeHTTP(loginResponse, httptest.NewRequest(http.MethodPost, "/api/accounts/login", strings.NewReader(`{"name":"  ALICE ","password":"alice password"}`)))
	if loginResponse.Code != http.StatusOK {
		t.Fatalf("case-insensitive login status = %d: %s", loginResponse.Code, loginResponse.Body.String())
	}

	duplicateUpdate := httptest.NewRequest(http.MethodPut, "/api/account", strings.NewReader(`{"name":"Bob","typical_servings":3}`))
	duplicateUpdate.AddCookie(aliceCookie)
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, duplicateUpdate)
	if response.Code != http.StatusConflict {
		t.Fatalf("duplicate name update status = %d, want %d: %s", response.Code, http.StatusConflict, response.Body.String())
	}

	for _, body := range []string{
		`{"name":" ","typical_servings":2}`,
		`{"name":"Alice","typical_servings":21}`,
		`{"name":"Alice","password":"short","typical_servings":2}`,
		`{"name":"Alice","dietary_preferences":[""],"typical_servings":2}`,
	} {
		update := httptest.NewRequest(http.MethodPut, "/api/account", strings.NewReader(body))
		update.AddCookie(aliceCookie)
		response = httptest.NewRecorder()
		handler.ServeHTTP(response, update)
		if response.Code != http.StatusBadRequest {
			t.Errorf("invalid update %s status = %d, want %d", body, response.Code, http.StatusBadRequest)
		}
	}

	forged := &http.Cookie{Name: accountSessionCookie, Value: "forged-token"}
	profile := httptest.NewRequest(http.MethodGet, "/api/account", nil)
	profile.AddCookie(forged)
	response = httptest.NewRecorder()
	handler.ServeHTTP(response, profile)
	if response.Code != http.StatusUnauthorized {
		t.Fatalf("forged session status = %d, want %d", response.Code, http.StatusUnauthorized)
	}
}

func TestRecipesAndPantryAreSeparateBetweenAccounts(t *testing.T) {
	handler, _ := newTestAPI(t)

	register := func(name string) *http.Cookie {
		t.Helper()
		body := `{"name":"` + name + `","password":"correct horse","typical_servings":2}`
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, httptest.NewRequest(http.MethodPost, "/api/accounts", strings.NewReader(body)))
		if response.Code != http.StatusCreated {
			t.Fatalf("register %s status = %d: %s", name, response.Code, response.Body.String())
		}
		cookies := response.Result().Cookies()
		if len(cookies) != 1 {
			t.Fatalf("register %s returned %d cookies", name, len(cookies))
		}
		return cookies[0]
	}

	aliceCookie := register("Alice")
	bobCookie := register("Bob")

	createAliceRecipe := httptest.NewRequest(http.MethodPost, "/api/recipes", strings.NewReader(`{"name":"Alice Soup","ingredients":[],"instructions":[]}`))
	createAliceRecipe.AddCookie(aliceCookie)
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, createAliceRecipe)
	if response.Code != http.StatusCreated {
		t.Fatalf("Alice create recipe status = %d: %s", response.Code, response.Body.String())
	}
	var aliceRecipe Recipe
	if err := json.Unmarshal(response.Body.Bytes(), &aliceRecipe); err != nil {
		t.Fatalf("decode Alice recipe: %v", err)
	}

	listAlice := httptest.NewRequest(http.MethodGet, "/api/recipes", nil)
	listAlice.AddCookie(aliceCookie)
	response = httptest.NewRecorder()
	handler.ServeHTTP(response, listAlice)
	var aliceRecipes []Recipe
	if err := json.Unmarshal(response.Body.Bytes(), &aliceRecipes); err != nil {
		t.Fatalf("decode Alice recipes: %v", err)
	}
	if len(aliceRecipes) != 1 || aliceRecipes[0].Name != "Alice Soup" {
		t.Fatalf("Alice recipes = %+v", aliceRecipes)
	}

	listBob := httptest.NewRequest(http.MethodGet, "/api/recipes", nil)
	listBob.AddCookie(bobCookie)
	response = httptest.NewRecorder()
	handler.ServeHTTP(response, listBob)
	var bobRecipes []Recipe
	if err := json.Unmarshal(response.Body.Bytes(), &bobRecipes); err != nil {
		t.Fatalf("decode Bob recipes: %v", err)
	}
	if len(bobRecipes) != 0 {
		t.Fatalf("Bob recipes = %+v, want no shared Alice recipes", bobRecipes)
	}

	createAliceIngredient := httptest.NewRequest(http.MethodPost, "/api/ingredients", strings.NewReader(`{"name":"Rice"}`))
	createAliceIngredient.AddCookie(aliceCookie)
	response = httptest.NewRecorder()
	handler.ServeHTTP(response, createAliceIngredient)
	if response.Code != http.StatusCreated {
		t.Fatalf("Alice create ingredient status = %d: %s", response.Code, response.Body.String())
	}
	var rice Ingredient
	if err := json.Unmarshal(response.Body.Bytes(), &rice); err != nil {
		t.Fatalf("decode Alice ingredient: %v", err)
	}

	saveAlicePantry := httptest.NewRequest(http.MethodPut, "/api/pantry-items", strings.NewReader(`{"ingredient_id":`+strconv.Itoa(rice.ID)+`,"quantity":2,"unit":"kg"}`))
	saveAlicePantry.AddCookie(aliceCookie)
	response = httptest.NewRecorder()
	handler.ServeHTTP(response, saveAlicePantry)
	if response.Code != http.StatusNoContent {
		t.Fatalf("Alice save pantry status = %d: %s", response.Code, response.Body.String())
	}

	listBobPantry := httptest.NewRequest(http.MethodGet, "/api/pantry-items", nil)
	listBobPantry.AddCookie(bobCookie)
	response = httptest.NewRecorder()
	handler.ServeHTTP(response, listBobPantry)
	var bobPantry []PantryItem
	if err := json.Unmarshal(response.Body.Bytes(), &bobPantry); err != nil {
		t.Fatalf("decode Bob pantry: %v", err)
	}
	if len(bobPantry) != 0 {
		t.Fatalf("Bob pantry = %+v, want no shared Alice pantry", bobPantry)
	}

	aliceCalendar := httptest.NewRequest(http.MethodPost, "/api/calendar/meals", strings.NewReader(`{"date":"2026-11-28","recipe_id":`+strconv.Itoa(aliceRecipe.ID)+`,"meal_type":"dinner"}`))
	aliceCalendar.AddCookie(aliceCookie)
	response = httptest.NewRecorder()
	handler.ServeHTTP(response, aliceCalendar)
	if response.Code != http.StatusOK {
		t.Fatalf("Alice calendar assign status = %d: %s", response.Code, response.Body.String())
	}

	bobCalendar := httptest.NewRequest(http.MethodGet, "/api/calendar?start=2026-11-28&days=1", nil)
	bobCalendar.AddCookie(bobCookie)
	response = httptest.NewRecorder()
	handler.ServeHTTP(response, bobCalendar)
	var bobCalendarResponse calendar
	if err := json.Unmarshal(response.Body.Bytes(), &bobCalendarResponse); err != nil {
		t.Fatalf("decode Bob calendar: %v", err)
	}
	if len(bobCalendarResponse.Days) != 1 || len(bobCalendarResponse.Days[0].Meals) != 0 {
		t.Fatalf("Bob calendar = %+v, want no shared Alice meal", bobCalendarResponse)
	}

	bobAssign := httptest.NewRequest(http.MethodPost, "/api/calendar/meals", strings.NewReader(`{"date":"2026-11-28","recipe_id":`+strconv.Itoa(aliceRecipe.ID)+`,"meal_type":"lunch"}`))
	bobAssign.AddCookie(bobCookie)
	response = httptest.NewRecorder()
	handler.ServeHTTP(response, bobAssign)
	if response.Code != http.StatusBadRequest {
		t.Fatalf("Bob assigning Alice recipe status = %d, want %d: %s", response.Code, http.StatusBadRequest, response.Body.String())
	}
}

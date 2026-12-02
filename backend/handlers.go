package main

import (
	"crypto/cipher"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"
)

type API struct {
	store               *SQLiteRepository
	aiCipher            cipher.AEAD
	pageClient          *http.Client
	providerClient      *http.Client
	localProviderURL    string
	localProviderClient *http.Client
	trustLoopbackProxy  bool
}

func NewAPI(store *SQLiteRepository) http.Handler {
	api := &API{
		store:              store,
		aiCipher:           aiKeyCipher(os.Getenv("MEAL_PLANNER_AI_ENCRYPTION_KEY")),
		pageClient:         importHTTPClient(12*time.Second, true),
		providerClient:     importHTTPClient(30*time.Second, false),
		trustLoopbackProxy: os.Getenv("MEAL_PLANNER_TRUST_LOOPBACK_PROXY") == "true",
	}
	if local := localAIProviderURL(os.Getenv("MEAL_PLANNER_LOCAL_AI_BASE_URL")); local != nil {
		api.localProviderURL = local.String()
		api.localProviderClient = localAIProviderClient(local)
	}
	return newAPIHandler(api)
}

func newAPIHandler(api *API) http.Handler {
	mux := http.NewServeMux()
	auth := &authLimiter{}
	scoped := func(pattern string, handler http.HandlerFunc) {
		mux.HandleFunc(pattern, api.withAccountScope(handler))
	}
	scoped("POST /api/guest-session", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("POST /api/accounts", auth.wrap(api.registerAccount))
	mux.HandleFunc("POST /api/accounts/login", auth.wrap(api.loginAccount))
	mux.HandleFunc("POST /api/accounts/logout", api.logoutAccount)
	mux.HandleFunc("GET /api/account", api.getAccountProfile)
	mux.HandleFunc("PUT /api/account", api.updateAccountProfile)
	mux.HandleFunc("GET /api/account/ai-settings", api.handleAISettings)
	mux.HandleFunc("PUT /api/account/ai-settings", api.handleAISettings)
	mux.HandleFunc("DELETE /api/account/ai-settings", api.handleAISettings)
	mux.HandleFunc("POST /api/account/ai-settings/test", api.testAISettings)
	mux.HandleFunc("POST /api/recipes/import", api.importRecipe)
	scoped("GET /api/recipes", api.listRecipes)
	scoped("GET /api/recipes/search", api.searchRecipes)
	scoped("POST /api/recipes", api.createRecipe)
	scoped("PUT /api/recipes/{id}", api.updateRecipe)
	scoped("DELETE /api/recipes/{id}", api.deleteRecipe)
	scoped("GET /api/ingredients", api.listIngredients)
	scoped("POST /api/ingredients", api.createIngredient)
	scoped("DELETE /api/ingredients/{id}", api.deleteIngredient)
	scoped("PUT /api/recipes/{id}/ingredients", api.setRecipeIngredients)
	scoped("GET /api/recipes/{id}/ingredients", api.getRecipeIngredients)
	scoped("GET /api/pantry-items", api.listPantryItems)
	scoped("POST /api/pantry-items", api.addPantryItem)
	scoped("PUT /api/pantry-items", api.savePantryItem)
	scoped("PUT /api/pantry-items/{id}", api.updatePantryItem)
	scoped("DELETE /api/pantry-items/{id}", api.deletePantryItem)
	scoped("GET /api/pantry", api.listPantryItems)
	scoped("POST /api/pantry", api.addPantryItem)
	scoped("PUT /api/pantry/{id}", api.updatePantryItem)
	scoped("DELETE /api/pantry/{id}", api.deletePantryItem)
	scoped("GET /api/grocery-list", api.listGroceryItems)
	scoped("POST /api/grocery-list", api.createGroceryItem)
	scoped("PUT /api/grocery-list/{id}", api.updateGroceryItem)
	scoped("DELETE /api/grocery-list/{id}", api.deleteGroceryItem)
	scoped("POST /api/grocery-list/generate", api.generateGroceryList)
	scoped("GET /api/grocery", api.listGroceryItems)
	scoped("POST /api/grocery", api.createGroceryItem)
	scoped("DELETE /api/grocery/{id}", api.deleteGroceryItem)
	scoped("POST /api/grocery-list/{id}/transfer", api.transferGrocery)
	scoped("POST /api/calendar/meals/reschedule", api.rescheduleCalendarMeal)
	scoped("POST /api/calendar/meals/complete", api.completeMeal)
	scoped("GET /api/calendar", api.getCalendar)
	scoped("POST /api/calendar/meals", api.assignCalendarMeal)
	scoped("DELETE /api/calendar/meals", api.removeCalendarMeal)
	return cors(limitAPIRequestBody(mux))
}

func (api *API) getCalendar(w http.ResponseWriter, r *http.Request) {
	accountID := scopedAccountID(r)
	start := time.Now().Format("2006-01-02")
	if value := r.URL.Query().Get("start"); value != "" {
		if _, err := time.Parse("2006-01-02", value); err != nil {
			writeError(w, http.StatusBadRequest, "start must be a date in YYYY-MM-DD format")
			return
		}
		start = value
	}
	daysCount := 7
	if value := r.URL.Query().Get("days"); value != "" {
		parsed, err := strconv.Atoi(value)
		if err != nil || parsed < 1 || parsed > 31 {
			writeError(w, http.StatusBadRequest, "days must be between 1 and 31")
			return
		}
		daysCount = parsed
	}

	startDate, _ := time.Parse("2006-01-02", start)
	days := make([]Day, 0, daysCount)
	for offset := 0; offset < daysCount; offset++ {
		date := startDate.AddDate(0, 0, offset).Format("2006-01-02")
		day := Day{Date: date, Meals: []Meal{}}
		existingDay, err := api.store.GetDayForAccount(accountID, date)
		if err != nil && !errors.Is(err, ErrDayNotFound) {
			writeError(w, http.StatusInternalServerError, "could not load calendar")
			return
		}
		if err == nil {
			day = existingDay
			day.Meals, err = api.store.ListMealsForAccount(accountID, day.ID)
			if err != nil {
				writeError(w, http.StatusInternalServerError, "could not load calendar")
				return
			}
		}
		days = append(days, day)
	}
	writeJSON(w, http.StatusOK, calendar{Days: days})
}

type calendarMealRequest struct {
	Date     string   `json:"date"`
	RecipeID int      `json:"recipe_id"`
	MealType MealType `json:"meal_type"`
}

func (api *API) assignCalendarMeal(w http.ResponseWriter, r *http.Request) {
	accountID := scopedAccountID(r)
	var request calendarMealRequest
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&request); err != nil {
		writeError(w, http.StatusBadRequest, "invalid meal JSON")
		return
	}
	if _, err := time.Parse("2006-01-02", request.Date); err != nil {
		writeError(w, http.StatusBadRequest, "date must be in YYYY-MM-DD format")
		return
	}
	if request.RecipeID < 1 || !request.MealType.Valid() {
		writeError(w, http.StatusBadRequest, "recipe_id and meal_type are required")
		return
	}
	day, err := api.store.GetOrCreateDayForAccount(accountID, request.Date)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "could not save calendar")
		return
	}
	meal, err := api.store.AssignMealForAccount(accountID, day.ID, request.RecipeID, request.MealType)
	if err != nil {
		if errors.Is(err, ErrRecipeNotFound) {
			writeError(w, http.StatusBadRequest, "recipe not found")
			return
		}
		writeError(w, http.StatusInternalServerError, "could not save calendar")
		return
	}
	meal.PantryNotice = api.store.mealPantryNotice(accountID, meal.RecipeID)
	writeJSON(w, http.StatusOK, meal)
}

func (api *API) removeCalendarMeal(w http.ResponseWriter, r *http.Request) {
	accountID := scopedAccountID(r)
	date := r.URL.Query().Get("date")
	mealType := MealType(r.URL.Query().Get("meal_type"))
	if _, err := time.Parse("2006-01-02", date); err != nil || !mealType.Valid() {
		writeError(w, http.StatusBadRequest, "date and meal_type are required")
		return
	}
	day, err := api.store.GetDayForAccount(accountID, date)
	if errors.Is(err, ErrDayNotFound) {
		writeError(w, http.StatusNotFound, "calendar day not found")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "could not load calendar")
		return
	}
	if err := api.store.RemoveMealForAccount(accountID, day.ID, mealType); err != nil {
		if errors.Is(err, ErrMealNotFound) {
			writeError(w, http.StatusNotFound, "meal not found")
			return
		}
		writeError(w, http.StatusInternalServerError, "could not remove meal")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// updateRecipe retains the recipe edit flow introduced on main while delegating
// validation and persistence to the model and SQLite repository.
func (api *API) updateRecipe(w http.ResponseWriter, r *http.Request) {
	accountID := scopedAccountID(r)
	id, err := strconv.Atoi(r.PathValue("id"))
	if err != nil || id < 1 {
		writeError(w, http.StatusBadRequest, "recipe id must be a positive integer")
		return
	}
	var recipe Recipe
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&recipe); err != nil {
		writeError(w, http.StatusBadRequest, "invalid recipe JSON")
		return
	}
	recipe.ID = id
	if err := recipe.Validate(); err != nil {
		if errors.Is(err, ErrRecipeNameRequired) {
			writeError(w, http.StatusBadRequest, "name is required")
			return
		}
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	updated, err := api.store.UpdateRecipeForAccount(accountID, recipe)
	if err != nil {
		if errors.Is(err, ErrRecipeNameRequired) {
			writeError(w, http.StatusBadRequest, "name is required")
			return
		}
		if errors.Is(err, ErrRecipeNotFound) {
			writeError(w, http.StatusNotFound, "recipe not found")
			return
		}
		writeError(w, http.StatusInternalServerError, "could not save recipe")
		return
	}
	writeJSON(w, http.StatusOK, updated)
}

func recipeFilter(r *http.Request) (RecipeFilter, error) {
	query := r.URL.Query()
	filter := RecipeFilter{
		Difficulty:      RecipeDifficulty(query.Get("difficulty")),
		PantryOnly:      query.Get("pantry_only") == "true",
		RankIngredients: query.Get("rank") == "true",
	}
	for _, value := range query["ingredients"] {
		for _, name := range strings.Split(value, ",") {
			if name = strings.TrimSpace(name); name != "" {
				filter.IngredientNames = append(filter.IngredientNames, name)
			}
		}
	}
	for _, bound := range []struct {
		key  string
		dest **int
	}{
		{"min_prep_time_minutes", &filter.MinPrepTimeMinutes},
		{"max_prep_time_minutes", &filter.MaxPrepTimeMinutes},
	} {
		if query.Has(bound.key) {
			minutes, err := strconv.Atoi(query.Get(bound.key))
			if err != nil {
				return RecipeFilter{}, fmt.Errorf("%s must be an integer", bound.key)
			}
			*bound.dest = &minutes
		}
	}
	return filter, filter.Validate()
}

func (api *API) listRecipes(w http.ResponseWriter, r *http.Request) {
	filter, err := recipeFilter(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	recipes, err := api.store.FilterRecipesForAccount(scopedAccountID(r), filter)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "could not load recipes")
		return
	}
	writeJSON(w, http.StatusOK, recipes)
}

func (api *API) searchRecipes(w http.ResponseWriter, r *http.Request) {
	query := strings.Join(r.URL.Query()["q"], " ")
	filter, err := recipeFilter(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	recipes, err := api.store.SearchRecipesWithFilterForAccount(scopedAccountID(r), query, filter)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "could not search recipes")
		return
	}
	writeJSON(w, http.StatusOK, recipes)
}

func (api *API) createRecipe(w http.ResponseWriter, r *http.Request) {
	accountID := scopedAccountID(r)
	var recipe Recipe
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&recipe); err != nil {
		writeError(w, http.StatusBadRequest, "invalid recipe JSON")
		return
	}
	if err := recipe.Validate(); err != nil {
		if errors.Is(err, ErrRecipeNameRequired) {
			writeError(w, http.StatusBadRequest, "name is required")
			return
		}
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	created, err := api.store.CreateRecipeForAccount(accountID, recipe)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "could not save recipe")
		return
	}
	w.Header().Set("Location", fmt.Sprintf("/api/recipes/%d", created.ID))
	writeJSON(w, http.StatusCreated, created)
}

func (api *API) deleteRecipe(w http.ResponseWriter, r *http.Request) {
	accountID := scopedAccountID(r)
	id, err := strconv.Atoi(r.PathValue("id"))
	if err != nil || id < 1 {
		writeError(w, http.StatusBadRequest, "recipe id must be a positive integer")
		return
	}
	if err := api.store.DeleteRecipeForAccount(accountID, id); err != nil {
		if errors.Is(err, ErrRecipeNotFound) {
			writeError(w, http.StatusNotFound, "recipe not found")
			return
		}
		writeError(w, http.StatusInternalServerError, "could not save recipe book")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(value); err != nil {
		// The response may already be committed; nothing else can be sent here.
		return
	}
}

func writeError(w http.ResponseWriter, status int, message string) {
	writeJSON(w, status, map[string]string{"error": message})
}

func cors(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Access-Control-Allow-Origin", "*")
		w.Header().Set("Access-Control-Allow-Methods", "GET, POST, PUT, DELETE, OPTIONS")
		w.Header().Set("Access-Control-Allow-Headers", "Content-Type")
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		next.ServeHTTP(w, r)
	})
}

package main

import (
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
)

func decodeRequest(r *http.Request, value any) error {
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(value); err != nil {
		return err
	}
	if err := decoder.Decode(new(json.RawMessage)); err != io.EOF {
		return errors.New("unexpected content after JSON value")
	}
	return nil
}

func (api *API) listIngredients(w http.ResponseWriter, r *http.Request) {
	accountID := api.optionalAccountID(r)
	items, err := api.store.ListIngredientsForAccount(accountID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "could not load ingredients")
		return
	}
	writeJSON(w, http.StatusOK, items)
}

func (api *API) createIngredient(w http.ResponseWriter, r *http.Request) {
	accountID := api.optionalAccountID(r)
	var item Ingredient
	if decodeRequest(r, &item) != nil {
		writeError(w, http.StatusBadRequest, "invalid ingredient JSON")
		return
	}
	created, err := api.store.CreateIngredientForAccount(accountID, item)
	if err != nil {
		writeError(w, http.StatusBadRequest, "name is required or ingredient already exists")
		return
	}
	w.Header().Set("Location", "/api/ingredients/"+strconv.Itoa(created.ID))
	writeJSON(w, http.StatusCreated, created)
}

func (api *API) setRecipeIngredients(w http.ResponseWriter, r *http.Request) {
	accountID := api.optionalAccountID(r)
	id, err := strconv.Atoi(r.PathValue("id"))
	if err != nil || id < 1 {
		writeError(w, http.StatusBadRequest, "recipe id must be a positive integer")
		return
	}
	var input struct {
		Ingredients []RecipeIngredient `json:"ingredients"`
	}
	if decodeRequest(r, &input) != nil || input.Ingredients == nil {
		writeError(w, http.StatusBadRequest, "ingredients must be an array")
		return
	}
	for i := range input.Ingredients {
		if input.Ingredients[i].RecipeID == 0 {
			input.Ingredients[i].RecipeID = id
		}
		if input.Ingredients[i].RecipeID != id {
			writeError(w, http.StatusBadRequest, "recipe_id must match the URL")
			return
		}
		if _, err := api.store.GetIngredientForAccount(accountID, input.Ingredients[i].IngredientID); err != nil {
			writeError(w, http.StatusBadRequest, "ingredient not found")
			return
		}
	}
	if err := api.store.SetRecipeIngredientsForAccount(accountID, id, input.Ingredients); err != nil {
		if errors.Is(err, ErrRecipeNotFound) {
			writeError(w, http.StatusNotFound, "recipe not found")
			return
		}
		writeError(w, http.StatusBadRequest, "invalid recipe ingredient associations")
		return
	}
	items, err := api.store.ListRecipeIngredientsForAccount(accountID, id)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "could not load recipe ingredients")
		return
	}
	writeJSON(w, http.StatusOK, map[string][]RecipeIngredient{"ingredients": items})
}

func (api *API) listPantryItems(w http.ResponseWriter, r *http.Request) {
	accountID := api.optionalAccountID(r)
	items, err := api.store.ListPantryItemsForAccount(accountID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "could not load pantry")
		return
	}
	writeJSON(w, http.StatusOK, items)
}

func (api *API) savePantryItem(w http.ResponseWriter, r *http.Request) {
	accountID := api.optionalAccountID(r)
	var item PantryItem
	if decodeRequest(r, &item) != nil {
		writeError(w, http.StatusBadRequest, "invalid pantry item JSON")
		return
	}
	if _, err := api.store.GetIngredientForAccount(accountID, item.IngredientID); err != nil {
		writeError(w, http.StatusNotFound, "ingredient not found")
		return
	}
	if err := api.store.PutPantryItemForAccount(accountID, item); err != nil {
		writeError(w, http.StatusBadRequest, "invalid pantry item")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (api *API) listGroceryItems(w http.ResponseWriter, r *http.Request) {
	accountID := api.optionalAccountID(r)
	items, err := api.store.ListGroceryItemsForAccount(accountID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "could not load grocery list")
		return
	}
	writeJSON(w, http.StatusOK, items)
}

func (api *API) createGroceryItem(w http.ResponseWriter, r *http.Request) {
	accountID := api.optionalAccountID(r)
	var item GroceryItem
	if decodeRequest(r, &item) != nil {
		writeError(w, http.StatusBadRequest, "invalid grocery item JSON")
		return
	}
	if item.IngredientID != nil {
		if _, err := api.store.GetIngredientForAccount(accountID, *item.IngredientID); err != nil {
			writeError(w, http.StatusBadRequest, "ingredient not found")
			return
		}
	}
	created, err := api.store.CreateGroceryItemForAccount(accountID, item)
	if err != nil {
		writeError(w, http.StatusBadRequest, "grocery item needs an ingredient or name and valid values")
		return
	}
	w.Header().Set("Location", "/api/grocery-list/"+strconv.Itoa(created.ID))
	writeJSON(w, http.StatusCreated, created)
}

func (api *API) updateGroceryItem(w http.ResponseWriter, r *http.Request) {
	accountID := api.optionalAccountID(r)
	id, err := strconv.Atoi(r.PathValue("id"))
	if err != nil || id < 1 {
		writeError(w, http.StatusBadRequest, "grocery item id must be a positive integer")
		return
	}
	if _, err := api.store.GetGroceryItemForAccount(accountID, id); errors.Is(err, sql.ErrNoRows) {
		writeError(w, http.StatusNotFound, "grocery item not found")
		return
	} else if err != nil {
		writeError(w, http.StatusInternalServerError, "could not load grocery item")
		return
	}
	var item GroceryItem
	if decodeRequest(r, &item) != nil {
		writeError(w, http.StatusBadRequest, "invalid grocery item JSON")
		return
	}
	item.ID = id
	if item.IngredientID != nil {
		if _, err := api.store.GetIngredientForAccount(accountID, *item.IngredientID); err != nil {
			writeError(w, http.StatusBadRequest, "ingredient not found")
			return
		}
	}
	updated, err := api.store.UpdateGroceryItemForAccount(accountID, item)
	if err != nil {
		writeError(w, http.StatusBadRequest, "grocery item needs an ingredient or name and valid values")
		return
	}
	writeJSON(w, http.StatusOK, updated)
}

func (api *API) deleteGroceryItem(w http.ResponseWriter, r *http.Request) {
	accountID := api.optionalAccountID(r)
	id, err := strconv.Atoi(r.PathValue("id"))
	if err != nil || id < 1 {
		writeError(w, http.StatusBadRequest, "grocery item id must be a positive integer")
		return
	}
	if err := api.store.DeleteGroceryItemForAccount(accountID, id); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			writeError(w, http.StatusNotFound, "grocery item not found")
			return
		}
		writeError(w, http.StatusInternalServerError, "could not delete grocery item")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (api *API) generateGroceryList(w http.ResponseWriter, r *http.Request) {
	accountID := api.optionalAccountID(r)
	var input struct {
		RecipeIDs []int `json:"recipe_ids"`
		AddToList bool  `json:"add_to_list"`
	}
	if decodeRequest(r, &input) != nil {
		writeError(w, http.StatusBadRequest, "invalid grocery generation JSON")
		return
	}
	items, err := api.store.GenerateGroceryRequirementsForAccount(accountID, input.RecipeIDs)
	if errors.Is(err, ErrInvalidGroceryItem) {
		writeError(w, http.StatusBadRequest, "recipe_ids must contain at least one positive recipe id")
		return
	}
	if errors.Is(err, ErrRecipeNotFound) {
		writeError(w, http.StatusNotFound, "recipe not found")
		return
	}
	if errors.Is(err, ErrIncompleteRecipeIngredients) {
		writeError(w, http.StatusUnprocessableEntity, err.Error())
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "could not generate grocery requirements")
		return
	}
	response := struct {
		Requirements []GroceryRequirement `json:"requirements"`
		Added        []GroceryItem        `json:"added"`
	}{Requirements: items, Added: []GroceryItem{}}
	if input.AddToList {
		response.Added, err = api.store.AddMissingRequirementsForAccount(accountID, items)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "could not add requirements to grocery list")
			return
		}
	}
	writeJSON(w, http.StatusOK, response)
}

func (api *API) getRecipeIngredients(w http.ResponseWriter, r *http.Request) {
	accountID := api.optionalAccountID(r)
	id, err := strconv.Atoi(r.PathValue("id"))
	if err != nil || id < 1 {
		writeError(w, http.StatusBadRequest, "invalid recipe id")
		return
	}
	if _, err := api.store.GetRecipeForAccount(accountID, id); err != nil {
		if errors.Is(err, ErrRecipeNotFound) {
			writeError(w, http.StatusNotFound, "recipe not found")
		} else {
			writeError(w, http.StatusInternalServerError, "could not load recipe")
		}
		return
	}
	items, err := api.store.ListRecipeIngredientsForAccount(accountID, id)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "could not load ingredients")
		return
	}
	writeJSON(w, http.StatusOK, map[string][]RecipeIngredient{"ingredients": items})
}

func (api *API) transferGrocery(w http.ResponseWriter, r *http.Request) {
	accountID := api.optionalAccountID(r)
	id, err := strconv.Atoi(r.PathValue("id"))
	if err != nil || id <= 0 {
		writeError(w, http.StatusBadRequest, "invalid grocery id")
		return
	}
	if err := api.store.MovePurchasedGroceryForAccount(accountID, id); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			writeError(w, http.StatusNotFound, "grocery item not found")
		} else {
			writeError(w, http.StatusConflict, "transfer failed; item retained: "+err.Error())
		}
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

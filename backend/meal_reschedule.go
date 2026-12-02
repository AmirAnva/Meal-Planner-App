package main

import (
	"database/sql"
	"errors"
	"net/http"
	"time"
)

type mealSlotVersion struct {
	ID       int `json:"id"`
	RecipeID int `json:"recipe_id"`
}

type rescheduleMealRequest struct {
	SourceDate string           `json:"source_date"`
	SourceType MealType         `json:"source_type"`
	Source     mealSlotVersion  `json:"source"`
	TargetDate string           `json:"target_date"`
	TargetType MealType         `json:"target_type"`
	Replace    *mealSlotVersion `json:"replace,omitempty"`
}

type occupiedMealSlot struct {
	mealSlotVersion
	RecipeName string `json:"recipe_name"`
}

var errMealSlotChanged = errors.New("the meal changed; reopen the calendar and try again")
var errCompletedMealMove = errors.New("completed meals cannot be moved or replaced")

func (r *SQLiteRepository) rescheduleMeal(accountID int64, input rescheduleMealRequest) (*occupiedMealSlot, error) {
	tx, err := r.db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()

	var sourceDayID, sourceRecipeID int
	var sourceDate string
	var sourceType MealType
	var completed bool
	err = tx.QueryRow(`SELECT d.day_id,d.date,m.meal_type,m.recipe_id,m.completed
		FROM meals m JOIN days d ON d.day_id=m.day_id WHERE m.meal_id=? AND d.account_id=?`,
		input.Source.ID, accountID).Scan(&sourceDayID, &sourceDate, &sourceType, &sourceRecipeID, &completed)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return nil, ErrMealNotFound
	case err != nil:
		return nil, err
	case sourceRecipeID != input.Source.RecipeID || sourceDate != input.SourceDate || sourceType != input.SourceType:
		return nil, errMealSlotChanged
	case completed:
		return nil, errCompletedMealMove
	case sourceDate == input.TargetDate && sourceType == input.TargetType:
		return nil, nil
	}

	var target occupiedMealSlot
	err = tx.QueryRow(`SELECT m.meal_id,m.recipe_id,r.name,m.completed
		FROM days d JOIN meals m ON m.day_id=d.day_id JOIN recipes r ON r.recipe_id=m.recipe_id
		WHERE d.account_id=? AND d.date=? AND m.meal_type=?`,
		accountID, input.TargetDate, input.TargetType).Scan(&target.ID, &target.RecipeID, &target.RecipeName, &completed)
	switch {
	case err == nil:
		if completed {
			return nil, errCompletedMealMove
		}
		if input.Replace == nil || *input.Replace != target.mealSlotVersion {
			return &target, nil
		}
		if _, err := tx.Exec(`DELETE FROM meals WHERE meal_id=?`, target.ID); err != nil {
			return nil, err
		}
	case !errors.Is(err, sql.ErrNoRows):
		return nil, err
	case input.Replace != nil:
		return nil, errMealSlotChanged
	}

	targetDayID := sourceDayID
	if sourceDate != input.TargetDate {
		if _, err := tx.Exec(`INSERT INTO days(account_id,date) VALUES(?,?) ON CONFLICT(account_id,date) DO NOTHING`,
			accountID, input.TargetDate); err != nil {
			return nil, err
		}
		if err := tx.QueryRow(`SELECT day_id FROM days WHERE account_id=? AND date=?`, accountID, input.TargetDate).Scan(&targetDayID); err != nil {
			return nil, err
		}
	}
	if _, err := tx.Exec(`UPDATE meals SET day_id=?,meal_type=? WHERE meal_id=?`, targetDayID, input.TargetType, input.Source.ID); err != nil {
		return nil, err
	}
	return nil, tx.Commit()
}

func (api *API) rescheduleCalendarMeal(w http.ResponseWriter, r *http.Request) {
	var input rescheduleMealRequest
	if decodeRequest(r, &input) != nil || input.Source.ID < 1 || input.Source.RecipeID < 1 ||
		!input.SourceType.Valid() || !input.TargetType.Valid() || (input.Replace != nil && (input.Replace.ID < 1 || input.Replace.RecipeID < 1)) {
		writeError(w, http.StatusBadRequest, "source meal, target date and meal type are required")
		return
	}
	if _, err := time.Parse("2006-01-02", input.SourceDate); err != nil {
		writeError(w, http.StatusBadRequest, "source date must be in YYYY-MM-DD format")
		return
	}
	if _, err := time.Parse("2006-01-02", input.TargetDate); err != nil {
		writeError(w, http.StatusBadRequest, "target date must be in YYYY-MM-DD format")
		return
	}
	accountID := scopedAccountID(r)
	target, err := api.store.rescheduleMeal(accountID, input)
	switch {
	case errors.Is(err, ErrMealNotFound):
		writeError(w, http.StatusNotFound, "meal not found")
	case errors.Is(err, errMealSlotChanged), errors.Is(err, errCompletedMealMove):
		writeError(w, http.StatusConflict, err.Error())
	case err != nil:
		writeError(w, http.StatusInternalServerError, "could not move meal")
	case target != nil:
		writeJSON(w, http.StatusConflict, map[string]any{"error": "target meal slot is occupied", "target": target})
	default:
		writeJSON(w, http.StatusOK, map[string]string{"pantry_notice": api.store.mealPantryNotice(accountID, input.Source.RecipeID)})
	}
}

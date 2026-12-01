package main

import (
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
)

var (
	ErrRecipeNameRequired = errors.New("name is required")
	ErrPantryUnitMismatch = errors.New("pantry item already uses a different unit")
)

type RecipeDifficulty string

func (d RecipeDifficulty) Valid() bool {
	return d == "easy" || d == "medium" || d == "hard"
}

type RecipeFilter struct {
	MinPrepTimeMinutes *int
	MaxPrepTimeMinutes *int
	Difficulty         RecipeDifficulty
	PantryOnly         bool
	IngredientNames    []string
	RankIngredients    bool
}

func (f RecipeFilter) empty() bool {
	return f.MinPrepTimeMinutes == nil && f.MaxPrepTimeMinutes == nil &&
		f.Difficulty == "" && !f.PantryOnly && len(f.IngredientNames) == 0
}

func (f RecipeFilter) Validate() error {
	for _, minutes := range []*int{f.MinPrepTimeMinutes, f.MaxPrepTimeMinutes} {
		if minutes != nil && *minutes < 0 {
			return errors.New("preparation time must be non-negative")
		}
	}
	if f.MinPrepTimeMinutes != nil && f.MaxPrepTimeMinutes != nil && *f.MinPrepTimeMinutes > *f.MaxPrepTimeMinutes {
		return errors.New("minimum preparation time must not exceed maximum")
	}
	return validateRecipeDifficulty(f.Difficulty)
}

func validateRecipeDifficulty(d RecipeDifficulty) error {
	if d != "" && !d.Valid() {
		return errors.New("difficulty must be easy, medium, or hard")
	}
	return nil
}

// Recipe is the application model for a saved recipe. Persistence is handled
// by SQLiteRepository, keeping SQL concerns out of the model.
type Recipe struct {
	Matched               int                     `json:"matched_ingredients,omitempty"`
	Total                 int                     `json:"searched_ingredients,omitempty"`
	Description           string                  `json:"description,omitempty"`
	PrepTimeMinutes       *int                    `json:"prep_time_minutes,omitempty"`
	Difficulty            RecipeDifficulty        `json:"difficulty,omitempty"`
	Category              string                  `json:"category,omitempty"`
	Tags                  string                  `json:"tags,omitempty"`
	Dietary               string                  `json:"dietary,omitempty"`
	ID                    int                     `json:"id"`
	Name                  string                  `json:"name"`
	Ingredients           []string                `json:"ingredients"`
	Instructions          []string                `json:"instructions"`
	StructuredIngredients []RecipeIngredientInput `json:"structured_ingredients,omitempty"`
}

// Ingredient is a reusable ingredient identity shared across recipes, pantry,
// and grocery items.
type Ingredient struct {
	ID   int    `json:"id"`
	Name string `json:"name"`
}
type RecipeIngredient struct {
	RecipeID     int        `json:"recipe_id"`
	IngredientID int        `json:"ingredient_id"`
	Ingredient   Ingredient `json:"ingredient,omitempty"`
	Quantity     *float64   `json:"quantity"`
	Unit         *string    `json:"unit"`
}

func (v RecipeIngredient) Validate() error {
	if v.RecipeID <= 0 {
		return errors.New("recipe id must be positive")
	}
	if v.IngredientID <= 0 {
		return errors.New("ingredient id must be positive")
	}
	if v.Quantity != nil && (math.IsNaN(*v.Quantity) || math.IsInf(*v.Quantity, 0) || *v.Quantity < 0) {
		return errors.New("recipe ingredient quantity must be a finite non-negative number")
	}
	if v.Unit != nil && strings.TrimSpace(*v.Unit) == "" {
		return errors.New("recipe ingredient unit must not be empty")
	}
	return nil
}

type GroceryItem struct {
	ID           int      `json:"id"`
	IngredientID *int     `json:"ingredient_id"`
	Name         *string  `json:"name"`
	Quantity     *float64 `json:"quantity"`
	Unit         *string  `json:"unit"`
	Purchased    bool     `json:"purchased"`
}
type PantryItem struct {
	IngredientID int        `json:"ingredient_id"`
	Ingredient   Ingredient `json:"ingredient,omitempty"`
	Quantity     float64    `json:"quantity"`
	Unit         *string    `json:"unit"`
}

type PantryQuantity struct {
	Quantity float64 `json:"quantity"`
	Unit     string  `json:"unit"`
}

type RecipeIngredientInput struct {
	Name     string  `json:"name"`
	Quantity float64 `json:"quantity"`
	Unit     string  `json:"unit"`
}

func (quantity PantryQuantity) Validate() error {
	if quantity.Quantity <= 0 || math.IsNaN(quantity.Quantity) || math.IsInf(quantity.Quantity, 0) {
		return errors.New("pantry quantity must be positive and finite")
	}
	switch quantity.Unit {
	case "g", "kg", "oz", "lb", "ml", "l", "tsp", "tbsp", "cup", "fl oz", "piece",
		"clove", "can", "bunch", "pinch", "dash", "package", "head", "slice", "stalk", "sprig", "handful":
		return nil
	default:
		return errors.New("unsupported pantry unit")
	}
}

func (r *Recipe) prepareStructuredIngredients() {
	if r.StructuredIngredients == nil {
		return
	}
	r.Ingredients = make([]string, 0, len(r.StructuredIngredients))
	for _, ingredient := range r.StructuredIngredients {
		r.Ingredients = append(r.Ingredients, strconv.FormatFloat(ingredient.Quantity, 'f', -1, 64)+" "+strings.TrimSpace(ingredient.Unit)+" "+strings.TrimSpace(ingredient.Name))
	}
}

func (r Recipe) Validate() error {
	if r.PrepTimeMinutes != nil && *r.PrepTimeMinutes < 0 {
		return errors.New("preparation time must be non-negative")
	}
	if err := validateRecipeDifficulty(r.Difficulty); err != nil {
		return err
	}
	if len(r.Category) > 100 || len(r.Tags) > 500 || len(r.Dietary) > 500 {
		return errors.New("recipe labels are too long")
	}
	if strings.TrimSpace(r.Name) == "" {
		return ErrRecipeNameRequired
	}
	if r.StructuredIngredients != nil {
		if len(r.StructuredIngredients) == 0 {
			return fmt.Errorf("at least one ingredient is required")
		}
		seen := map[string]bool{}
		for _, ingredient := range r.StructuredIngredients {
			name := strings.ToLower(strings.TrimSpace(ingredient.Name))
			if name == "" || len(ingredient.Name) > 120 || strings.TrimSpace(ingredient.Unit) == "" || len(ingredient.Unit) > 30 || ingredient.Quantity <= 0 || math.IsNaN(ingredient.Quantity) || math.IsInf(ingredient.Quantity, 0) || seen[name] {
				return fmt.Errorf("invalid or duplicate ingredient")
			}
			seen[name] = true
		}
		validInstruction := false
		for _, instruction := range r.Instructions {
			if strings.TrimSpace(instruction) != "" {
				validInstruction = true
				break
			}
		}
		if !validInstruction {
			return fmt.Errorf("instructions are required")
		}
	}
	return nil
}

// Day groups meal assignments for one calendar date.
type Day struct {
	ID    int    `json:"id"`
	Date  string `json:"date"`
	Meals []Meal `json:"meals,omitempty"`
}

func (d Day) Validate() error {
	if strings.TrimSpace(d.Date) == "" {
		return errors.New("day date is required")
	}
	return nil
}

// MealType is one of the supported daily meal slots.
type MealType string

const (
	Breakfast MealType = "breakfast"
	Lunch     MealType = "lunch"
	Dinner    MealType = "dinner"
)

func (t MealType) Valid() bool { return t == Breakfast || t == Lunch || t == Dinner }

// Meal assigns one recipe to one meal slot on a day.
type Meal struct {
	Completed    bool     `json:"completed"`
	PantryNotice string   `json:"pantry_notice,omitempty"`
	ID           int      `json:"id"`
	DayID        int      `json:"day_id"`
	RecipeID     int      `json:"recipe_id"`
	MealType     MealType `json:"meal_type"`
	Recipe       Recipe   `json:"recipe"`
}

func (m Meal) Validate() error {
	if !m.MealType.Valid() {
		return errors.New("meal type must be breakfast, lunch, or dinner")
	}
	return nil
}

// calendar is the API response containing meal assignments for each day.
type calendar struct {
	Days []Day `json:"days"`
}

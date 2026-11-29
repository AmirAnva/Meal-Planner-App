package main

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	_ "modernc.org/sqlite"
)

var (
	ErrRecipeNotFound = errors.New("recipe not found")
	ErrDayNotFound    = errors.New("day not found")
	ErrMealNotFound   = errors.New("meal not found")
)

// SQLiteRepository owns the database connection and all SQL persistence.
type SQLiteRepository struct{ db *sql.DB }

func OpenSQLiteRepository(path string) (*SQLiteRepository, error) {
	if path == "" {
		return nil, errors.New("database path is required")
	}
	if path != ":memory:" {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			return nil, err
		}
	}
	db, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	if _, err = db.Exec(`PRAGMA foreign_keys = ON`); err == nil {
		err = createSchema(db)
	}
	if err == nil {
		var enabled int
		err = db.QueryRow(`PRAGMA foreign_keys`).Scan(&enabled)
		if err == nil && enabled != 1 {
			err = errors.New("SQLite foreign keys are disabled")
		}
	}
	if err != nil {
		db.Close()
		return nil, err
	}
	return &SQLiteRepository{db: db}, nil
}

func createSchema(db *sql.DB) error {
	_, err := db.Exec(`
CREATE TABLE IF NOT EXISTS recipes (
  recipe_id INTEGER PRIMARY KEY AUTOINCREMENT,
  name TEXT NOT NULL,
  ingredients TEXT NOT NULL DEFAULT '[]',
  instructions TEXT NOT NULL DEFAULT '[]'
);
CREATE TABLE IF NOT EXISTS days (
  day_id INTEGER PRIMARY KEY AUTOINCREMENT,
  date TEXT NOT NULL UNIQUE
);
CREATE TABLE IF NOT EXISTS meals (
  meal_id INTEGER PRIMARY KEY AUTOINCREMENT,
  day_id INTEGER NOT NULL REFERENCES days(day_id) ON DELETE CASCADE,
  recipe_id INTEGER NOT NULL REFERENCES recipes(recipe_id) ON DELETE CASCADE,
  meal_type TEXT NOT NULL CHECK (meal_type IN ('breakfast', 'lunch', 'dinner')),
  UNIQUE(day_id, meal_type)
);
CREATE TABLE IF NOT EXISTS ingredients (
 ingredient_id INTEGER PRIMARY KEY,
 name TEXT NOT NULL UNIQUE COLLATE NOCASE
);
CREATE TABLE IF NOT EXISTS recipe_ingredients (
 recipe_id INTEGER NOT NULL REFERENCES recipes(recipe_id) ON DELETE CASCADE,
 ingredient_id INTEGER NOT NULL REFERENCES ingredients(ingredient_id),
 quantity REAL,
 unit TEXT,
 PRIMARY KEY (recipe_id, ingredient_id)
);
CREATE TABLE IF NOT EXISTS grocery_items (
 grocery_item_id INTEGER PRIMARY KEY,
 ingredient_id INTEGER REFERENCES ingredients(ingredient_id),
 name TEXT,
 quantity REAL,
 unit TEXT,
 purchased INTEGER NOT NULL DEFAULT 0
);
CREATE TABLE IF NOT EXISTS pantry_items (
 ingredient_id INTEGER PRIMARY KEY REFERENCES ingredients(ingredient_id),
 quantity REAL NOT NULL DEFAULT 0,
 unit TEXT
);
CREATE TABLE IF NOT EXISTS schema_migrations (version INTEGER PRIMARY KEY);`)
	if err != nil {
		return err
	}
	if err := migrateLegacyPantryTable(db); err != nil {
		return err
	}
	if err := migratePantryQuantityColumns(db); err != nil {
		return err
	}
	for _, column := range []string{"category", "tags", "dietary"} {
		var found int
		if err := db.QueryRow(`SELECT COUNT(*) FROM pragma_table_info('recipes') WHERE name=?`, column).Scan(&found); err != nil {
			return err
		}
		if found == 0 {
			if _, err := db.Exec(`ALTER TABLE recipes ADD COLUMN ` + column + ` TEXT NOT NULL DEFAULT ''`); err != nil {
				return err
			}
		}
	}
	var migrated int
	if err := db.QueryRow(`SELECT COUNT(*) FROM schema_migrations WHERE version=1`).Scan(&migrated); err != nil {
		return err
	}
	if migrated == 0 {
		// Legacy recipe JSON is imported once. After this migration,
		// recipe_ingredients is authoritative and recipes.ingredients is maintained
		// as a compatibility view.
		rows, err := db.Query(`SELECT recipe_id, ingredients FROM recipes`)
		if err != nil {
			return err
		}
		type legacyRecipe struct {
			id    int
			names []string
		}
		var legacy []legacyRecipe
		for rows.Next() {
			var item legacyRecipe
			var raw string
			if err := rows.Scan(&item.id, &raw); err != nil {
				rows.Close()
				return err
			}
			if err := json.Unmarshal([]byte(raw), &item.names); err != nil {
				rows.Close()
				return fmt.Errorf("decode legacy recipe ingredients: %w", err)
			}
			legacy = append(legacy, item)
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return err
		}
		if err := rows.Close(); err != nil {
			return err
		}
		tx, err := db.Begin()
		if err != nil {
			return err
		}
		defer tx.Rollback()
		for _, recipe := range legacy {
			if err := importRecipeIngredientsTx(tx, recipe.id, recipe.names); err != nil {
				return err
			}
		}
		if _, err := tx.Exec(`INSERT INTO schema_migrations(version) VALUES(1)`); err != nil {
			return err
		}
		if err := tx.Commit(); err != nil {
			return err
		}
	}
	if err := migrateLegacyRecipeIngredientQuantities(db); err != nil {
		return err
	}
	return migrateRecipeMetadata(db)
}

func migrateRecipeMetadata(db *sql.DB) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	result, err := tx.Exec(`INSERT OR IGNORE INTO schema_migrations(version) VALUES(3)`)
	if err != nil {
		return err
	}
	added, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if added != 0 {
		_, err = tx.Exec(`
ALTER TABLE recipes ADD COLUMN description TEXT NOT NULL DEFAULT '';
ALTER TABLE recipes ADD COLUMN prep_time_minutes INTEGER CHECK (
  prep_time_minutes IS NULL OR (typeof(prep_time_minutes) = 'integer' AND prep_time_minutes >= 0)
);
ALTER TABLE recipes ADD COLUMN difficulty TEXT NOT NULL DEFAULT '' CHECK (
  difficulty IN ('', 'easy', 'medium', 'hard')
);`)
		if err != nil {
			return err
		}
	}
	return tx.Commit()
}

func migrateLegacyRecipeIngredientQuantities(db *sql.DB) error {
	var migrated int
	if err := db.QueryRow(`SELECT COUNT(*) FROM schema_migrations WHERE version=2`).Scan(&migrated); err != nil {
		return err
	}
	if migrated != 0 {
		return nil
	}

	rows, err := db.Query(`SELECT recipe_id, ingredients FROM recipes`)
	if err != nil {
		return err
	}
	type legacyRecipe struct {
		id    int
		names []string
	}
	var recipes []legacyRecipe
	for rows.Next() {
		var recipe legacyRecipe
		var raw string
		if err := rows.Scan(&recipe.id, &raw); err != nil {
			rows.Close()
			return err
		}
		if err := json.Unmarshal([]byte(raw), &recipe.names); err != nil {
			rows.Close()
			return fmt.Errorf("decode legacy recipe ingredients: %w", err)
		}
		recipes = append(recipes, recipe)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	if err := rows.Close(); err != nil {
		return err
	}

	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, recipe := range recipes {
		legacyNames := make(map[string]bool, len(recipe.names))
		for _, name := range recipe.names {
			legacyNames[strings.ToLower(strings.TrimSpace(name))] = true
		}

		associations, err := tx.Query(`SELECT i.name, ri.quantity, ri.unit
FROM recipe_ingredients ri JOIN ingredients i USING(ingredient_id)
WHERE ri.recipe_id=?`, recipe.id)
		if err != nil {
			return err
		}
		hasAssociations := false
		onlyLegacyNames := true
		hasStructuredQuantity := false
		for associations.Next() {
			var name string
			var quantity sql.NullFloat64
			var unit sql.NullString
			if err := associations.Scan(&name, &quantity, &unit); err != nil {
				associations.Close()
				return err
			}
			hasAssociations = true
			if quantity.Valid || unit.Valid {
				hasStructuredQuantity = true
			}
			if !legacyNames[strings.ToLower(strings.TrimSpace(name))] {
				onlyLegacyNames = false
			}
		}
		if err := associations.Err(); err != nil {
			associations.Close()
			return err
		}
		if err := associations.Close(); err != nil {
			return err
		}

		if hasAssociations && onlyLegacyNames && !hasStructuredQuantity {
			if err := syncRecipeIngredientsTx(tx, recipe.id, recipe.names); err != nil {
				return err
			}
		}
	}
	if _, err := tx.Exec(`INSERT INTO schema_migrations(version) VALUES(2)`); err != nil {
		return err
	}
	return tx.Commit()
}

func migrateLegacyPantryTable(db *sql.DB) error {
	rows, err := db.Query(`PRAGMA table_info(pantry_items)`)
	if err != nil {
		return err
	}
	columns := make(map[string]bool)
	for rows.Next() {
		var cid, notNull, primaryKey int
		var name, columnType string
		var defaultValue sql.NullString
		if err := rows.Scan(&cid, &name, &columnType, &notNull, &defaultValue, &primaryKey); err != nil {
			rows.Close()
			return err
		}
		columns[name] = true
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	if err := rows.Close(); err != nil {
		return err
	}
	if columns["ingredient_id"] {
		return nil
	}
	if !columns["ingredient"] {
		return errors.New("legacy pantry table has no ingredient column")
	}

	legacyQuery := `SELECT ingredient, 0, NULL FROM pantry_items`
	if columns["quantity"] && columns["unit"] {
		legacyQuery = `SELECT ingredient, quantity, unit FROM pantry_items`
	} else if columns["quantity"] {
		legacyQuery = `SELECT ingredient, quantity, NULL FROM pantry_items`
	}
	legacyRows, err := db.Query(legacyQuery)
	if err != nil {
		return err
	}
	type pantryStock struct {
		name     string
		quantity float64
		unit     sql.NullString
	}
	var stock []pantryStock
	for legacyRows.Next() {
		var item pantryStock
		if err := legacyRows.Scan(&item.name, &item.quantity, &item.unit); err != nil {
			legacyRows.Close()
			return err
		}
		stock = append(stock, item)
	}
	if err := legacyRows.Err(); err != nil {
		legacyRows.Close()
		return err
	}
	if err := legacyRows.Close(); err != nil {
		return err
	}

	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`ALTER TABLE pantry_items RENAME TO pantry_items_legacy`); err != nil {
		return err
	}
	if _, err := tx.Exec(`CREATE TABLE pantry_items (
  ingredient_id INTEGER PRIMARY KEY REFERENCES ingredients(ingredient_id),
  quantity REAL NOT NULL DEFAULT 0,
  unit TEXT
)`); err != nil {
		return err
	}
	for _, item := range stock {
		name := strings.TrimSpace(item.name)
		if name == "" {
			continue
		}
		if _, err := tx.Exec(`INSERT INTO ingredients(name) VALUES (?) ON CONFLICT(name) DO NOTHING`, name); err != nil {
			return err
		}
		if _, err := tx.Exec(`INSERT INTO pantry_items(ingredient_id,quantity,unit)
 SELECT ingredient_id,?,? FROM ingredients WHERE name=?`, item.quantity, item.unit, name); err != nil {
			return err
		}
	}
	if _, err := tx.Exec(`DROP TABLE pantry_items_legacy`); err != nil {
		return err
	}
	return tx.Commit()
}

func migratePantryQuantityColumns(db *sql.DB) error {
	rows, err := db.Query(`PRAGMA table_info(pantry_items)`)
	if err != nil {
		return err
	}
	columns := make(map[string]bool)
	for rows.Next() {
		var cid, notNull, primaryKey int
		var name, columnType string
		var defaultValue sql.NullString
		if err := rows.Scan(&cid, &name, &columnType, &notNull, &defaultValue, &primaryKey); err != nil {
			rows.Close()
			return err
		}
		columns[name] = true
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	if err := rows.Close(); err != nil {
		return err
	}
	if !columns["ingredient_id"] {
		return errors.New("pantry table migration did not produce ingredient_id")
	}
	if !columns["quantity"] {
		if _, err := db.Exec(`ALTER TABLE pantry_items ADD COLUMN quantity REAL NOT NULL DEFAULT 0`); err != nil {
			return err
		}
	}
	if !columns["unit"] {
		if _, err := db.Exec(`ALTER TABLE pantry_items ADD COLUMN unit TEXT`); err != nil {
			return err
		}
	}
	return nil
}

func (r *SQLiteRepository) Close() error { return r.db.Close() }

func (r *SQLiteRepository) CreateRecipe(recipe Recipe) (Recipe, error) {
	if err := recipe.Validate(); err != nil {
		return Recipe{}, err
	}
	recipe.prepareStructuredIngredients()
	if recipe.Ingredients == nil {
		recipe.Ingredients = []string{}
	}
	if recipe.Instructions == nil {
		recipe.Instructions = []string{}
	}
	ingredients, err := json.Marshal(recipe.Ingredients)
	if err != nil {
		return Recipe{}, err
	}
	instructions, err := json.Marshal(recipe.Instructions)
	if err != nil {
		return Recipe{}, err
	}
	tx, err := r.db.Begin()
	if err != nil {
		return Recipe{}, err
	}
	defer tx.Rollback()
	result, err := tx.Exec(`INSERT INTO recipes(name, ingredients, instructions, category, tags, dietary, description, prep_time_minutes, difficulty) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`, strings.TrimSpace(recipe.Name), string(ingredients), string(instructions), recipe.Category, recipe.Tags, recipe.Dietary, recipe.Description, recipe.PrepTimeMinutes, recipe.Difficulty)
	if err != nil {
		return Recipe{}, err
	}
	id, err := result.LastInsertId()
	if err != nil {
		return Recipe{}, err
	}
	recipe.ID = int(id)
	if err = syncRecipeInputTx(tx, recipe); err != nil {
		return Recipe{}, err
	}
	return recipe, tx.Commit()
}

const recipeSelect = `SELECT recipe_id, name, ingredients, instructions, category, tags, dietary,
description, prep_time_minutes, difficulty FROM recipes`

func (r *SQLiteRepository) ListRecipes() ([]Recipe, error) {
	return r.FilterRecipes(RecipeFilter{})
}

func (r *SQLiteRepository) FilterRecipes(filter RecipeFilter) ([]Recipe, error) {
	return r.queryRecipes(nil, filter)
}

func (r *SQLiteRepository) GetRecipe(id int) (Recipe, error) {
	recipe, err := scanRecipe(r.db.QueryRow(recipeSelect+` WHERE recipe_id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return Recipe{}, ErrRecipeNotFound
	}
	return recipe, err
}

func (r *SQLiteRepository) UpdateRecipe(recipe Recipe) (Recipe, error) {
	if err := recipe.Validate(); err != nil {
		return Recipe{}, err
	}
	recipe.prepareStructuredIngredients()
	if recipe.Ingredients == nil {
		recipe.Ingredients = []string{}
	}
	if recipe.Instructions == nil {
		recipe.Instructions = []string{}
	}
	ingredients, err := json.Marshal(recipe.Ingredients)
	if err != nil {
		return Recipe{}, err
	}
	instructions, err := json.Marshal(recipe.Instructions)
	if err != nil {
		return Recipe{}, err
	}
	tx, err := r.db.Begin()
	if err != nil {
		return Recipe{}, err
	}
	defer tx.Rollback()
	result, err := tx.Exec(`UPDATE recipes SET name=?, ingredients=?, instructions=?, category=?, tags=?, dietary=?, description=?, prep_time_minutes=?, difficulty=? WHERE recipe_id=?`, strings.TrimSpace(recipe.Name), string(ingredients), string(instructions), recipe.Category, recipe.Tags, recipe.Dietary, recipe.Description, recipe.PrepTimeMinutes, recipe.Difficulty, recipe.ID)
	if err != nil {
		return Recipe{}, err
	}
	count, err := result.RowsAffected()
	if err != nil {
		return Recipe{}, err
	}
	if count == 0 {
		return Recipe{}, ErrRecipeNotFound
	}
	if err := syncRecipeInputTx(tx, recipe); err != nil {
		return Recipe{}, err
	}
	recipe.Name = strings.TrimSpace(recipe.Name)
	return recipe, tx.Commit()
}

func (r *SQLiteRepository) DeleteRecipe(id int) error {
	result, err := r.db.Exec(`DELETE FROM recipes WHERE recipe_id=?`, id)
	if err != nil {
		return err
	}
	count, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if count == 0 {
		return ErrRecipeNotFound
	}
	return nil
}

// SearchRecipes matches a case-insensitive keyword across the name,
// ingredients, and instructions fields.
func (r *SQLiteRepository) SearchRecipes(query string) ([]Recipe, error) {
	return r.SearchRecipesWithFilter(query, RecipeFilter{})
}

func (r *SQLiteRepository) SearchRecipesWithFilter(query string, filter RecipeFilter) ([]Recipe, error) {
	keywords := strings.Fields(strings.ToLower(query))
	if len(keywords) == 0 && filter == (RecipeFilter{}) {
		return []Recipe{}, nil
	}
	return r.queryRecipes(keywords, filter)
}

func (r *SQLiteRepository) queryRecipes(keywords []string, filter RecipeFilter) ([]Recipe, error) {
	if err := filter.Validate(); err != nil {
		return nil, err
	}
	var conditions []string
	var args []any
	if len(keywords) > 0 {
		matches := make([]string, len(keywords))
		for i, keyword := range keywords {
			matches[i] = `lower(name || ' ' || ingredients || ' ' || instructions) LIKE ?`
			args = append(args, "%"+keyword+"%")
		}
		conditions = append(conditions, "("+strings.Join(matches, " OR ")+")")
	}
	if filter.MinPrepTimeMinutes != nil {
		conditions = append(conditions, "prep_time_minutes >= ?")
		args = append(args, *filter.MinPrepTimeMinutes)
	}
	if filter.MaxPrepTimeMinutes != nil {
		conditions = append(conditions, "prep_time_minutes <= ?")
		args = append(args, *filter.MaxPrepTimeMinutes)
	}
	if filter.Difficulty != "" {
		conditions = append(conditions, "difficulty = ?")
		args = append(args, filter.Difficulty)
	}
	query := recipeSelect
	if len(conditions) > 0 {
		query += " WHERE " + strings.Join(conditions, " AND ")
	}
	rows, err := r.db.Query(query+" ORDER BY recipe_id", args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := []Recipe{}
	for rows.Next() {
		recipe, err := scanRecipe(rows)
		if err != nil {
			return nil, err
		}
		result = append(result, recipe)
	}
	return result, rows.Err()
}

func (r *SQLiteRepository) GetOrCreateDay(date string) (Day, error) {
	if err := (Day{Date: date}).Validate(); err != nil {
		return Day{}, err
	}
	_, err := r.db.Exec(`INSERT INTO days(date) VALUES (?) ON CONFLICT(date) DO NOTHING`, date)
	if err != nil {
		return Day{}, err
	}
	var day Day
	err = r.db.QueryRow(`SELECT day_id, date FROM days WHERE date=?`, date).Scan(&day.ID, &day.Date)
	return day, err
}

func (r *SQLiteRepository) GetDay(date string) (Day, error) {
	var day Day
	err := r.db.QueryRow(`SELECT day_id, date FROM days WHERE date=?`, date).Scan(&day.ID, &day.Date)
	if errors.Is(err, sql.ErrNoRows) {
		return Day{}, ErrDayNotFound
	}
	return day, err
}

func (r *SQLiteRepository) AssignMeal(dayID, recipeID int, mealType MealType) (Meal, error) {
	meal := Meal{DayID: dayID, RecipeID: recipeID, MealType: mealType}
	if err := meal.Validate(); err != nil {
		return Meal{}, err
	}
	if _, err := r.GetRecipe(recipeID); err != nil {
		return Meal{}, err
	}
	_, err := r.db.Exec(`INSERT INTO meals(day_id, recipe_id, meal_type) VALUES (?, ?, ?) ON CONFLICT(day_id, meal_type) DO UPDATE SET recipe_id=excluded.recipe_id`, dayID, recipeID, string(mealType))
	if err != nil {
		return Meal{}, err
	}
	return r.GetMeal(dayID, mealType)
}

func (r *SQLiteRepository) GetMeal(dayID int, mealType MealType) (Meal, error) {
	var meal Meal
	err := r.db.QueryRow(`SELECT meal_id, day_id, recipe_id, meal_type FROM meals WHERE day_id=? AND meal_type=?`, dayID, string(mealType)).Scan(&meal.ID, &meal.DayID, &meal.RecipeID, &meal.MealType)
	if errors.Is(err, sql.ErrNoRows) {
		return Meal{}, ErrMealNotFound
	}
	if err != nil {
		return Meal{}, err
	}
	meal.Recipe, err = r.GetRecipe(meal.RecipeID)
	return meal, err
}

func (r *SQLiteRepository) ListMeals(dayID int) ([]Meal, error) {
	rows, err := r.db.Query(`SELECT meal_id, day_id, recipe_id, meal_type FROM meals WHERE day_id=? ORDER BY CASE meal_type WHEN 'breakfast' THEN 1 WHEN 'lunch' THEN 2 ELSE 3 END`, dayID)
	if err != nil {
		return nil, err
	}
	result := []Meal{}
	for rows.Next() {
		var meal Meal
		if err := rows.Scan(&meal.ID, &meal.DayID, &meal.RecipeID, &meal.MealType); err != nil {
			rows.Close()
			return nil, err
		}
		result = append(result, meal)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	for i := range result {
		result[i].Recipe, err = r.GetRecipe(result[i].RecipeID)
		if err != nil {
			return nil, err
		}
	}
	return result, nil
}

func (r *SQLiteRepository) RemoveMeal(dayID int, mealType MealType) error {
	result, err := r.db.Exec(`DELETE FROM meals WHERE day_id=? AND meal_type=?`, dayID, string(mealType))
	if err != nil {
		return err
	}
	count, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if count == 0 {
		return ErrMealNotFound
	}
	return nil
}

type scanner interface{ Scan(...any) error }

func scanRecipe(row scanner) (Recipe, error) {
	var recipe Recipe
	var ingredients, instructions string
	if err := row.Scan(&recipe.ID, &recipe.Name, &ingredients, &instructions, &recipe.Category, &recipe.Tags, &recipe.Dietary, &recipe.Description, &recipe.PrepTimeMinutes, &recipe.Difficulty); err != nil {
		return Recipe{}, err
	}
	if err := json.Unmarshal([]byte(ingredients), &recipe.Ingredients); err != nil {
		return Recipe{}, fmt.Errorf("decode ingredients: %w", err)
	}
	if err := json.Unmarshal([]byte(instructions), &recipe.Instructions); err != nil {
		return Recipe{}, fmt.Errorf("decode instructions: %w", err)
	}
	return recipe, nil
}

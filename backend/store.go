package main

import (
	"database/sql"
	"database/sql/driver"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode"

	"modernc.org/sqlite"
)

func normalizeIngredientSearchName(name string) string {
	// Use the smallest rune in each Unicode case-folding cycle as its key.
	return strings.Map(func(r rune) rune {
		key := r
		for folded := unicode.SimpleFold(r); folded != r; folded = unicode.SimpleFold(folded) {
			if folded < key {
				key = folded
			}
		}
		return key
	}, strings.TrimSpace(name))
}

func init() {
	sqlite.MustRegisterDeterministicScalarFunction("normalize_ingredient_search_name", 1,
		func(_ *sqlite.FunctionContext, args []driver.Value) (driver.Value, error) {
			return normalizeIngredientSearchName(args[0].(string)), nil
		})
}

var (
	ErrRecipeNotFound  = errors.New("recipe not found")
	ErrDayNotFound     = errors.New("day not found")
	ErrMealNotFound    = errors.New("meal not found")
	ErrAccountNotFound = errors.New("account not found")
	ErrAccountExists   = errors.New("account already exists")
	ErrSessionNotFound = errors.New("session not found")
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
  account_id INTEGER NOT NULL DEFAULT 0,
  name TEXT NOT NULL,
  ingredients TEXT NOT NULL DEFAULT '[]',
  instructions TEXT NOT NULL DEFAULT '[]',
  category TEXT NOT NULL DEFAULT '',
  tags TEXT NOT NULL DEFAULT '',
  dietary TEXT NOT NULL DEFAULT ''
);
CREATE TABLE IF NOT EXISTS days (
  day_id INTEGER PRIMARY KEY AUTOINCREMENT,
  account_id INTEGER NOT NULL DEFAULT 0,
  date TEXT NOT NULL,
  UNIQUE(account_id, date)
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
 account_id INTEGER NOT NULL DEFAULT 0,
 name TEXT NOT NULL,
 UNIQUE(account_id, name COLLATE NOCASE)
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
 account_id INTEGER NOT NULL DEFAULT 0,
 ingredient_id INTEGER REFERENCES ingredients(ingredient_id),
 name TEXT,
 quantity REAL,
 unit TEXT,
 purchased INTEGER NOT NULL DEFAULT 0
);
CREATE TABLE IF NOT EXISTS pantry_items (
 account_id INTEGER NOT NULL DEFAULT 0,
 ingredient_id INTEGER NOT NULL REFERENCES ingredients(ingredient_id),
 quantity REAL NOT NULL DEFAULT 0,
 unit TEXT,
 PRIMARY KEY(account_id, ingredient_id)
);
CREATE TABLE IF NOT EXISTS accounts (
  account_id INTEGER PRIMARY KEY AUTOINCREMENT,
  name TEXT NOT NULL UNIQUE COLLATE NOCASE,
  password_hash TEXT NOT NULL,
  dietary_preferences TEXT NOT NULL DEFAULT '[]',
  dietary_restrictions TEXT NOT NULL DEFAULT '[]',
  typical_servings INTEGER NOT NULL CHECK (typical_servings BETWEEN 1 AND 20)
);
CREATE TABLE IF NOT EXISTS account_ai_settings (
  account_id INTEGER PRIMARY KEY REFERENCES accounts(account_id) ON DELETE CASCADE,
  base_url TEXT NOT NULL,
  model TEXT NOT NULL,
  encrypted_key BLOB
);
CREATE TABLE IF NOT EXISTS guest_sessions (
  guest_id INTEGER PRIMARY KEY,
  token_hash TEXT NOT NULL UNIQUE,
  expires_at INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS account_sessions (
  token_hash TEXT PRIMARY KEY,
  account_id INTEGER NOT NULL REFERENCES accounts(account_id) ON DELETE CASCADE,
  expires_at INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS schema_migrations (version INTEGER PRIMARY KEY);`)
	if err != nil {
		return err
	}
	for _, table := range []string{"recipes", "days", "ingredients", "grocery_items", "pantry_items"} {
		rows, err := db.Query(`PRAGMA table_info(` + table + `)`)
		if err != nil {
			return err
		}
		found := false
		for rows.Next() {
			var cid int
			var name, typ string
			var notNull, pk int
			var defaultValue any
			if err := rows.Scan(&cid, &name, &typ, &notNull, &defaultValue, &pk); err != nil {
				rows.Close()
				return err
			}
			if name == "account_id" {
				found = true
			}
		}
		rows.Close()
		if !found {
			if _, err := db.Exec(`ALTER TABLE ` + table + ` ADD COLUMN account_id INTEGER NOT NULL DEFAULT 0`); err != nil {
				return err
			}
		}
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
	if err := migrateLegacyPantryTable(db); err != nil {
		return err
	}
	if err := migratePantryQuantityColumns(db); err != nil {
		return err
	}
	if err := migrateAccountScopedConstraints(db); err != nil {
		return err
	}
	if err := migrateLegacyRecipeIngredients(db); err != nil {
		return err
	}
	if err := migrateRecipeMetadata(db); err != nil {
		return err
	}
	return migrateMealCompletion(db)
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

func migrateLegacyRecipeIngredients(db *sql.DB) error {
	var migrated int
	if err := db.QueryRow(`SELECT COUNT(*) FROM schema_migrations WHERE version=1`).Scan(&migrated); err != nil {
		return err
	}
	if migrated != 0 {
		return nil
	}
	// Legacy recipe JSON is imported once. After this migration, recipe_ingredients
	// is authoritative and recipes.ingredients is maintained as a compatibility view.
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
		var existing int
		if err := tx.QueryRow(`SELECT COUNT(*) FROM recipe_ingredients WHERE recipe_id=?`, recipe.id).Scan(&existing); err != nil {
			return err
		}
		if existing == 0 {
			if err := syncRecipeIngredientsTx(tx, 0, recipe.id, recipe.names); err != nil {
				return err
			}
		}
	}
	if _, err := tx.Exec(`INSERT INTO schema_migrations(version) VALUES(1)`); err != nil {
		return err
	}
	return tx.Commit()
}

func migrateAccountScopedConstraints(db *sql.DB) error {
	// Older databases used version 2 for either ingredient quantities or
	// account constraints. Version 4 records that the account rebuild ran.
	var migrated int
	if err := db.QueryRow(`SELECT COUNT(*) FROM schema_migrations WHERE version=4`).Scan(&migrated); err != nil {
		return err
	}
	if migrated != 0 {
		return nil
	}
	if _, err := db.Exec(`PRAGMA foreign_keys=OFF`); err != nil {
		return err
	}

	tx, err := db.Begin()
	if err != nil {
		if _, enableErr := db.Exec(`PRAGMA foreign_keys=ON`); enableErr != nil {
			return fmt.Errorf("begin account-scoping migration: %v; re-enable SQLite foreign keys: %w", err, enableErr)
		}
		return err
	}
	migrationErr := func() error {
		defer tx.Rollback()
		statements := []string{
			`CREATE TABLE days_rebuild (
				day_id INTEGER PRIMARY KEY AUTOINCREMENT,
				account_id INTEGER NOT NULL DEFAULT 0,
				date TEXT NOT NULL,
				UNIQUE(account_id, date)
			)`,
			`INSERT INTO days_rebuild(day_id, account_id, date) SELECT day_id, account_id, date FROM days`,
			`DROP TABLE days`,
			`ALTER TABLE days_rebuild RENAME TO days`,
			`CREATE TABLE ingredients_rebuild (
				ingredient_id INTEGER PRIMARY KEY,
				account_id INTEGER NOT NULL DEFAULT 0,
				name TEXT NOT NULL,
				UNIQUE(account_id, name COLLATE NOCASE)
			)`,
			`INSERT INTO ingredients_rebuild(ingredient_id, account_id, name) SELECT ingredient_id, account_id, name FROM ingredients`,
			`DROP TABLE ingredients`,
			`ALTER TABLE ingredients_rebuild RENAME TO ingredients`,
			`CREATE TABLE pantry_items_rebuild (
				account_id INTEGER NOT NULL DEFAULT 0,
				ingredient_id INTEGER NOT NULL REFERENCES ingredients(ingredient_id),
				quantity REAL NOT NULL DEFAULT 0,
				unit TEXT,
				PRIMARY KEY(account_id, ingredient_id)
			)`,
			`INSERT INTO pantry_items_rebuild(account_id, ingredient_id, quantity, unit) SELECT account_id, ingredient_id, quantity, unit FROM pantry_items`,
			`DROP TABLE pantry_items`,
			`ALTER TABLE pantry_items_rebuild RENAME TO pantry_items`,
			`INSERT INTO schema_migrations(version) VALUES(4)`,
		}
		for _, statement := range statements {
			if _, err := tx.Exec(statement); err != nil {
				return err
			}
		}
		return tx.Commit()
	}()
	_, enableErr := db.Exec(`PRAGMA foreign_keys=ON`)
	if migrationErr != nil {
		if enableErr != nil {
			return fmt.Errorf("account-scoping migration: %v; re-enable SQLite foreign keys: %w", migrationErr, enableErr)
		}
		return migrationErr
	}
	if enableErr != nil {
		return enableErr
	}
	rows, err := db.Query(`PRAGMA foreign_key_check`)
	if err != nil {
		return err
	}
	defer rows.Close()
	if rows.Next() {
		var table string
		var rowID sql.NullInt64
		var parent string
		var foreignKeyID int
		if err := rows.Scan(&table, &rowID, &parent, &foreignKeyID); err != nil {
			return err
		}
		return fmt.Errorf("foreign key violation after account-scoping migration in %s", table)
	}
	return rows.Err()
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
	if columns["ingredient_id"] || !columns["ingredient"] {
		return nil
	}

	query := `SELECT ingredient, 0, NULL FROM pantry_items`
	if columns["quantity"] && columns["unit"] {
		query = `SELECT ingredient, quantity, unit FROM pantry_items`
	} else if columns["quantity"] {
		query = `SELECT ingredient, quantity, NULL FROM pantry_items`
	}
	legacyRows, err := db.Query(query)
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
		account_id INTEGER NOT NULL DEFAULT 0,
		ingredient_id INTEGER NOT NULL REFERENCES ingredients(ingredient_id),
		quantity REAL NOT NULL DEFAULT 0,
		unit TEXT,
		PRIMARY KEY(account_id, ingredient_id)
	)`); err != nil {
		return err
	}
	for _, item := range stock {
		name := strings.TrimSpace(item.name)
		if name == "" {
			continue
		}
		if _, err := tx.Exec(`INSERT OR IGNORE INTO ingredients(account_id,name) VALUES (0,?)`, name); err != nil {
			return err
		}
		if _, err := tx.Exec(`INSERT INTO pantry_items(account_id,ingredient_id,quantity,unit)
			SELECT 0,ingredient_id,?,? FROM ingredients WHERE account_id=0 AND name=? COLLATE NOCASE`,
			item.quantity, item.unit, name); err != nil {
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

func (r *SQLiteRepository) CreateAccount(account Account, passwordHash string) (Account, error) {
	preferences, err := json.Marshal(account.DietaryPreferences)
	if err != nil {
		return Account{}, err
	}
	restrictions, err := json.Marshal(account.DietaryRestrictions)
	if err != nil {
		return Account{}, err
	}
	result, err := r.db.Exec(`INSERT INTO accounts(name, password_hash, dietary_preferences, dietary_restrictions, typical_servings) VALUES (?, ?, ?, ?, ?)`,
		account.Name, passwordHash, string(preferences), string(restrictions), account.TypicalServings)
	if err != nil {
		if strings.Contains(strings.ToLower(err.Error()), "unique constraint failed: accounts.name") {
			return Account{}, ErrAccountExists
		}
		return Account{}, err
	}
	id, err := result.LastInsertId()
	if err != nil {
		return Account{}, err
	}
	account.ID = id
	return account, nil
}

func (r *SQLiteRepository) GetAccount(id int64) (Account, error) {
	account, _, err := scanAccount(r.db.QueryRow(`SELECT account_id, name, dietary_preferences, dietary_restrictions, typical_servings, password_hash FROM accounts WHERE account_id=?`, id))
	return account, err
}

func (r *SQLiteRepository) GetAccountByName(name string) (Account, string, error) {
	account, passwordHash, err := scanAccount(r.db.QueryRow(`SELECT account_id, name, dietary_preferences, dietary_restrictions, typical_servings, password_hash FROM accounts WHERE name=? COLLATE NOCASE`, name))
	return account, passwordHash, err
}

func (r *SQLiteRepository) UpdateAccount(account Account, passwordHash string) (Account, error) {
	preferences, err := json.Marshal(account.DietaryPreferences)
	if err != nil {
		return Account{}, err
	}
	restrictions, err := json.Marshal(account.DietaryRestrictions)
	if err != nil {
		return Account{}, err
	}
	tx, err := r.db.Begin()
	if err != nil {
		return Account{}, err
	}
	defer tx.Rollback()

	var duplicate int64
	err = tx.QueryRow(`SELECT account_id FROM accounts WHERE name=? COLLATE NOCASE AND account_id<>?`, account.Name, account.ID).Scan(&duplicate)
	if err == nil {
		return Account{}, ErrAccountExists
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return Account{}, err
	}

	query := `UPDATE accounts SET name=?, dietary_preferences=?, dietary_restrictions=?, typical_servings=?`
	args := []any{account.Name, string(preferences), string(restrictions), account.TypicalServings}
	if passwordHash != "" {
		query += `, password_hash=?`
		args = append(args, passwordHash)
	}
	query += ` WHERE account_id=?`
	args = append(args, account.ID)
	result, err := tx.Exec(query, args...)
	if err != nil {
		if strings.Contains(strings.ToLower(err.Error()), "unique constraint failed: accounts.name") {
			return Account{}, ErrAccountExists
		}
		return Account{}, err
	}
	count, err := result.RowsAffected()
	if err != nil {
		return Account{}, err
	}
	if count == 0 {
		return Account{}, ErrAccountNotFound
	}
	if err := tx.Commit(); err != nil {
		return Account{}, err
	}
	return account, nil
}

func (r *SQLiteRepository) CreateAccountSession(accountID int64, tokenHash string, expiresAt int64) error {
	if _, err := r.db.Exec(`DELETE FROM account_sessions WHERE expires_at<=?`, time.Now().Unix()); err != nil {
		return err
	}
	_, err := r.db.Exec(`INSERT INTO account_sessions(token_hash, account_id, expires_at) VALUES (?, ?, ?)`, tokenHash, accountID, expiresAt)
	return err
}

func (r *SQLiteRepository) GetAccountIDBySession(tokenHash string) (int64, error) {
	var accountID int64
	err := r.db.QueryRow(`SELECT account_id FROM account_sessions WHERE token_hash=? AND expires_at>?`, tokenHash, time.Now().Unix()).Scan(&accountID)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, ErrSessionNotFound
	}
	return accountID, err
}

func (r *SQLiteRepository) DeleteAccountSession(tokenHash string) error {
	_, err := r.db.Exec(`DELETE FROM account_sessions WHERE token_hash=?`, tokenHash)
	return err
}

func (r *SQLiteRepository) CreateRecipe(recipe Recipe) (Recipe, error) {
	return r.CreateRecipeForAccount(0, recipe)
}

func (r *SQLiteRepository) CreateRecipeForAccount(accountID int64, recipe Recipe) (Recipe, error) {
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
	result, err := tx.Exec(`INSERT INTO recipes(account_id, name, ingredients, instructions, category, tags, dietary, description, prep_time_minutes, difficulty) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`, accountID, strings.TrimSpace(recipe.Name), string(ingredients), string(instructions), recipe.Category, recipe.Tags, recipe.Dietary, recipe.Description, recipe.PrepTimeMinutes, recipe.Difficulty)
	if err != nil {
		return Recipe{}, err
	}
	id, err := result.LastInsertId()
	if err != nil {
		return Recipe{}, err
	}
	recipe.ID = int(id)
	if err = syncRecipeInputTx(tx, accountID, recipe); err != nil {
		return Recipe{}, err
	}
	return recipe, tx.Commit()
}

const recipeSelect = `SELECT recipe_id, name, ingredients, instructions, category, tags, dietary,
description, prep_time_minutes, difficulty FROM recipes`

func (r *SQLiteRepository) ListRecipes() ([]Recipe, error) {
	return r.ListRecipesForAccount(0)
}

func (r *SQLiteRepository) ListRecipesForAccount(accountID int64) ([]Recipe, error) {
	return r.FilterRecipesForAccount(accountID, RecipeFilter{})
}

func (r *SQLiteRepository) FilterRecipes(filter RecipeFilter) ([]Recipe, error) {
	return r.FilterRecipesForAccount(0, filter)
}

func (r *SQLiteRepository) FilterRecipesForAccount(accountID int64, filter RecipeFilter) ([]Recipe, error) {
	return r.queryRecipes(accountID, nil, filter)
}

func (r *SQLiteRepository) GetRecipe(id int) (Recipe, error) {
	return r.GetRecipeForAccount(0, id)
}

func (r *SQLiteRepository) GetRecipeForAccount(accountID int64, id int) (Recipe, error) {
	return getRecipeForAccount(r.db, accountID, id)
}

func getRecipeForAccount(query rowQuerier, accountID int64, id int) (Recipe, error) {
	recipe, err := scanRecipe(query.QueryRow(recipeSelect+` WHERE account_id=? AND recipe_id=?`, accountID, id))
	if errors.Is(err, sql.ErrNoRows) {
		return Recipe{}, ErrRecipeNotFound
	}
	return recipe, err
}

func (r *SQLiteRepository) UpdateRecipe(recipe Recipe) (Recipe, error) {
	return r.UpdateRecipeForAccount(0, recipe)
}

func (r *SQLiteRepository) UpdateRecipeForAccount(accountID int64, recipe Recipe) (Recipe, error) {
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
	result, err := tx.Exec(`UPDATE recipes SET name=?, ingredients=?, instructions=?, category=?, tags=?, dietary=?, description=?, prep_time_minutes=?, difficulty=? WHERE account_id=? AND recipe_id=?`, strings.TrimSpace(recipe.Name), string(ingredients), string(instructions), recipe.Category, recipe.Tags, recipe.Dietary, recipe.Description, recipe.PrepTimeMinutes, recipe.Difficulty, accountID, recipe.ID)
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
	if err := syncRecipeInputTx(tx, accountID, recipe); err != nil {
		return Recipe{}, err
	}
	recipe.Name = strings.TrimSpace(recipe.Name)
	return recipe, tx.Commit()
}

func (r *SQLiteRepository) DeleteRecipe(id int) error {
	return r.DeleteRecipeForAccount(0, id)
}

func (r *SQLiteRepository) DeleteRecipeForAccount(accountID int64, id int) error {
	result, err := r.db.Exec(`DELETE FROM recipes WHERE account_id=? AND recipe_id=?`, accountID, id)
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
	return r.SearchRecipesForAccount(0, query)
}

func (r *SQLiteRepository) SearchRecipesForAccount(accountID int64, query string) ([]Recipe, error) {
	return r.SearchRecipesWithFilterForAccount(accountID, query, RecipeFilter{})
}

func (r *SQLiteRepository) SearchRecipesWithFilter(query string, filter RecipeFilter) ([]Recipe, error) {
	return r.SearchRecipesWithFilterForAccount(0, query, filter)
}

func (r *SQLiteRepository) SearchRecipesWithFilterForAccount(accountID int64, query string, filter RecipeFilter) ([]Recipe, error) {
	keywords := strings.Fields(strings.ToLower(query))
	if len(keywords) == 0 && filter.empty() {
		return []Recipe{}, nil
	}
	return r.queryRecipes(accountID, keywords, filter)
}

func (r *SQLiteRepository) queryRecipes(accountID int64, keywords []string, filter RecipeFilter) ([]Recipe, error) {
	if err := filter.Validate(); err != nil {
		return nil, err
	}
	conditions := []string{"account_id=?"}
	args := []any{accountID}
	if len(keywords) > 0 {
		matches := make([]string, len(keywords))
		for i, keyword := range keywords {
			matches[i] = `lower(name || ' ' || ingredients || ' ' || instructions || ' ' || category || ' ' || tags || ' ' || dietary) LIKE ?`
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
	if filter.PantryOnly {
		conditions = append(conditions, `EXISTS (
			SELECT 1 FROM recipe_ingredients ri WHERE ri.recipe_id = recipes.recipe_id
		)`, `NOT EXISTS (
			SELECT 1 FROM recipe_ingredients ri
			WHERE ri.recipe_id = recipes.recipe_id AND NOT EXISTS (
				SELECT 1 FROM pantry_items pi
				WHERE pi.account_id = recipes.account_id
					AND pi.ingredient_id = ri.ingredient_id AND pi.quantity > 0
			)
		)`)
	}
	prefix := ""
	selectSQL := recipeSelect
	order := " ORDER BY recipe_id"
	ranked := filter.RankIngredients && len(filter.IngredientNames) > 0
	if len(filter.IngredientNames) > 0 {
		names, err := json.Marshal(filter.IngredientNames)
		if err != nil {
			return nil, err
		}
		prefix = `WITH requested AS (SELECT DISTINCT normalize_ingredient_search_name(value) AS name FROM json_each(?)) `
		args = append([]any{string(names)}, args...)
		matched := `(SELECT COUNT(*) FROM requested WHERE EXISTS (
    SELECT 1 FROM recipe_ingredients ri JOIN ingredients i ON i.ingredient_id = ri.ingredient_id
    WHERE ri.recipe_id = recipes.recipe_id AND i.account_id = recipes.account_id
    AND normalize_ingredient_search_name(i.name) = requested.name))`
		total := `(SELECT COUNT(*) FROM requested)`
		if ranked {
			conditions = append(conditions, matched+" > 0")
			selectSQL = strings.Replace(recipeSelect, " FROM recipes", ", "+matched+" AS matched_ingredients, "+total+" AS searched_ingredients FROM recipes", 1)
			order = " ORDER BY matched_ingredients DESC, recipe_id"
		} else {
			conditions = append(conditions, matched+" = "+total)
		}
	}
	query := prefix + selectSQL + " WHERE " + strings.Join(conditions, " AND ")
	rows, err := r.db.Query(query+order, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := []Recipe{}
	for rows.Next() {
		recipe, err := scanRecipe(rows, ranked)
		if err != nil {
			return nil, err
		}
		result = append(result, recipe)
	}
	return result, rows.Err()
}

func (r *SQLiteRepository) GetOrCreateDay(date string) (Day, error) {
	return r.GetOrCreateDayForAccount(0, date)
}

func (r *SQLiteRepository) GetOrCreateDayForAccount(accountID int64, date string) (Day, error) {
	if err := (Day{Date: date}).Validate(); err != nil {
		return Day{}, err
	}
	_, err := r.db.Exec(`INSERT INTO days(account_id,date) VALUES (?,?) ON CONFLICT(account_id,date) DO NOTHING`, accountID, date)
	if err != nil {
		return Day{}, err
	}
	var day Day
	err = r.db.QueryRow(`SELECT day_id, date FROM days WHERE account_id=? AND date=?`, accountID, date).Scan(&day.ID, &day.Date)
	return day, err
}

func (r *SQLiteRepository) GetDay(date string) (Day, error) {
	return r.GetDayForAccount(0, date)
}

func (r *SQLiteRepository) GetDayForAccount(accountID int64, date string) (Day, error) {
	var day Day
	err := r.db.QueryRow(`SELECT day_id, date FROM days WHERE account_id=? AND date=?`, accountID, date).Scan(&day.ID, &day.Date)
	if errors.Is(err, sql.ErrNoRows) {
		return Day{}, ErrDayNotFound
	}
	return day, err
}

func (r *SQLiteRepository) AssignMeal(dayID, recipeID int, mealType MealType) (Meal, error) {
	return r.AssignMealForAccount(0, dayID, recipeID, mealType)
}

func (r *SQLiteRepository) AssignMealForAccount(accountID int64, dayID, recipeID int, mealType MealType) (Meal, error) {
	meal := Meal{DayID: dayID, RecipeID: recipeID, MealType: mealType}
	if err := meal.Validate(); err != nil {
		return Meal{}, err
	}
	var ownedDay int
	if err := r.db.QueryRow(`SELECT day_id FROM days WHERE account_id=? AND day_id=?`, accountID, dayID).Scan(&ownedDay); err != nil {
		return Meal{}, ErrDayNotFound
	}
	if _, err := r.GetRecipeForAccount(accountID, recipeID); err != nil {
		return Meal{}, err
	}
	_, err := r.db.Exec(`INSERT INTO meals(day_id, recipe_id, meal_type) VALUES (?, ?, ?) ON CONFLICT(day_id, meal_type) DO UPDATE SET recipe_id=excluded.recipe_id, completed=CASE WHEN meals.recipe_id=excluded.recipe_id THEN meals.completed ELSE 0 END`, dayID, recipeID, string(mealType))
	if err != nil {
		return Meal{}, err
	}
	return r.GetMealForAccount(accountID, dayID, mealType)
}

func (r *SQLiteRepository) GetMeal(dayID int, mealType MealType) (Meal, error) {
	return r.GetMealForAccount(0, dayID, mealType)
}

func (r *SQLiteRepository) GetMealForAccount(accountID int64, dayID int, mealType MealType) (Meal, error) {
	var meal Meal
	err := r.db.QueryRow(`SELECT m.meal_id, m.day_id, m.recipe_id, m.meal_type, m.completed
		FROM meals m JOIN days d ON d.day_id=m.day_id
		WHERE d.account_id=? AND m.day_id=? AND m.meal_type=?`, accountID, dayID, string(mealType)).Scan(&meal.ID, &meal.DayID, &meal.RecipeID, &meal.MealType, &meal.Completed)
	if errors.Is(err, sql.ErrNoRows) {
		return Meal{}, ErrMealNotFound
	}
	if err != nil {
		return Meal{}, err
	}
	meal.Recipe, err = r.GetRecipeForAccount(accountID, meal.RecipeID)
	return meal, err
}

func (r *SQLiteRepository) ListMeals(dayID int) ([]Meal, error) {
	return r.ListMealsForAccount(0, dayID)
}

func (r *SQLiteRepository) ListMealsForAccount(accountID int64, dayID int) ([]Meal, error) {
	rows, err := r.db.Query(`SELECT m.meal_id, m.day_id, m.recipe_id, m.meal_type, m.completed
		FROM meals m JOIN days d ON d.day_id=m.day_id
		WHERE d.account_id=? AND m.day_id=?
		ORDER BY CASE m.meal_type WHEN 'breakfast' THEN 1 WHEN 'lunch' THEN 2 ELSE 3 END`, accountID, dayID)
	if err != nil {
		return nil, err
	}
	result := []Meal{}
	for rows.Next() {
		var meal Meal
		if err := rows.Scan(&meal.ID, &meal.DayID, &meal.RecipeID, &meal.MealType, &meal.Completed); err != nil {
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
		result[i].Recipe, err = r.GetRecipeForAccount(accountID, result[i].RecipeID)
		if err != nil {
			return nil, err
		}
	}
	return result, nil
}

func (r *SQLiteRepository) RemoveMeal(dayID int, mealType MealType) error {
	return r.RemoveMealForAccount(0, dayID, mealType)
}

func (r *SQLiteRepository) RemoveMealForAccount(accountID int64, dayID int, mealType MealType) error {
	result, err := r.db.Exec(`DELETE FROM meals
		WHERE day_id=? AND meal_type=?
		AND EXISTS (SELECT 1 FROM days WHERE days.day_id=meals.day_id AND days.account_id=?)`, dayID, string(mealType), accountID)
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

func scanRecipe(row scanner, ranked ...bool) (Recipe, error) {
	var recipe Recipe
	var ingredients, instructions string
	dest := []any{&recipe.ID, &recipe.Name, &ingredients, &instructions, &recipe.Category, &recipe.Tags, &recipe.Dietary, &recipe.Description, &recipe.PrepTimeMinutes, &recipe.Difficulty}
	if len(ranked) > 0 && ranked[0] {
		dest = append(dest, &recipe.Matched, &recipe.Total)
	}
	if err := row.Scan(dest...); err != nil {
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

func scanAccount(row scanner) (Account, string, error) {
	var account Account
	var preferences, restrictions, passwordHash string
	if err := row.Scan(&account.ID, &account.Name, &preferences, &restrictions, &account.TypicalServings, &passwordHash); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return Account{}, "", ErrAccountNotFound
		}
		return Account{}, "", err
	}
	if err := json.Unmarshal([]byte(preferences), &account.DietaryPreferences); err != nil {
		return Account{}, "", fmt.Errorf("decode account dietary preferences: %w", err)
	}
	if err := json.Unmarshal([]byte(restrictions), &account.DietaryRestrictions); err != nil {
		return Account{}, "", fmt.Errorf("decode account dietary restrictions: %w", err)
	}
	return account, passwordHash, nil
}

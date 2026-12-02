package main

import (
	"database/sql"
	"encoding/json"
	"errors"
	"math"
	"strings"
)

type rowQuerier interface {
	QueryRow(string, ...any) *sql.Row
}

type rowsQuerier interface {
	rowQuerier
	Query(string, ...any) (*sql.Rows, error)
}

var ErrIngredientInUse = errors.New("ingredient is referenced by saved data")

func ensureAccountIngredient(query rowQuerier, accountID int64, ingredientID int) error {
	var exists int
	if err := query.QueryRow(`SELECT COUNT(*) FROM ingredients WHERE account_id=? AND ingredient_id=?`, accountID, ingredientID).Scan(&exists); err != nil {
		return err
	}
	if exists == 0 {
		return sql.ErrNoRows
	}
	return nil
}

func syncRecipeIngredientsTx(tx *sql.Tx, accountID int64, recipeID int, names []string) error {
	var exists int
	if err := tx.QueryRow(`SELECT COUNT(*) FROM recipes WHERE account_id=? AND recipe_id=?`, accountID, recipeID).Scan(&exists); err != nil {
		return err
	}
	if exists == 0 {
		return ErrRecipeNotFound
	}
	parsedLines := parseRecipeIngredientLines(names)
	for _, line := range parsedLines {
		if _, err := tx.Exec(`INSERT OR IGNORE INTO ingredients(account_id,name) VALUES (?,?)`, accountID, line.name); err != nil {
			return err
		}
		if _, err := tx.Exec(`INSERT INTO recipe_ingredients(recipe_id,ingredient_id,quantity,unit)
			SELECT ?,ingredient_id,?,? FROM ingredients WHERE account_id=? AND name=? COLLATE NOCASE
			ON CONFLICT(recipe_id,ingredient_id) DO UPDATE SET
				quantity=COALESCE(excluded.quantity,recipe_ingredients.quantity),
				unit=COALESCE(excluded.unit,recipe_ingredients.unit)`,
			recipeID, line.quantity, line.unit, accountID, line.name); err != nil {
			return err
		}
	}
	// Remove associations that were removed from the legacy Recipe payload.
	rows, err := tx.Query(`SELECT ri.ingredient_id, i.name FROM recipe_ingredients ri JOIN ingredients i USING(ingredient_id) WHERE ri.recipe_id=? AND i.account_id=?`, recipeID, accountID)
	if err != nil {
		return err
	}
	type assoc struct {
		id   int
		name string
	}
	var all []assoc
	for rows.Next() {
		var a assoc
		if err := rows.Scan(&a.id, &a.name); err != nil {
			rows.Close()
			return err
		}
		all = append(all, a)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	rows.Close()
	keep := map[string]bool{}
	for _, line := range parsedLines {
		keep[strings.ToLower(line.name)] = true
	}
	for _, a := range all {
		if !keep[strings.ToLower(a.name)] {
			if _, err = tx.Exec(`DELETE FROM recipe_ingredients WHERE recipe_id=? AND ingredient_id=?`, recipeID, a.id); err != nil {
				return err
			}
		}
	}
	return nil
}

func syncRecipeInputTx(tx *sql.Tx, accountID int64, recipe Recipe) error {
	if recipe.StructuredIngredients == nil {
		return syncRecipeIngredientsTx(tx, accountID, recipe.ID, recipe.Ingredients)
	}
	if _, err := tx.Exec(`DELETE FROM recipe_ingredients WHERE recipe_id=?`, recipe.ID); err != nil {
		return err
	}
	for _, item := range recipe.StructuredIngredients {
		name := strings.TrimSpace(item.Name)
		unit := strings.ToLower(strings.TrimSpace(item.Unit))
		if _, err := tx.Exec(`INSERT OR IGNORE INTO ingredients(account_id,name) VALUES (?,?)`, accountID, name); err != nil {
			return err
		}
		if _, err := tx.Exec(`INSERT INTO recipe_ingredients(recipe_id,ingredient_id,quantity,unit)
			SELECT ?,ingredient_id,?,? FROM ingredients WHERE account_id=? AND name=? COLLATE NOCASE`,
			recipe.ID, item.Quantity, unit, accountID, name); err != nil {
			return err
		}
	}
	return nil
}

func (r *SQLiteRepository) CreateIngredient(v Ingredient) (Ingredient, error) {
	return r.CreateIngredientForAccount(0, v)
}
func (r *SQLiteRepository) CreateIngredientForAccount(accountID int64, v Ingredient) (Ingredient, error) {
	v.Name = strings.TrimSpace(v.Name)
	if v.Name == "" {
		return Ingredient{}, errors.New("ingredient name is required")
	}
	if _, err := r.db.Exec(`INSERT OR IGNORE INTO ingredients(account_id,name) VALUES (?,?)`, accountID, v.Name); err != nil {
		return v, err
	}
	e := r.db.QueryRow(`SELECT ingredient_id FROM ingredients WHERE account_id=? AND name=? COLLATE NOCASE`, accountID, v.Name).Scan(&v.ID)
	return v, e
}
func (r *SQLiteRepository) GetIngredient(id int) (Ingredient, error) {
	return r.GetIngredientForAccount(0, id)
}
func (r *SQLiteRepository) GetIngredientForAccount(accountID int64, id int) (Ingredient, error) {
	var v Ingredient
	e := r.db.QueryRow(`SELECT ingredient_id,name FROM ingredients WHERE account_id=? AND ingredient_id=?`, accountID, id).Scan(&v.ID, &v.Name)
	return v, e
}
func (r *SQLiteRepository) GetIngredientByName(name string) (Ingredient, error) {
	return r.GetIngredientByNameForAccount(0, name)
}
func (r *SQLiteRepository) GetIngredientByNameForAccount(accountID int64, name string) (Ingredient, error) {
	var v Ingredient
	err := r.db.QueryRow(`SELECT ingredient_id,name FROM ingredients WHERE account_id=? AND name=? COLLATE NOCASE`, accountID, strings.TrimSpace(name)).Scan(&v.ID, &v.Name)
	return v, err
}
func (r *SQLiteRepository) ListIngredients() ([]Ingredient, error) {
	return r.ListIngredientsForAccount(0)
}
func (r *SQLiteRepository) ListIngredientsForAccount(accountID int64) ([]Ingredient, error) {
	rows, e := r.db.Query(`SELECT ingredient_id,name FROM ingredients WHERE account_id=? ORDER BY name COLLATE NOCASE`, accountID)
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	out := []Ingredient{}
	for rows.Next() {
		var v Ingredient
		if e = rows.Scan(&v.ID, &v.Name); e != nil {
			return nil, e
		}
		out = append(out, v)
	}
	return out, rows.Err()
}
func (r *SQLiteRepository) UpdateIngredient(v Ingredient) (Ingredient, error) {
	return r.UpdateIngredientForAccount(0, v)
}
func (r *SQLiteRepository) UpdateIngredientForAccount(accountID int64, v Ingredient) (Ingredient, error) {
	v.Name = strings.TrimSpace(v.Name)
	if v.Name == "" {
		return Ingredient{}, errors.New("ingredient name is required")
	}
	res, e := r.db.Exec(`UPDATE ingredients SET name=? WHERE account_id=? AND ingredient_id=?`, v.Name, accountID, v.ID)
	if e != nil {
		return Ingredient{}, e
	}
	n, e := res.RowsAffected()
	if e == nil && n == 0 {
		e = sql.ErrNoRows
	}
	return v, e
}
func (r *SQLiteRepository) DeleteIngredient(id int) error {
	return r.DeleteIngredientForAccount(0, id)
}
func (r *SQLiteRepository) DeleteIngredientForAccount(accountID int64, id int) error {
	tx, err := r.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	var exists int
	if err := tx.QueryRow(`SELECT COUNT(*) FROM ingredients WHERE account_id=? AND ingredient_id=?`, accountID, id).Scan(&exists); err != nil {
		return err
	}
	if exists == 0 {
		return sql.ErrNoRows
	}
	var references int
	if err := tx.QueryRow(`SELECT
		(SELECT COUNT(*) FROM recipe_ingredients ri JOIN recipes rc ON rc.recipe_id=ri.recipe_id WHERE rc.account_id=? AND ri.ingredient_id=?) +
		(SELECT COUNT(*) FROM pantry_items WHERE account_id=? AND ingredient_id=?) +
		(SELECT COUNT(*) FROM grocery_items WHERE account_id=? AND ingredient_id=?)`,
		accountID, id, accountID, id, accountID, id).Scan(&references); err != nil {
		return err
	}
	if references > 0 {
		return ErrIngredientInUse
	}
	res, err := tx.Exec(`DELETE FROM ingredients WHERE account_id=? AND ingredient_id=?`, accountID, id)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return sql.ErrNoRows
	}
	return tx.Commit()
}

func (r *SQLiteRepository) SetRecipeIngredients(recipeID int, items []RecipeIngredient) error {
	return r.SetRecipeIngredientsForAccount(0, recipeID, items)
}
func (r *SQLiteRepository) SetRecipeIngredientsForAccount(accountID int64, recipeID int, items []RecipeIngredient) error {
	if recipeID <= 0 {
		return errors.New("recipe id must be positive")
	}
	for i := range items {
		if err := items[i].Validate(); err != nil {
			return err
		}
		if items[i].RecipeID != recipeID {
			return errors.New("recipe ingredient recipe id does not match target recipe")
		}
		if items[i].Unit != nil {
			unit := strings.TrimSpace(*items[i].Unit)
			items[i].Unit = &unit
		}
	}
	tx, e := r.db.Begin()
	if e != nil {
		return e
	}
	defer tx.Rollback()
	var exists int
	if e = tx.QueryRow(`SELECT COUNT(*) FROM recipes WHERE account_id=? AND recipe_id=?`, accountID, recipeID).Scan(&exists); e != nil {
		return e
	}
	if exists == 0 {
		return ErrRecipeNotFound
	}
	for _, item := range items {
		if e = ensureAccountIngredient(tx, accountID, item.IngredientID); e != nil {
			return e
		}
	}
	if _, e = tx.Exec(`DELETE FROM recipe_ingredients WHERE recipe_id=?`, recipeID); e != nil {
		return e
	}
	for _, v := range items {
		if _, e = tx.Exec(`INSERT INTO recipe_ingredients(recipe_id,ingredient_id,quantity,unit) VALUES(?,?,?,?)`, recipeID, v.IngredientID, v.Quantity, v.Unit); e != nil {
			return e
		}
	}
	rows, e := tx.Query(`SELECT i.name FROM recipe_ingredients ri JOIN ingredients i USING(ingredient_id) WHERE ri.recipe_id=? ORDER BY ri.ingredient_id`, recipeID)
	if e != nil {
		return e
	}
	names := []string{}
	for rows.Next() {
		var name string
		if e = rows.Scan(&name); e != nil {
			rows.Close()
			return e
		}
		names = append(names, name)
	}
	if e = rows.Err(); e != nil {
		rows.Close()
		return e
	}
	rows.Close()
	encoded, e := json.Marshal(names)
	if e != nil {
		return e
	}
	if _, e = tx.Exec(`UPDATE recipes SET ingredients=? WHERE account_id=? AND recipe_id=?`, string(encoded), accountID, recipeID); e != nil {
		return e
	}
	return tx.Commit()
}
func (r *SQLiteRepository) ListRecipeIngredients(recipeID int) ([]RecipeIngredient, error) {
	return r.ListRecipeIngredientsForAccount(0, recipeID)
}

func (r *SQLiteRepository) ListRecipeIngredientsForAccount(accountID int64, recipeID int) ([]RecipeIngredient, error) {
	return listRecipeIngredients(r.db, accountID, recipeID)
}

func listRecipeIngredients(query rowsQuerier, accountID int64, recipeID int) ([]RecipeIngredient, error) {
	rows, e := query.Query(`SELECT ri.recipe_id,ri.ingredient_id,i.name,ri.quantity,ri.unit
		FROM recipe_ingredients ri
		JOIN ingredients i USING(ingredient_id)
		JOIN recipes r ON r.recipe_id=ri.recipe_id
		WHERE r.account_id=? AND i.account_id=? AND ri.recipe_id=?
		ORDER BY i.name COLLATE NOCASE`, accountID, accountID, recipeID)
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	out := []RecipeIngredient{}
	for rows.Next() {
		var v RecipeIngredient
		var q sql.NullFloat64
		var u sql.NullString
		if e = rows.Scan(&v.RecipeID, &v.IngredientID, &v.Ingredient.Name, &q, &u); e != nil {
			return nil, e
		}
		v.Ingredient.ID = v.IngredientID
		if q.Valid {
			v.Quantity = &q.Float64
		}
		if u.Valid {
			v.Unit = &u.String
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

func (r *SQLiteRepository) PutPantryItem(v PantryItem) error {
	return r.PutPantryItemForAccount(0, v)
}
func (r *SQLiteRepository) AddPantryItem(v PantryItem) (PantryItem, bool, error) {
	return r.AddPantryItemForAccount(0, v)
}
func (r *SQLiteRepository) AddPantryItemForAccount(accountID int64, v PantryItem) (PantryItem, bool, error) {
	if v.IngredientID <= 0 {
		return PantryItem{}, false, errors.New("ingredient id must be positive")
	}
	if v.Unit == nil {
		return PantryItem{}, false, errors.New("pantry unit is required")
	}
	unit := strings.ToLower(strings.TrimSpace(*v.Unit))
	v.Unit = &unit
	if err := (PantryQuantity{Quantity: v.Quantity, Unit: unit}).Validate(); err != nil {
		return PantryItem{}, false, err
	}

	tx, err := r.db.Begin()
	if err != nil {
		return PantryItem{}, false, err
	}
	defer tx.Rollback()
	if err := ensureAccountIngredient(tx, accountID, v.IngredientID); err != nil {
		return PantryItem{}, false, err
	}
	var existingQuantity float64
	var existingUnit sql.NullString
	err = tx.QueryRow(`SELECT quantity,unit FROM pantry_items WHERE account_id=? AND ingredient_id=?`, accountID, v.IngredientID).Scan(&existingQuantity, &existingUnit)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return PantryItem{}, false, err
	}
	if err == nil {
		if !existingUnit.Valid || strings.ToLower(strings.TrimSpace(existingUnit.String)) != unit {
			return PantryItem{}, false, ErrPantryUnitMismatch
		}
		v.Quantity += existingQuantity
		if _, err := tx.Exec(`UPDATE pantry_items SET quantity=? WHERE account_id=? AND ingredient_id=?`, v.Quantity, accountID, v.IngredientID); err != nil {
			return PantryItem{}, false, err
		}
		if err := tx.Commit(); err != nil {
			return PantryItem{}, false, err
		}
		return v, false, nil
	}
	if _, err := tx.Exec(`INSERT INTO pantry_items(account_id,ingredient_id,quantity,unit) VALUES(?,?,?,?)`,
		accountID, v.IngredientID, v.Quantity, unit); err != nil {
		return PantryItem{}, false, err
	}
	if err := tx.Commit(); err != nil {
		return PantryItem{}, false, err
	}
	return v, true, nil
}
func (r *SQLiteRepository) PutPantryItemForAccount(accountID int64, v PantryItem) error {
	if v.IngredientID <= 0 {
		return errors.New("ingredient id must be positive")
	}
	if math.IsNaN(v.Quantity) || math.IsInf(v.Quantity, 0) || v.Quantity < 0 {
		return errors.New("pantry quantity must be a finite non-negative number")
	}
	if v.Unit != nil {
		s := strings.TrimSpace(*v.Unit)
		if s == "" {
			v.Unit = nil
		} else {
			v.Unit = &s
		}
	}
	tx, e := r.db.Begin()
	if e != nil {
		return e
	}
	defer tx.Rollback()
	if e = ensureAccountIngredient(tx, accountID, v.IngredientID); e != nil {
		return e
	}
	if _, e = tx.Exec(`INSERT INTO pantry_items(account_id,ingredient_id,quantity,unit) VALUES(?,?,?,?) ON CONFLICT(account_id,ingredient_id) DO UPDATE SET quantity=excluded.quantity,unit=excluded.unit`, accountID, v.IngredientID, v.Quantity, v.Unit); e != nil {
		return e
	}
	return tx.Commit()
}
func (r *SQLiteRepository) ListPantryItems() ([]PantryItem, error) {
	return r.ListPantryItemsForAccount(0)
}
func (r *SQLiteRepository) ListPantryItemsForAccount(accountID int64) ([]PantryItem, error) {
	return listPantryItems(r.db, accountID)
}

func listPantryItems(query rowsQuerier, accountID int64) ([]PantryItem, error) {
	rows, e := query.Query(`SELECT p.ingredient_id,i.name,p.quantity,p.unit FROM pantry_items p JOIN ingredients i USING(ingredient_id) WHERE p.account_id=? AND i.account_id=? ORDER BY i.name COLLATE NOCASE`, accountID, accountID)
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	out := []PantryItem{}
	for rows.Next() {
		var v PantryItem
		var u sql.NullString
		if e = rows.Scan(&v.IngredientID, &v.Ingredient.Name, &v.Quantity, &u); e != nil {
			return nil, e
		}
		v.Ingredient.ID = v.IngredientID
		if u.Valid {
			v.Unit = &u.String
		}
		out = append(out, v)
	}
	return out, rows.Err()
}
func (r *SQLiteRepository) DeletePantryItem(id int) error {
	return r.DeletePantryItemForAccount(0, id)
}
func (r *SQLiteRepository) DeletePantryItemForAccount(accountID int64, id int) error {
	res, e := r.db.Exec(`DELETE FROM pantry_items WHERE account_id=? AND ingredient_id=?`, accountID, id)
	if e != nil {
		return e
	}
	n, e := res.RowsAffected()
	if e == nil && n == 0 {
		e = sql.ErrNoRows
	}
	return e
}

func normalizeGroceryItem(v GroceryItem) (GroceryItem, error) {
	if v.ID < 0 {
		return GroceryItem{}, errors.New("grocery item id must not be negative")
	}
	if v.IngredientID != nil && *v.IngredientID <= 0 {
		return GroceryItem{}, errors.New("ingredient id must be positive")
	}
	if (v.IngredientID == nil) && (v.Name == nil || strings.TrimSpace(*v.Name) == "") {
		return GroceryItem{}, errors.New("grocery item requires an ingredient or name")
	}
	if v.Quantity != nil && (math.IsNaN(*v.Quantity) || math.IsInf(*v.Quantity, 0) || *v.Quantity < 0) {
		return GroceryItem{}, errors.New("grocery quantity must be a finite non-negative number")
	}
	if v.Name != nil {
		s := strings.TrimSpace(*v.Name)
		if s == "" {
			v.Name = nil
		} else {
			v.Name = &s
		}
	}
	if v.Unit != nil {
		s := strings.TrimSpace(*v.Unit)
		if s == "" {
			v.Unit = nil
		} else {
			v.Unit = &s
		}
	}
	return v, nil
}

func (r *SQLiteRepository) CreateGroceryItem(v GroceryItem) (GroceryItem, error) {
	return r.CreateGroceryItemForAccount(0, v)
}
func (r *SQLiteRepository) CreateGroceryItemForAccount(accountID int64, v GroceryItem) (GroceryItem, error) {
	tx, err := r.db.Begin()
	if err != nil {
		return GroceryItem{}, err
	}
	defer tx.Rollback()
	created, err := upsertUnpurchasedGroceryItemTx(tx, accountID, v)
	if err != nil {
		return GroceryItem{}, err
	}
	if err := tx.Commit(); err != nil {
		return GroceryItem{}, err
	}
	return created, nil
}
func (r *SQLiteRepository) ListGroceryItems() ([]GroceryItem, error) {
	return r.ListGroceryItemsForAccount(0)
}
func (r *SQLiteRepository) ListGroceryItemsForAccount(accountID int64) ([]GroceryItem, error) {
	rows, e := r.db.Query(`SELECT grocery_item_id,ingredient_id,name,quantity,unit,purchased FROM grocery_items WHERE account_id=? ORDER BY grocery_item_id`, accountID)
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	out := []GroceryItem{}
	for rows.Next() {
		var v GroceryItem
		var iid sql.NullInt64
		var name, unit sql.NullString
		var q sql.NullFloat64
		var p int
		if e = rows.Scan(&v.ID, &iid, &name, &q, &unit, &p); e != nil {
			return nil, e
		}
		if iid.Valid {
			x := int(iid.Int64)
			v.IngredientID = &x
		}
		if name.Valid {
			v.Name = &name.String
		}
		if q.Valid {
			v.Quantity = &q.Float64
		}
		if unit.Valid {
			v.Unit = &unit.String
		}
		v.Purchased = p != 0
		out = append(out, v)
	}
	return out, rows.Err()
}
func (r *SQLiteRepository) UpdateGroceryItem(v GroceryItem) (GroceryItem, error) {
	return r.UpdateGroceryItemForAccount(0, v)
}
func (r *SQLiteRepository) UpdateGroceryItemForAccount(accountID int64, v GroceryItem) (GroceryItem, error) {
	var err error
	if v, err = normalizeGroceryItem(v); err != nil {
		return GroceryItem{}, err
	}
	if v.IngredientID != nil {
		if err := ensureAccountIngredient(r.db, accountID, *v.IngredientID); err != nil {
			return GroceryItem{}, err
		}
	}
	res, e := r.db.Exec(`UPDATE grocery_items SET ingredient_id=?,name=?,quantity=?,unit=?,purchased=? WHERE account_id=? AND grocery_item_id=?`, v.IngredientID, v.Name, v.Quantity, v.Unit, v.Purchased, accountID, v.ID)
	if e != nil {
		return GroceryItem{}, e
	}
	n, e := res.RowsAffected()
	if e == nil && n == 0 {
		e = sql.ErrNoRows
	}
	return v, e
}
func (r *SQLiteRepository) DeleteGroceryItem(id int) error {
	return r.DeleteGroceryItemForAccount(0, id)
}
func (r *SQLiteRepository) DeleteGroceryItemForAccount(accountID int64, id int) error {
	res, e := r.db.Exec(`DELETE FROM grocery_items WHERE account_id=? AND grocery_item_id=?`, accountID, id)
	if e != nil {
		return e
	}
	n, e := res.RowsAffected()
	if e == nil && n == 0 {
		e = sql.ErrNoRows
	}
	return e
}

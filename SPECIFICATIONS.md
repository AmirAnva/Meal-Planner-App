# Meal Planner — Technical Specifications

## 1. Architecture

The application uses a decoupled client-server architecture:

- **Frontend (`frontend/`):** Modular vanilla JavaScript (ES modules), HTML (`index.html`), and CSS (`src/style.css`) bundled and served via [Vite](https://vitejs.dev/) (`^6.0.0`).
  - **View (`src/view.js`):** DOM rendering, modal management, client-side ingredient line scaling/parsing, and form reading/validation.
  - **Controller (`src/controller.js`):** Application state, `/api` fetch calls, race-condition avoidance (`AbortController`, request sequence IDs, optimistic update version maps), and event handlers.
  - In development, Vite runs on port `5173` and proxies `/api` requests to `MEAL_PLANNER_API_TARGET` (default `http://localhost:8080`).
- **Backend (`backend/`):** Go 1.22 HTTP API (`package main`) using `net/http` (`http.ServeMux` method-and-path routing), `modernc.org/sqlite` (`v1.36.1`), and `golang.org/x/crypto/bcrypt`.
  - **Entrypoint & Routing:** `main.go` (CLI flags `--port`, `--database`, `--tls-cert`, `--tls-key`) and `handlers.go` (`NewAPI`, `cors`, recipe & calendar handlers).
  - **Domain & Parsing:** `recipes.go` (models & validation), `ingredient_lines.go` (text ingredient parsing, fractions/words, unit aliases, modifier stripping, singularization), `recipe_import.go` (JSON/Schema.org JSON-LD/HTML extraction), `import_http.go` (SSRF-safe HTTP client & DNS pinning).
  - **Persistence & Business Logic:** `store.go` (`SQLiteRepository`, schema initialization & migrations, accounts, sessions, recipes, search/filtering, calendar days/meals), `inventory.go` (ingredients, recipe-ingredient sync, pantry, grocery CRUD), `grocery.go` (unit conversions, requirement generation, pantry transfer), `meal_completion.go` (one-time meal completion & pantry deduction).
  - **Feature Handlers:** `account.go`, `ai_settings.go`, `pantry_handlers.go`, `grocery_handlers.go`, `recipe_import_handlers.go`.

---

## 2. Implemented Features

- **Recipe CRUD & Structured Ingredients:** Create, view, update (`PUT`), and delete recipes with dual persistence (`recipes.ingredients` JSON text compatibility array + relational `recipe_ingredients` rows).
- **Recipe Metadata, Search & Filtering:** Description, prep time, difficulty (`easy`, `medium`, `hard`), category, tags, dietary labels; real-time keyword search, ranked multi-ingredient search (`?ingredients=...&rank=true` using registered SQLite scalar function `normalize_ingredient_search_name`), and `pantry_only` availability filtering.
- **Servings Scaler:** Client-side ingredient line scaling (`0.25x–20x`) and scaled missing-ingredient grocery generation.
- **Recipe Import & AI Settings:** Preview drafts from URL (Schema.org JSON-LD or AI extraction), JSON paste/file (`<= 256 KiB`), or text (`<= 32 KiB`) using AES-256-GCM encrypted per-account OpenAI-compatible provider credentials.
- **Meal Calendar & Completion:** 7-day Week view (default) and Month grid view; assign, replace, move/reschedule, and remove `breakfast`, `lunch`, and `dinner` meals; pantry availability notices on assignment; one-time meal completion deducting ingredients from pantry inside a transaction.
- **Pantry & Grocery Integration:** Ingredient catalog with autocomplete, pantry stock management, grocery status tracking, automatic requirement calculation against pantry with unit conversion (`mass`, `volume`, `count`), and transactional transfer of purchased grocery items to pantry.
- **Accounts & Isolation:** Registration, sign-in/out, profile updates, `HttpOnly`/`SameSite=Strict` 7-day sessions, and per-account scoping. Each guest session uses a private one-year cookie and a separate data scope.

---

## 3. Backend API

The Go server listens on port `8080` by default (configurable via `--port`) and supports TLS (`--tls-cert`, `--tls-key`). Error responses return `{"error": "..."}`. Requests that use account or guest data require a valid session for writes. The browser establishes a guest session automatically. The server caps general request bodies at 1 MiB and applies HTTP timeouts. Registration and sign-in share a limit of 15 attempts per connection IP and 90 per server per minute.

### Recipes & Import

| Method | Endpoint | Request Body / Query | Response Codes | Description |
|---|---|---|---|---|
| GET | `/api/recipes` | Query: `difficulty`, `min_prep_time_minutes`, `max_prep_time_minutes`, `pantry_only`, `ingredients`, `rank` | 200, 400, 500 | List/filter recipes for the active account |
| GET | `/api/recipes/search` | Query: `q` + same filter params as `GET /api/recipes` | 200, 400, 500 | Search recipes across name, ingredients, instructions, and labels |
| POST | `/api/recipes` | `Recipe` JSON (`name` required; `structured_ingredients` optional) | 201, 400, 500 | Create a recipe |
| PUT | `/api/recipes/{id}` | `Recipe` JSON (`name` required) | 200, 400, 404, 500 | Update an existing recipe |
| DELETE | `/api/recipes/{id}` | None | 204, 400, 404, 500 | Delete a recipe (cascades to meals & `recipe_ingredients`) |
| GET | `/api/recipes/{id}/ingredients` | None | 200, 400, 404, 500 | List structured `RecipeIngredient` associations |
| PUT | `/api/recipes/{id}/ingredients` | `{"ingredients": [RecipeIngredient...]}` | 200, 400, 404, 500 | Replace structured ingredient associations |
| POST | `/api/recipes/import` | `{"source":"url\|json\|text", ...}` | 200, 400, 401, 413, 422, 502 | Preview a parsed or AI-extracted `Recipe` draft |

### Calendar & Meal Completion

| Method | Endpoint | Request Body / Query | Response Codes | Description |
|---|---|---|---|---|
| GET | `/api/calendar` | Query: `start=YYYY-MM-DD`, `days=1..31` (defaults: today, `7`) | 200, 400, 500 | Read calendar days and assigned meals |
| POST | `/api/calendar/meals` | `{"date":"YYYY-MM-DD","meal_type":"breakfast\|lunch\|dinner","recipe_id":N}` | 200, 400, 500 | Assign or replace a meal; returns `Meal` with `pantry_notice` |
| DELETE | `/api/calendar/meals` | Query: `date=YYYY-MM-DD`, `meal_type=breakfast\|lunch\|dinner` | 204, 400, 404, 500 | Remove a meal assignment |
| POST | `/api/calendar/meals/reschedule` | `{"source":{"id":N,"recipe_id":N},"source_date":"YYYY-MM-DD","source_type":"...","target_date":"YYYY-MM-DD","target_type":"...","replace":{"id":N,"recipe_id":N}}` (`replace` optional) | 200, 400, 401, 404, 409, 500 | Move atomically; confirm an occupied target using the `target` returned in the 409 response. Completed meals cannot be moved or replaced. |
| POST | `/api/calendar/meals/complete` | `{"meal_id": N}` | 200, 400, 404, 500 | Mark meal completed and deduct ingredients from pantry once |

### Ingredients, Pantry & Grocery List

| Method | Endpoint | Request Body | Response Codes | Description |
|---|---|---|---|---|
| GET | `/api/ingredients` | None | 200, 500 | List account ingredients |
| POST | `/api/ingredients` | `{"name":"..."}` | 201, 400 | Create (or return existing) ingredient |
| DELETE | `/api/ingredients/{id}` | None | 204, 400, 404, 409, 500 | Delete an unused ingredient (`409` if referenced) |
| GET | `/api/pantry-items` | None | 200, 500 | List pantry items (alias: `GET /api/pantry`) |
| POST | `/api/pantry-items` | `{"ingredient":"...","quantity":N,"unit":"..."}` | 200, 201, 400, 409, 500 | Add stock with validated unit; `409` on unit mismatch (alias: `POST /api/pantry`) |
| PUT | `/api/pantry-items` | `{"ingredient_id":N,"quantity":N,"unit":"..."}` | 204, 400, 404 | Upsert pantry item quantity and unit |
| PUT | `/api/pantry-items/{id}` | `{"quantity":N,"unit":"..."}` | 200, 400, 404, 500 | Update quantity and validated unit for ingredient `{id}` (alias: `PUT /api/pantry/{id}`) |
| DELETE | `/api/pantry-items/{id}` | None | 204, 400, 404, 500 | Delete pantry item (alias: `DELETE /api/pantry/{id}`) |
| GET | `/api/grocery-list` | None | 200, 500 | List grocery items (alias: `GET /api/grocery`) |
| POST | `/api/grocery-list` | `GroceryItem` JSON (`ingredient_id` or `name` required) | 201, 400 | Add or merge unpurchased grocery item (alias: `POST /api/grocery`) |
| PUT | `/api/grocery-list/{id}` | `GroceryItem` JSON | 200, 400, 404, 500 | Update grocery item |
| DELETE | `/api/grocery-list/{id}` | None | 204, 400, 404, 500 | Delete grocery item (alias: `DELETE /api/grocery/{id}`) |
| POST | `/api/grocery-list/generate` | `{"recipe_ids":[...],"add_to_list":bool,"scale":N,"estimate_missing":bool}` (last two optional) | 200, 400, 401, 404, 422, 500 | Aggregate and scale requirements before comparing them to pantry stock. Add all shortages transactionally when requested. Returns 422 for missing measurements unless estimates are enabled. If a measurement cannot be recovered from the recipe, estimates default the missing quantity to one and the missing unit to `each`. |
| POST | `/api/grocery-list/{id}/transfer` | None | 204, 400, 404, 409 | Move purchased grocery item into pantry in a transaction |

### Accounts & AI Provider Settings

| Method | Endpoint | Request Body | Response Codes | Description |
|---|---|---|---|---|
| POST | `/api/guest-session` | None | 204, 500 | Establish or resume a private guest session when signed out |
| POST | `/api/accounts` | `{"name":"...","password":"...","dietary_preferences":[...],"dietary_restrictions":[...],"typical_servings":N}` | 201, 400, 409, 429, 500 | Register and sign in |
| POST | `/api/accounts/login` | `{"name":"...","password":"..."}` | 200, 400, 401, 429, 500 | Sign in |
| POST | `/api/accounts/logout` | None | 204, 500 | Sign out and invalidate session |
| GET | `/api/account` | None | 200, 401, 500 | Read signed-in profile |
| PUT | `/api/account` | `{"name":"...","password":"(optional)","dietary_preferences":[...],"dietary_restrictions":[...],"typical_servings":N}` | 200, 400, 401, 409, 500 | Update profile; optionally change password |
| GET | `/api/account/ai-settings` | None | 200, 401, 500 | Read public AI settings (`base_url`, `model`, `api_key_configured`) |
| PUT | `/api/account/ai-settings` | `{"base_url":"...","model":"...","api_key":"...","delete_api_key":bool}` | 200, 400, 401, 413, 500, 503 | Save AI provider config and encrypted key (requires HTTPS or loopback) |
| DELETE | `/api/account/ai-settings` | None | 204, 401, 500 | Delete saved AI provider config and key |
| POST | `/api/account/ai-settings/test` | None | 204, 401, 422, 502 | Test saved AI provider `/chat/completions` connection |

### Validation & Unit Conversion Rules

- **Accounts:** Names are unique case-insensitively (`1–100` runes). Passwords must be `8–72` bytes (bcrypt-hashed). `typical_servings` must be `1–20`. Up to `50` preferences/restrictions per list (`1–100` runes each).
- **Recipes:** `name` is required; `difficulty` must be `""`, `"easy"`, `"medium"`, or `"hard"`; `prep_time_minutes >= 0`; `category <= 100`, `tags <= 500`, `dietary <= 500` bytes. When `structured_ingredients` is provided, at least one ingredient (positive finite quantity, unit `<= 30` chars, unique name `<= 120` chars) and one non-empty instruction are required.
- **Pantry Validation (`PantryQuantity`):** `POST /api/pantry-items` and `PUT /api/pantry-items/{id}` require `quantity > 0` and a unit in `{g, kg, oz, lb, ml, l, tsp, tbsp, cup, fl oz, piece, clove, can, bunch, pinch, dash, package, head, slice, stalk, sprig, handful}`.
- **Unit Conversions (`grocery.go`):** Supports conversions within `mass` (`g`, `gram(s)`, `kg`, `kilogram(s)`, `mg`, `oz`, `ounce(s)`, `lb(s)`, `pound(s)`), `volume` (`ml`, `milliliter(s)`, `l`, `liter(s)`, `tsp`, `teaspoon(s)`, `tbsp`, `tablespoon(s)`, `cup(s)`), and `count` (`each`, `ea`, `piece(s)`, `whole`, `pc(s)`, `count`).
- **Import Limits:** JSON payload `<= 256 KiB`, pasted/extracted text `<= 32 KiB`, fetched HTML page `<= 2 MiB`, AI completion response `<= 512 KiB`.

---

## 4. Data Model and Storage

Data is persisted in SQLite (default `backend/data/recipes.db`, or `:memory:` for E2E/unit tests) with `PRAGMA foreign_keys = ON` and `db.SetMaxOpenConns(1)`.

### Schema

```sql
CREATE TABLE IF NOT EXISTS recipes (
  recipe_id INTEGER PRIMARY KEY AUTOINCREMENT,
  account_id INTEGER NOT NULL DEFAULT 0,
  name TEXT NOT NULL,
  ingredients TEXT NOT NULL DEFAULT '[]',
  instructions TEXT NOT NULL DEFAULT '[]',
  category TEXT NOT NULL DEFAULT '',
  tags TEXT NOT NULL DEFAULT '',
  dietary TEXT NOT NULL DEFAULT '',
  description TEXT NOT NULL DEFAULT '',
  prep_time_minutes INTEGER CHECK (
    prep_time_minutes IS NULL OR (typeof(prep_time_minutes) = 'integer' AND prep_time_minutes >= 0)
  ),
  difficulty TEXT NOT NULL DEFAULT '' CHECK (
    difficulty IN ('', 'easy', 'medium', 'hard')
  )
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
  completed INTEGER NOT NULL DEFAULT 0 CHECK (completed IN (0, 1)),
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

CREATE TABLE IF NOT EXISTS schema_migrations (version INTEGER PRIMARY KEY);
```

- Schema migrations tracked in `schema_migrations` (`1`: legacy recipe ingredients import, `3`: recipe metadata columns, `4`: account-scoped `UNIQUE`/`PRIMARY KEY` table rebuilds, `5`: `meals.completed` column) alongside legacy `pantry_items` column migrations.
- `recipes.ingredients` and `recipes.instructions` store JSON string arrays; `recipe_ingredients` stores parsed/structured ingredient links (`quantity`, `unit`) synchronized on recipe writes.
- Guest tokens follow the same storage and cookie rules in `guest_sessions`, with a one-year expiration. Guest data uses the negative guest ID as its account scope. Scope zero is reserved for historical shared rows and is inaccessible through the API.
- Account session tokens are random 32-byte URL-safe strings stored as SHA-256 hex digests in `account_sessions` with a 7-day expiration (`meal_planner_session` cookie, `Path=/api`, `HttpOnly`, `SameSite=Strict`).
- AI provider API keys are encrypted with AES-256-GCM (`MEAL_PLANNER_AI_ENCRYPTION_KEY`) using additional authenticated data `recipe-import:<account_id>:<hostname>`.

---

## 5. Testing and CI

- **Backend (`backend/*_test.go`):** 15 test files covering accounts, sessions, AI settings encryption & SSRF protection, recipe CRUD/validation/metadata/import/search/filtering, ingredient line parsing, pantry CRUD, grocery list generation & transfer, calendar CRUD, meal completion, and SQLite migrations/constraints. Run via `cd backend && go test ./...` (~81.9% statement coverage).
- **Frontend Build:** Validated via `cd frontend && npm run build` (`vite build`).
- **End-to-End (`frontend/e2e/*.spec.js`):** 5 Playwright test specs (8 tests total) covering `accounts`, `calendar`, `inventory` (grocery + pantry transfer), `recipe-import`, and `recipes` (labels/filters, CRUD/scaling, missing-to-grocery) against Vite (`:15173`) and Go (`:18080`, `:memory:` SQLite). Run via `cd frontend && npm run test:e2e`.
- **CI (`.github/workflows/ci.yml`):** GitHub Actions runs `build-frontend`, `test`, and `e2e` jobs on pushes and pull requests to `main`, uploading Playwright failure traces on error.

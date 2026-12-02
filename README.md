# Meal Planner

Meal Planner is a full-stack recipe management, meal scheduling, pantry inventory, and grocery planning application with a Vite-powered JavaScript frontend and a Go HTTP API backed by SQLite persistence.

## Prerequisites

- [Go 1.22+](https://go.dev/dl/) to run the backend
- [Node.js 18+](https://nodejs.org/) & npm to run the frontend

## Project structure

- `frontend/` — Browser application (`index.html`), Vite config (`vite.config.js`), Playwright config (`playwright.config.js`), `src/` (`controller.js`, `view.js`, `style.css`), and `e2e/` browser tests.
- `backend/` — Go HTTP API (`handlers.go`, `grocery_handlers.go`, `pantry_handlers.go`, `recipe_import_handlers.go`, `ai_settings.go`, `account.go`, `meal_completion.go`), domain models/parsers (`recipes.go`, `ingredient_lines.go`, `recipe_import.go`, `import_http.go`), SQLite repository (`store.go`, `inventory.go`, `grocery.go`), and unit/integration tests (`*_test.go`).
- `.github/workflows/ci.yml` — GitHub Actions CI running the frontend production build, Go backend test suite, and Playwright E2E tests.
- `REQUIREMENTS.md` — Functional and non-functional requirements for the implemented system.
- `SPECIFICATIONS.md` — Technical architecture, API specification, SQLite schema, and test/CI details.
- `CRC-Diagram.png` & `ER-Diagram.png` — Design diagrams.

## Implemented capabilities

- **Meal Calendar**: 7-day Week view and Month grid view; assign, replace, move/reschedule, and remove `breakfast`, `lunch`, and `dinner` meals; receive pantry availability notices; mark meals as cooked/completed with automatic pantry deduction.
- **Recipes & Discovery**: Create, view, edit, and delete recipes with structured ingredients (or imported ingredient lines), step-by-step instructions, description, prep time, difficulty, category, tags, and dietary labels; scale servings (`0.5x`, `1x`, `2x`, `4x`, or custom steps); search by keyword or comma-separated ranked ingredients; filter by category, tag, dietary label, difficulty, prep time, and pantry-only availability.
- **Recipe Import**: Preview and edit recipe drafts imported from public webpage URLs (Schema.org JSON-LD or AI fallback), pasted/uploaded JSON, or pasted recipe text before saving.
- **Pantry Inventory**: Add ingredients (with catalog autocomplete and add-to-existing vs. overwrite options), increment/decrement/edit quantities and units, mark items out of stock, search, and filter (`All`, `In Stock`, `Out of Stock`).
- **Grocery List**: Add, search, filter (`All`, `To Buy`, `Purchased`), check off, and remove items; clear purchased items; auto-generate missing ingredient lists from selected recipes or the upcoming 7 days (comparing against pantry with unit conversion); transfer purchased items directly into pantry stock.
- **Accounts & AI Settings**: Register, sign in/out, and update profile name, password, typical servings, dietary preferences, and dietary restrictions with per-account data isolation and encrypted per-account AI provider settings.

## Run the backend

```sh
cd backend
go run .
```

The API listens on `http://localhost:8080`. SQLite automatically creates and initializes its database at `data/recipes.db` relative to the backend working directory.

Override the local defaults with `--port` and `--database`:

```sh
go run . --port 9000 --database ./data/local.db
```

## Run the frontend

```sh
cd frontend
npm install
npm run dev
```

Open `http://localhost:5173` in your browser. All `/api` requests are automatically proxied to the Go backend (`http://localhost:8080`, overridable with `MEAL_PLANNER_API_TARGET`).

To create an optimized production build:

```sh
cd frontend
npm run build
```

## Guest sessions

The browser automatically starts a private guest session when needed. Guest data
belongs to that browser's session for one year. Signing in switches to the account's
data. Signing out returns to the browser's guest session or starts one. Clearing
cookies removes access to that guest session. Legacy shared guest rows are retained
in SQLite but are no longer exposed through the API because they have no known owner.

## Import recipes

Open **Recipes → Import Recipe** and choose a webpage URL, a JSON paste or `.json` file, or pasted recipe text. Review and edit the draft in the recipe editor, then select **Save Recipe** to add it to your collection.

Native Recipe JSON, Schema.org Recipe JSON, and pages with Schema.org Recipe JSON-LD work without an AI provider. Pasted recipe text and webpages without usable JSON-LD require a signed-in account with an OpenAI-compatible provider. Add the provider's public HTTPS base URL (including any prefix such as `/v1`), model name, and optional API key in **Account & Preferences → AI Provider Settings**. Save the settings before testing the connection. AI imports send the recipe text to that provider. A blank key field keeps your saved key when the Base URL stays the same. Changing the Base URL clears the old key. Enter a new key on the same save to configure the new provider, or select **Delete Key** to remove it.

### AI key storage and production HTTPS

Generate a 32-byte server encryption secret encoded in standard Base64 with `openssl rand -base64 32`. Store it in your deployment's secret manager and inject it into the **Go backend environment** as `MEAL_PLANNER_AI_ENCRYPTION_KEY`. Keep it stable across restarts and backend instances that share the SQLite database. Replacing the deployment secret requires users to replace their saved provider keys. If the secret is absent or invalid, the API rejects new keys and cannot use existing keys. Imports that need no provider key remain available.

Serve the app over HTTPS in production and route same-origin `/api` requests directly to the Go API over HTTPS. The backend supports `-tls-cert /path/to/fullchain.pem -tls-key /path/to/privkey.pem` for TLS. If a same-host reverse proxy terminates TLS, set `MEAL_PLANNER_TRUST_LOOPBACK_PROXY=true` on the backend. Configure the proxy to overwrite `X-Forwarded-Proto` with the actual client protocol and connect to the Go API over loopback. The API trusts this header only from loopback peers with the setting enabled.

Registration and sign-in share a limit of 15 requests per connection IP and 90 per server in a one-minute window. A reverse proxy shares its connection IP across users. General API request bodies are capped at 1 MiB, and import and provider settings apply their own smaller limits.

For local development with a loopback provider such as llama-swap, set `MEAL_PLANNER_LOCAL_AI_BASE_URL=http://localhost:8080/v1` on the backend before starting it. Configure the same Base URL in Account Settings. Run the Go API on a different port, for example `go run . -port 18080`, and point Vite at it with `MEAL_PLANNER_API_TARGET=http://localhost:18080 npm run dev`. The exception allows only that exact provider URL. Webpage import still requires a public destination.

Keep request bodies out of production access logs. The frontend sends provider keys only in the save request and settings responses report whether a key exists.

## Run tests

### Backend tests
```sh
cd backend
go test ./...
```

### Frontend build verification
```sh
cd frontend
npm run build
```

### Browser end-to-end tests

With Node.js and Go installed, run:

```sh
cd frontend
npm ci
npx playwright install chromium
npm run test:e2e
```

Playwright starts Vite on port 15173 and the Go API on port 18080 with in-memory SQLite. The CI workflow installs Chromium and its Linux dependencies and uploads Playwright traces when a test fails.

## API endpoints

### Recipes & Import
| Method | Endpoint | Description |
|---|---|---|
| GET | `/api/recipes` | List recipes in the current session; supports `difficulty`, `min_prep_time_minutes`, `max_prep_time_minutes`, `pantry_only`, `ingredients`, and `rank` filters |
| GET | `/api/recipes/search?q={query}` | Search recipes by keyword and optional filter query parameters |
| POST | `/api/recipes` | Create a recipe |
| PUT | `/api/recipes/{id}` | Update an existing recipe |
| DELETE | `/api/recipes/{id}` | Delete a recipe |
| GET | `/api/recipes/{id}/ingredients` | List structured ingredient links for a recipe |
| PUT | `/api/recipes/{id}/ingredients` | Replace structured ingredient links for a recipe |
| POST | `/api/recipes/import` | Preview a draft using `{"source":"url","url":"…"}`, `{"source":"json","json":{…}}`, or `{"source":"text","text":"…"}` |

### Calendar & Meal Completion
| Method | Endpoint | Description |
|---|---|---|
| GET | `/api/calendar?start=YYYY-MM-DD&days=7` | Get calendar days (`1–31`) and assigned meals |
| POST | `/api/calendar/meals` | Assign or replace a meal (`date`, `meal_type`, `recipe_id`) with pantry availability notice |
| DELETE | `/api/calendar/meals?date=YYYY-MM-DD&meal_type=breakfast` | Remove a meal assignment |
| POST | `/api/calendar/meals/reschedule` | Move a meal atomically using its ID, recipe ID, and source and destination slots. If a destination is occupied, a 409 response identifies the slot to confirm in `replace`. |
| POST | `/api/calendar/meals/complete` | Mark a meal completed (`meal_id`) and deduct ingredients from pantry |

### Ingredients, Pantry & Grocery List
| Method | Endpoint | Description |
|---|---|---|
| GET | `/api/ingredients` | List account-scoped ingredients |
| POST | `/api/ingredients` | Create an ingredient |
| DELETE | `/api/ingredients/{id}` | Delete an unused ingredient (`409` if referenced) |
| GET | `/api/pantry-items` | List pantry items (alias: `/api/pantry`) |
| POST | `/api/pantry-items` | Add to pantry stock using validated units (alias: `/api/pantry`) |
| PUT | `/api/pantry-items` | Upsert a pantry item quantity and unit |
| PUT | `/api/pantry-items/{id}` | Update quantity and unit for a pantry ingredient (alias: `/api/pantry/{id}`) |
| DELETE | `/api/pantry-items/{id}` | Delete a pantry item (alias: `/api/pantry/{id}`) |
| GET | `/api/grocery-list` | List grocery items (alias: `/api/grocery`) |
| POST | `/api/grocery-list` | Add or merge an unpurchased grocery item (alias: `/api/grocery`) |
| PUT | `/api/grocery-list/{id}` | Update a grocery item (name, quantity, unit, purchased status) |
| DELETE | `/api/grocery-list/{id}` | Delete a grocery item (alias: `/api/grocery/{id}`) |
| POST | `/api/grocery-list/generate` | Preview or add the shortages for `recipe_ids`. Accepts optional `scale` and `estimate_missing`. When estimating, a missing quantity defaults to one and a missing unit defaults to `each` if no quantity or unit can be recovered from the recipe. |
| POST | `/api/grocery-list/{id}/transfer` | Transfer a purchased grocery item into pantry stock and remove it from the grocery list |

### Accounts & AI Provider Settings
| Method | Endpoint | Description |
|---|---|---|
| POST | `/api/guest-session` | Establish a private guest cookie before writing without an account |
| POST | `/api/accounts` | Register with `name`, `password`, `dietary_preferences`, `dietary_restrictions`, and `typical_servings`; signs in on success |
| POST | `/api/accounts/login` | Sign in with `name` and `password` |
| POST | `/api/accounts/logout` | Sign out and invalidate the current session |
| GET | `/api/account` | Get the signed-in user's profile |
| PUT | `/api/account` | Update the signed-in user's profile; `password` is optional |
| GET | `/api/account/ai-settings` | Read the signed-in user's public provider settings |
| PUT | `/api/account/ai-settings` | Save `base_url` and `model`, optionally replace `api_key` or send `delete_api_key: true` |
| DELETE | `/api/account/ai-settings` | Remove the signed-in user's provider configuration and key |
| POST | `/api/account/ai-settings/test` | Test the signed-in user's saved provider connection |

# Meal Planner

Meal Planner is a lightweight recipe and meal scheduling app with a modern JavaScript frontend powered by Vite and a Go API backend with SQLite persistence.

## Prerequisites

- [Go 1.22+](https://go.dev/dl/) to run the backend
- [Node.js 18+](https://nodejs.org/) & npm to run the frontend

## Project structure

- `frontend/` contains the browser application (HTML, Vite configuration, and `src/` for CSS & JavaScript).
- `backend/` contains the Go HTTP API, SQLite repository, and unit/integration tests.
- `REQUIREMENTS.md` contains the MVP requirements and functional scope.
- `SPECIFICATIONS.md` contains the technical specification and data models.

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

Open `http://localhost:5173` in your browser. All `/api` requests are automatically proxied to the Go backend (`http://localhost:8080`).

To create an optimized production build:

```sh
cd frontend
npm run build
```

## Import recipes

Open **Recipes → Import Recipe** and choose a webpage URL, a JSON paste or
`.json` file, or pasted recipe text. Review and edit the draft in the recipe
editor, then select **Save Recipe** to add it to your collection.

Native Recipe JSON, Schema.org Recipe JSON, and pages with Schema.org Recipe
JSON-LD work without an AI provider. Pasted recipe text and webpages without
usable JSON-LD require a signed-in account with an OpenAI-compatible provider.
Add the provider's public HTTPS base URL (including any prefix such as `/v1`),
model name, and optional API key in **Account & Preferences → AI Provider
Settings**. Save the settings before testing the connection. AI imports send
the recipe text to that provider. A blank key field keeps your saved key.
Enter a new key to replace it or select **Delete Key** to remove it. A saved
key can only be used with the hostname it was saved for.

### AI key storage and production HTTPS

Generate a 32-byte server encryption secret encoded in standard Base64 with
`openssl rand -base64 32`. Store it in your deployment's secret manager and
inject it into the **Go backend environment** as
`MEAL_PLANNER_AI_ENCRYPTION_KEY`. Keep it stable across restarts and backend
instances that share the SQLite database. Replacing the deployment secret
requires users to replace their saved provider keys. If the secret is absent
or invalid, the API rejects new keys and cannot use existing keys. Imports
that need no provider key remain available.

Serve the app over HTTPS in production and route same-origin `/api` requests
directly to the Go API over HTTPS. The backend supports
`-tls-cert /path/to/fullchain.pem -tls-key /path/to/privkey.pem` for TLS.
Keep request bodies out of production access logs. The frontend sends provider
keys only in the save request and settings responses report whether a key exists.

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

Playwright starts Vite on port 15173 and the Go API on port 18080 with in-memory
SQLite. The CI workflow installs Chromium and its Linux dependencies and
uploads Playwright traces when a test fails.

## API endpoints

| Method | Endpoint | Description |
|---|---|---|
| GET | `/api/recipes` | List all recipes |
| GET | `/api/recipes/search?q={query}` | Search recipes by name or ingredient keyword |
| POST | `/api/recipes` | Create a recipe |
| PUT | `/api/recipes/{id}` | Update an existing recipe |
| DELETE | `/api/recipes/{id}` | Delete a recipe |
| GET | `/api/calendar?start=YYYY-MM-DD&days=7` | Get calendar days and assigned meals |
| POST | `/api/calendar/meals` | Assign or replace a meal (`date`, `meal_type`, `recipe_id`) |
| DELETE | `/api/calendar/meals?date=YYYY-MM-DD&meal_type=breakfast` | Remove a meal assignment |
| POST | `/api/accounts` | Register with `name`, `password`, `dietary_preferences`, `dietary_restrictions`, and `typical_servings`; signs in on success |
| POST | `/api/accounts/login` | Sign in with `name` and `password` |
| POST | `/api/accounts/logout` | Sign out and invalidate the current session |
| GET | `/api/account` | Get the signed-in user's profile |
| PUT | `/api/account` | Update the signed-in user's profile; `password` is optional |
| POST | `/api/recipes/import` | Preview a draft using `{"source":"url","url":"…"}`, `{"source":"json","json":{…}}`, or `{"source":"text","text":"…"}` |
| GET | `/api/account/ai-settings` | Read the signed-in user's public provider settings |
| PUT | `/api/account/ai-settings` | Save `base_url` and `model`, optionally replace `api_key` or send `delete_api_key: true` |
| DELETE | `/api/account/ai-settings` | Remove the signed-in user's provider configuration and key |
| POST | `/api/account/ai-settings/test` | Test the signed-in user's saved provider connection |

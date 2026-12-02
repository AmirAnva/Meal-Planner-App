# Meal Planner — Requirements

## 1. Overview

Meal Planner is a full-stack web application that helps users organize and import recipes, discover meals based on keywords, metadata, or available pantry ingredients, schedule meals across weekly and monthly calendars, track pantry inventory, and generate or manage grocery lists.

---

## 2. Functional Requirements (Implemented)

### Recipe Management
- **R1 (Create & Save):** Users can create and save recipes with a required name, structured ingredients (name, positive quantity, and unit) or imported ingredient text lines, step-by-step instructions, and optional metadata (`description`, `prep_time_minutes`, `difficulty`, `category`, `tags`, `dietary`).
- **R2 (View & Scale):** Users can browse saved recipes in a card grid and open a detail modal displaying full ingredients, instructions, and metadata, with interactive serving scaling (`0.5x`, `1x`, `2x`, `4x`, and `0.5x` increment/decrement steppers clamped between `0.25x` and `20x`).
- **R3 (Edit):** Users can edit existing recipe fields, metadata, structured or text-line ingredients, and instructions, and persist updates.
- **R4 (Delete):** Users can delete a recipe after confirmation, automatically cascading removal to any scheduled calendar meal assignments that reference it.
- **R5 (Import):** Users can preview and edit recipe drafts before saving from:
  - Public webpage URLs (extracting Schema.org `Recipe` JSON-LD directly, or falling back to the signed-in user's configured AI provider).
  - Pasted recipe JSON or uploaded `.json` files (supporting native recipe JSON and Schema.org `Recipe` / `@graph` payloads).
  - Raw recipe text (using the signed-in user's configured AI provider).

### Recipe Discovery & Filtering
- **R6 (Keyword Search):** Users can search recipes in real time by keyword across recipe names, ingredients, instructions, categories, tags, and dietary labels.
- **R7 (Ranked Ingredient Search):** Users can search by comma-separated ingredient names to find and rank recipes by the number of matched ingredients (`matched_ingredients` / `searched_ingredients`), using Unicode-normalized case folding.
- **R8 (Metadata & Pantry Filtering):** Users can filter recipes by `category`, `tag`, `dietary` label, `difficulty` (`easy`, `medium`, `hard`), preparation time range (`0–15`, `15–30`, `30–60`, `60+` minutes), and `pantry_only` (showing only recipes whose ingredients are all stocked in the user's pantry with `quantity > 0`).

### Meal Planning & Calendar
- **R9 (Multi-Day Views):** Users can view and navigate a 7-day Week schedule (default view) and a full Month grid, with controls to step forward/backward and jump to today.
- **R10 (Assign, Replace & Remove Meals):** Users can assign recipes to `breakfast`, `lunch`, or `dinner` slots for any calendar date, replace existing slot assignments, and remove meals after confirmation.
- **R11 (Reschedule Meals):** Users can move an uncompleted meal to another date and meal slot (confirming before overwriting an occupied, uncompleted target slot).
- **R12 (Pantry Availability & Meal Completion):** Assigning or moving a meal surfaces a pantry availability notice if recipe ingredients are missing, insufficient, unmeasured, or use incompatible units. Users can mark planned meals as cooked/completed in the week view, which deducts required ingredient quantities from pantry stock once per meal.

### Pantry Inventory Management
- **R13 (Pantry CRUD & Stock Adjustment):** Users can add pantry ingredients (with autocomplete from the saved ingredient catalog and an option to add to existing stock or overwrite), edit ingredient quantity and unit, adjust quantities with `+/-` steppers, and mark items out of stock (quantity `0`).
- **R14 (Pantry Search & Filtering):** Users can search pantry items by name and filter by `All`, `In Stock`, or `Out of Stock`, with live summary counts.

### Grocery List & Pantry Integration
- **R15 (Grocery CRUD & Status Tracking):** Users can add grocery items (name, optional quantity and unit; unpurchased items with matching ingredient/name and compatible units merge automatically), search by name, filter by `All`, `To Buy`, or `Purchased`, toggle purchased state, delete individual items after confirmation, and clear all purchased items.
- **R16 (Auto-Generate from Recipes or Meal Plan):** Users can generate ingredient requirements from selected recipes (with per-recipe multipliers `1–20`), from the scaled recipe detail view, or from uncompleted meals in the upcoming 7 days. The system compares required quantities against pantry stock using unit conversion (`mass`, `volume`, `count`), previews status (`available`, `insufficient`, `missing`, `incomparable`), and adds missing quantities in a single transaction. The server combines measured and estimated requirements before comparing them with pantry stock.
- **R17 (Transfer Purchased Items to Pantry):** Users can transfer purchased grocery items into pantry stock in one action, converting compatible units and deleting transferred items from the grocery list while retaining items on unit conflicts.

### Accounts, Preferences & AI Settings
- **R18 (Authentication & Profile):** Users can register and sign in with a unique case-insensitive username and a password (`8–72` bytes), sign out, and update their profile name, optional password, typical servings (`1–20`), dietary preferences, and dietary restrictions.
- **R19 (Per-Account Data Isolation):** Authenticated users have isolated recipes, ingredients, calendar days/meals, pantry items, grocery items, and AI provider settings; each browser guest session has its own recipe, ingredient, calendar, pantry, and grocery data.
- **R20 (AI Provider Settings):** Signed-in users can configure, save, test, and delete an OpenAI-compatible provider base URL, model name, and optional encrypted API key for AI-assisted recipe imports.

---

## 3. Non-Functional Requirements

- **NFR1 (Persistence & Integrity):** All application data persists across sessions and restarts in SQLite with `PRAGMA foreign_keys = ON`, schema migrations, and atomic database transactions for multi-step updates (meal rescheduling and completion, grocery generation and transfer, and recipe-ingredient synchronization).
- **NFR2 (Security & Privacy):** Passwords are hashed with `bcrypt`; sessions use `HttpOnly`, `SameSite=Strict` cookies backed by SHA-256-hashed tokens (7 days for accounts and one year for guests); AI API keys are encrypted at rest using AES-256-GCM (`MEAL_PLANNER_AI_ENCRYPTION_KEY`) bound to account and provider host; registration and sign-in are rate-limited; API request bodies and server read times are bounded; outbound URL fetches and AI requests enforce SSRF protections (public HTTPS/HTTP validation, private/loopback IP blocking, DNS pinning, and bounded response sizes).
- **NFR3 (Concurrency & Race Safety):** Frontend calendar, recipe search, pantry, and grocery updates use `AbortController`, monotonically increasing request/version IDs, and in-flight guards to prevent stale responses or duplicate submissions, rolling back optimistic UI updates on API failure.
- **NFR4 (Automated Verification):** Core backend logic and HTTP endpoints are verified via Go unit/integration tests (`go test ./...`), frontend bundling via Vite (`npm run build`), and end-to-end user flows via Playwright (`npm run test:e2e`) in CI.

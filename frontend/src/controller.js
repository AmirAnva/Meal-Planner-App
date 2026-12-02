// ── controller.js — Event handlers & API calls (Controller layer) ─

import * as View from './view.js';

// ── State ─────────────────────────────────────────────────────────
let recipes             = [];
let currentYear         = new Date().getFullYear();
let currentMonth        = new Date().getMonth() + 1; // 1-12
let selectedDate        = '';
let monthMealsByDate    = {};
let activeMealType      = '';
let searchRequestId     = 0;
let mealSearchRequestId = 0;
let calendarRequestId   = 0;
let calendarAbortController = null;
let isSavingMeal        = false;
let isRemovingMeal      = false;

// Grocery State
let groceryItems        = [];
let groceryFilter       = 'all';
let grocerySearchQuery  = '';
const groceryItemUpdateVersions = new Map();

// Pantry State
let pantryItems         = [];
let ingredientsList     = [];
let pantryFilter        = 'all';
let pantrySearchQuery   = '';
let pantryLoadRequestId = 0;
const pantryItemUpdateVersions = new Map();
const pantryInFlightIds = new Set();
let isSavingPantry      = false;

// Calendar Week & Reschedule / Generate Grocery State
let calendarMode        = 'week';
let weekStartDate       = '';
let isReschedulingMeal  = false;
let isGeneratingGrocery = false;

// Account State
let currentAccount        = null;
let accountSessionVersion = 0;
let isAuthenticating      = false;
let isSavingProfile       = false;
let isLoggingOut          = false;

// ── API helper ────────────────────────────────────────────────────
let guestSessionReady;
async function apiFetch(path, options = {}) {
  if (!guestSessionReady) {
    guestSessionReady = fetch('/api/guest-session', { method: 'POST' })
      .then(response => {
        if (!response.ok) throw new Error('Could not start a session.');
      })
      .catch(error => {
        guestSessionReady = null;
        throw error;
      });
  }
  await guestSessionReady;
  const res = await fetch(path, options);
  if (!res.ok) {
    const body = await res.json().catch(() => ({}));
    throw Object.assign(new Error(body.error || `HTTP ${res.status}`), { status: res.status, body });
  }
  if (res.status === 204) return null;
  return res.json();
}

function formatDateString(year, month, day) {
  const y = String(year);
  const m = String(month).padStart(2, '0');
  const d = String(day).padStart(2, '0');
  return `${y}-${m}-${d}`;
}

function getTodayDateString() {
  const d = new Date();
  return formatDateString(d.getFullYear(), d.getMonth() + 1, d.getDate());
}

selectedDate = getTodayDateString();
weekStartDate = selectedDate;

function addDaysToDateString(dateStr, deltaDays) {
  const [y, m, d] = dateStr.split('-').map(Number);
  const dt = new Date(y, m - 1, d + deltaDays);
  return formatDateString(dt.getFullYear(), dt.getMonth() + 1, dt.getDate());
}

// ── Load recipes ──────────────────────────────────────────────────
async function loadRecipes() {
  try {
    const data = await apiFetch('/api/recipes');
    recipes = Array.isArray(data) ? data : (data && Array.isArray(data.recipes) ? data.recipes : []);
    await applyRecipeSearchAndFilters();
  } catch (err) {
    View.showToast('Could not load recipes: ' + err.message);
  }
}

// ── Load calendar ─────────────────────────────────────────────────
async function loadCalendar(year = currentYear, month = currentMonth) {
  const requestId = ++calendarRequestId;

  if (calendarAbortController) {
    calendarAbortController.abort();
  }
  calendarAbortController = new AbortController();
  const { signal } = calendarAbortController;

  currentYear = year;
  currentMonth = month;

  try {
    const startDate = calendarMode === 'week'
      ? weekStartDate
      : formatDateString(year, month, 1);
    const daysCount = calendarMode === 'week'
      ? 7
      : new Date(year, month, 0).getDate();

    const data = await apiFetch(`/api/calendar?start=${startDate}&days=${daysCount}`, { signal });

    if (requestId !== calendarRequestId) return false;

    monthMealsByDate = {};
    if (data && Array.isArray(data.days)) {
      data.days.forEach(day => {
        const mealsMap = {};
        if (Array.isArray(day.meals)) {
          day.meals.forEach(m => {
            mealsMap[m.meal_type] = m;
          });
        }
        monthMealsByDate[day.date] = mealsMap;
      });
    }

    if (calendarMode === 'week') {
      View.renderWeekGrid({
        startDateStr: weekStartDate,
        mealsByDate: monthMealsByDate,
      });
    } else {
      View.renderMonthGrid({
        year,
        month,
        selectedDate,
        monthMealsByDate,
      });
    }

    const selectedDayMeals = monthMealsByDate[selectedDate] || {};
    View.renderCalendar(selectedDayMeals);
    return true;
  } catch (err) {
    if (err.name === 'AbortError' || requestId !== calendarRequestId) return false;
    View.showToast('Could not load calendar: ' + err.message);
    return false;
  }
}

// ── Submit add or edit ────────────────────────────────────────────
async function submitRecipe(e) {
  e.preventDefault();

  try {
    const { editId, payload } = View.readRecipeForm();
    if (editId) {
      // Edit existing recipe
      const updated = await apiFetch(`/api/recipes/${editId}`, {
        method: 'PUT',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify(payload),
      });
      recipes = recipes.map(r => r.id === updated.id ? updated : r);
      View.closeModal();
      await applyRecipeSearchAndFilters();
      loadCalendar();
      View.showToast(`"${updated.name}" updated!`);
    } else {
      // Create new recipe
      const created = await apiFetch('/api/recipes', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify(payload),
      });
      recipes.push(created);
      View.closeModal();
      await applyRecipeSearchAndFilters();
      View.showToast(`"${created.name}" added!`);
    }
  } catch (err) {
    View.showToast('Could not save recipe: ' + err.message);
  }
}

// ── Remove recipe ─────────────────────────────────────────────────
async function removeRecipe(id) {
  const recipe = recipes.find(r => r.id === Number(id));
  const card = document.getElementById(`card-${id}`);
  const cardName = card?.querySelector('.card-name')?.textContent?.trim();
  const recipeName = (recipe && recipe.name) || cardName;
  const message = recipeName
    ? `Are you sure you want to remove "${recipeName}"?`
    : 'Are you sure you want to remove this recipe?';

  if (!window.confirm(message)) return;

  if (!View.animateRecipeRemoval(id)) return;

  try {
    await apiFetch(`/api/recipes/${id}`, { method: 'DELETE' });
    setTimeout(() => {
      recipes = recipes.filter(r => r.id !== Number(id));
      applyRecipeSearchAndFilters();
      loadCalendar();
      View.showToast('Recipe removed.');
    }, 200);
  } catch (err) {
    View.restoreRecipeCard(id);
    View.showToast('Could not remove recipe: ' + err.message);
  }
}

// ── Edit button from detail modal ─────────────────────────────────
async function editFromDetail() {
  const id = View.getDetailRecipeId();
  View.closeDetailModal();
  await openStructuredEdit(id);
}

// ── Search & Filter in Recipes ────────────────────────────────────
async function applyRecipeSearchAndFilters() {
  const query = (document.getElementById('search-input')?.value || '').trim();
  const difficulty = document.getElementById('recipe-difficulty-filter')?.value || '';
  const prepRange = View.getPrepTimeRange(document.getElementById('recipe-prep-filter')?.value || '');
  const pantryOnly = document.getElementById("recipe-pantry-filter")?.checked || false;
  const requestId = ++searchRequestId;

  if (!query && !difficulty && !prepRange && !pantryOnly) {
    refreshRecipeFilters();
    View.render(recipes);
    return;
  }

  const params = new URLSearchParams();
  const ranked = query.includes(',');
  if (ranked) { params.set('ingredients', query); params.set('rank', 'true'); }
  else if (query) params.set('q', query);
  if (pantryOnly) params.set('pantry_only', 'true');
  if (difficulty) params.set('difficulty', difficulty);
  if (prepRange) {
    if (prepRange.min !== null) params.set('min_prep_time_minutes', String(prepRange.min));
    if (prepRange.max !== null) params.set('max_prep_time_minutes', String(prepRange.max));
  }

  const endpoint = query && !ranked
    ? `/api/recipes/search?${params.toString()}`
    : `/api/recipes?${params.toString()}`;

  try {
    const data = await apiFetch(endpoint);
    if (requestId !== searchRequestId) return;
    const results = Array.isArray(data) ? data : (data && Array.isArray(data.recipes) ? data.recipes : []);
    refreshRecipeFilters();
    View.render(results);
  } catch (err) {
    if (requestId !== searchRequestId) return;
    View.showToast('Could not filter recipes: ' + err.message);
  }
}

async function handleSearch() {
  await applyRecipeSearchAndFilters();
}

// ── Page navigation ───────────────────────────────────────────────
function navigateTo(page) {
  const isRecipes = page === 'recipes';
  const isCalendar = page === 'calendar';
  const isGrocery = page === 'grocery';
  const isPantry = page === 'pantry';

  const recipesView = document.getElementById('recipes-view');
  if (recipesView) recipesView.style.display = isRecipes ? 'block' : 'none';

  const calendarView = document.getElementById('calendar-view');
  if (calendarView) calendarView.style.display = isCalendar ? 'block' : 'none';

  const groceryView = document.getElementById('grocery-view');
  if (groceryView) groceryView.style.display = isGrocery ? 'block' : 'none';

  const pantryView = document.getElementById('pantry-view');
  if (pantryView) pantryView.style.display = isPantry ? 'block' : 'none';

  document.querySelectorAll('.nav-item').forEach(link => {
    link.classList.toggle(
      'active',
      link.dataset.page === page ||
      (isRecipes && link.id === 'recipes-nav') ||
      (isCalendar && link.id === 'calendar-nav') ||
      (isGrocery && link.id === 'grocery-nav') ||
      (isPantry && link.id === 'pantry-nav')
    );
  });

  if (isCalendar) {
    loadCalendar(currentYear, currentMonth);
  } else if (isGrocery) {
    loadGroceryItems();
  } else if (isPantry) {
    loadPantryItems();
  }

  window.scrollTo(0, 0);
}

function showCalendar() {
  navigateTo('calendar');
}

function showRecipes() {
  navigateTo('recipes');
}

function showGrocery() {
  navigateTo('grocery');
}

function showPantry() {
  navigateTo('pantry');
}

// ── Pantry Inventory Controller ───────────────────────────────────
async function loadIngredientsCatalog() {
  try {
    const data = await apiFetch('/api/ingredients');
    ingredientsList = Array.isArray(data) ? data : [];
    View.renderIngredientDatalist(ingredientsList);
  } catch (_) {
    // Non-fatal: autocomplete catalog can remain empty if request fails
  }
}

async function loadPantryItems() {
  const reqId = ++pantryLoadRequestId;
  try {
    const [pantryData] = await Promise.all([
      apiFetch('/api/pantry-items'),
      loadIngredientsCatalog(),
    ]);
    if (reqId !== pantryLoadRequestId) return;

    const incoming = Array.isArray(pantryData) ? pantryData : [];
    // Preserve any optimistic updates that are still in-flight
    pantryItems = incoming.map(serverItem => {
      const id = Number(serverItem.ingredient_id);
      if (pantryInFlightIds.has(id)) {
        const localItem = pantryItems.find(it => Number(it.ingredient_id) === id);
        if (localItem) return localItem;
      }
      return serverItem;
    });
    View.renderPantryList(pantryItems, pantryFilter, pantrySearchQuery);
  } catch (err) {
    if (reqId === pantryLoadRequestId) {
      View.showToast('Could not load pantry: ' + err.message);
    }
  }
}

async function openPantryModal() {
  if (ingredientsList.length === 0 || pantryItems.length === 0) {
    await loadPantryItems();
  }
  View.openPantryModal();
}

function handlePantryNameInput(val) {
  const editId = document.getElementById('p-ingredient-id')?.value?.trim();
  if (editId) {
    View.renderPantryExistingNotice(null);
    return;
  }
  const normalized = (val || '').trim().toLowerCase();
  if (!normalized) {
    View.renderPantryExistingNotice(null);
    return;
  }
  const existing = pantryItems.find(it => ((it.ingredient && it.ingredient.name) || '').trim().toLowerCase() === normalized);
  View.renderPantryExistingNotice(existing || null);
}

async function resolveIngredientId(name) {
  const normalized = name.trim().toLowerCase();
  const existing = ingredientsList.find(ing => (ing.name || '').trim().toLowerCase() === normalized);
  if (existing) return existing.id;

  try {
    const created = await apiFetch('/api/ingredients', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ name: name.trim() }),
    });
    ingredientsList.push(created);
    View.renderIngredientDatalist(ingredientsList);
    return created.id;
  } catch (err) {
    // Handle race/case-insensitive collision by refreshing catalog once
    await loadIngredientsCatalog();
    const matched = ingredientsList.find(ing => (ing.name || '').trim().toLowerCase() === normalized);
    if (matched) return matched.id;
    throw err;
  }
}

async function submitPantryItem(e) {
  e.preventDefault();
  if (isSavingPantry) return;

  const { ingredientId, name, quantity, unit, addToExisting } = View.readPantryForm();
  if (!name) {
    View.showToast('Ingredient name is required');
    return;
  }
  if (name.length > 120) {
    View.showToast('Ingredient name must be 120 characters or less');
    return;
  }
  if (unit && unit.length > 30) {
    View.showToast('Unit must be 30 characters or less');
    return;
  }
  if (!Number.isFinite(quantity) || quantity < 0) {
    View.showToast('Quantity must be a valid non-negative number');
    return;
  }

  isSavingPantry = true;
  try {
    const isEditing = Boolean(ingredientId && Number.isInteger(ingredientId) && ingredientId > 0);
    const resolvedId = isEditing ? ingredientId : await resolveIngredientId(name);

    let finalQty = Number(quantity);
    let finalUnit = unit || null;

    if (!isEditing) {
      const existing = pantryItems.find(it => Number(it.ingredient_id) === Number(resolvedId));
      if (existing && addToExisting) {
        const existingUnit = (existing.unit || '').trim();
        const incomingUnit = (finalUnit || '').trim();
        const factor = measurementFactor(incomingUnit, existingUnit);
        const unitsMatch = factor !== null || Number(existing.quantity) === 0;
        if (unitsMatch) {
          if (Number(existing.quantity) > 0) { finalQty = Number(existing.quantity) + finalQty * factor; finalUnit = existingUnit || "each"; }
        } else {
          const ok = window.confirm(
            `"${name}" is currently stored in "${existingUnit}" (${existing.quantity} ${existingUnit}), ` +
            `but you entered "${incomingUnit}". Overwrite with ${finalQty} ${incomingUnit}?`
          );
          if (!ok) return;
        }
      }
    }

    await apiFetch('/api/pantry-items', {
      method: 'PUT',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({
        ingredient_id: Number(resolvedId),
        quantity: finalQty,
        unit: finalUnit,
      }),
    });

    View.closePantryModal();
    await loadPantryItems();
    View.showToast(`"${name}" saved to pantry!`);
  } catch (err) {
    View.showToast('Could not save pantry item: ' + err.message);
  } finally {
    isSavingPantry = false;
  }
}

async function updatePantryQuantity(ingredientId, nextQuantity) {
  const numId = Number(ingredientId);
  const item = pantryItems.find(it => Number(it.ingredient_id) === numId);
  if (!item) return;

  const clampedQty = Math.max(0, Math.round(nextQuantity * 1000) / 1000);
  const prevQuantity = item.quantity;
  item.quantity = clampedQty;
  View.renderPantryList(pantryItems, pantryFilter, pantrySearchQuery);

  const version = (pantryItemUpdateVersions.get(numId) || 0) + 1;
  pantryItemUpdateVersions.set(numId, version);
  pantryInFlightIds.add(numId);

  try {
    await apiFetch('/api/pantry-items', {
      method: 'PUT',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({
        ingredient_id: numId,
        quantity: clampedQty,
        unit: item.unit ?? null,
      }),
    });
  } catch (err) {
    if (pantryItemUpdateVersions.get(numId) === version) {
      item.quantity = prevQuantity;
      View.renderPantryList(pantryItems, pantryFilter, pantrySearchQuery);
      View.showToast('Could not update pantry quantity: ' + err.message);
    }
  } finally {
    if (pantryItemUpdateVersions.get(numId) === version) {
      pantryInFlightIds.delete(numId);
    }
  }
}

function adjustPantryQuantity(ingredientId, delta) {
  const numId = Number(ingredientId);
  const item = pantryItems.find(it => Number(it.ingredient_id) === numId);
  if (!item) return;
  const current = Number(item.quantity) || 0;
  updatePantryQuantity(numId, current + Number(delta));
}

function depletePantryItem(ingredientId) {
  const numId = Number(ingredientId);
  const item = pantryItems.find(it => Number(it.ingredient_id) === numId);
  if (!item) return;
  updatePantryQuantity(numId, 0);
  const name = (item.ingredient && item.ingredient.name) || 'Ingredient';
  View.showToast(`"${name}" marked as out of stock.`);
}

function setPantryFilter(filter) {
  pantryFilter = filter;
  document.querySelectorAll('#pantry-filter-tabs .filter-tab').forEach(btn => {
    btn.classList.toggle('active', btn.dataset.filter === filter);
  });
  View.renderPantryList(pantryItems, pantryFilter, pantrySearchQuery);
}

function handlePantrySearch(val) {
  pantrySearchQuery = val;
  View.renderPantryList(pantryItems, pantryFilter, pantrySearchQuery);
}

// ── Grocery List Controller ────────────────────────────────────────
async function loadGroceryItems() {
  try {
    const data = await apiFetch('/api/grocery-list');
    groceryItems = Array.isArray(data) ? data : [];
    View.renderGroceryList(groceryItems, groceryFilter, grocerySearchQuery);
  } catch (err) {
    View.showToast('Could not load grocery list: ' + err.message);
  }
}

async function submitGroceryItem(e) {
  e.preventDefault();
  const payload = View.readGroceryForm();
  if (!payload.name) {
    View.showToast('Item name is required');
    return;
  }
  if (payload.name.length > 120) {
    View.showToast('Item name must be 120 characters or less');
    return;
  }
  if (payload.unit && payload.unit.length > 30) {
    View.showToast('Unit must be 30 characters or less');
    return;
  }
  if (payload.quantity !== null && (isNaN(payload.quantity) || payload.quantity < 0)) {
    View.showToast('Quantity must be a positive number or zero');
    return;
  }

  try {
    const created = await apiFetch('/api/grocery-list', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(payload),
    });
    const existingIdx = groceryItems.findIndex(it => it.id === created.id);
    if (existingIdx !== -1) {
      groceryItems[existingIdx] = created;
    } else {
      groceryItems.push(created);
    }
    View.closeGroceryModal();
    View.renderGroceryList(groceryItems, groceryFilter, grocerySearchQuery);
    View.showToast(`"${created.name}" ${existingIdx !== -1 ? 'updated in' : 'added to'} grocery list!`);
  } catch (err) {
    View.showToast('Could not add item: ' + err.message);
  }
}

async function toggleGroceryItem(id, purchased) {
  const numId = Number(id);
  const item = groceryItems.find(it => it.id === numId);
  if (!item) return;

  const prevPurchased = item.purchased;
  item.purchased = Boolean(purchased);
  View.renderGroceryList(groceryItems, groceryFilter, grocerySearchQuery);

  const version = (groceryItemUpdateVersions.get(numId) || 0) + 1;
  groceryItemUpdateVersions.set(numId, version);

  try {
    const updated = await apiFetch(`/api/grocery-list/${numId}`, {
      method: 'PUT',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({
        ingredient_id: item.ingredient_id ?? null,
        name: item.name,
        quantity: item.quantity,
        unit: item.unit,
        purchased: Boolean(purchased),
      }),
    });

    if (groceryItemUpdateVersions.get(numId) === version) {
      const idx = groceryItems.findIndex(it => it.id === numId);
      if (idx !== -1) groceryItems[idx] = updated;
      View.renderGroceryList(groceryItems, groceryFilter, grocerySearchQuery);
    }
  } catch (err) {
    if (groceryItemUpdateVersions.get(numId) === version) {
      item.purchased = prevPurchased;
      View.renderGroceryList(groceryItems, groceryFilter, grocerySearchQuery);
      View.showToast('Could not update item: ' + err.message);
    }
  }
}

async function removeGroceryItem(id) {
  const numId = Number(id);
  const item = groceryItems.find(it => it.id === numId);
  const name = (item && item.name) || 'item';
  if (!window.confirm(`Remove "${name}" from your grocery list?`)) return;
  try {
    await apiFetch(`/api/grocery-list/${numId}`, { method: 'DELETE' });
    groceryItems = groceryItems.filter(it => it.id !== numId);
    View.renderGroceryList(groceryItems, groceryFilter, grocerySearchQuery);
    View.showToast(`"${name}" removed.`);
  } catch (err) {
    View.showToast('Could not remove item: ' + err.message);
  }
}

async function clearPurchasedGroceryItems() {
  const purchased = groceryItems.filter(it => it.purchased);
  if (purchased.length === 0) return;
  if (!window.confirm(`Remove ${purchased.length} purchased item${purchased.length === 1 ? '' : 's'}?`)) return;

  const failed = [];
  // Delete sequentially to avoid SQLite locking on concurrent writes
  for (const it of purchased) {
    try {
      await apiFetch(`/api/grocery-list/${it.id}`, { method: 'DELETE' });
      groceryItems = groceryItems.filter(item => item.id !== it.id);
    } catch (_) {
      failed.push(it);
    }
  }

  View.renderGroceryList(groceryItems, groceryFilter, grocerySearchQuery);
  if (failed.length === 0) {
    View.showToast('Purchased items cleared.');
  } else {
    View.showToast(`Could not clear ${failed.length} item(s).`);
  }
}

let isMovingToPantry = false;

async function movePurchasedToPantry() {
  if (isMovingToPantry) return;
  const purchased = groceryItems.filter(it => it.purchased);
  if (purchased.length === 0) return;

  if (!window.confirm(`Move ${purchased.length} purchased item${purchased.length === 1 ? '' : 's'} to your Pantry?`)) {
    return;
  }

  isMovingToPantry = true;
  try {
    let moved = 0; const failures = [];
    for (const it of purchased) {
      try { await apiFetch(`/api/grocery-list/${it.id}/transfer`, {method:'POST'}); moved++; }
      catch (err) { failures.push(`${it.name || it.id}: ${err.message}`); }
    }
    await loadGroceryItems(); await loadPantryItems();
    View.showToast(`Moved ${moved} item(s). ${failures.join('; ')}`);
  } finally {
    isMovingToPantry = false;
  }
}

function setGroceryFilter(filter) {
  groceryFilter = filter;
  document.querySelectorAll('#grocery-filter-tabs .filter-tab').forEach(btn => {
    btn.classList.toggle('active', btn.dataset.filter === filter);
  });
  View.renderGroceryList(groceryItems, groceryFilter, grocerySearchQuery);
}

function handleGrocerySearch(val) {
  grocerySearchQuery = val;
  View.renderGroceryList(groceryItems, groceryFilter, grocerySearchQuery);
}

// ── Calendar date & month controls ────────────────────────────────
function changeMonth(delta) {
  let newMonth = currentMonth + delta;
  let newYear = currentYear;
  if (newMonth > 12) {
    newMonth = 1;
    newYear++;
  } else if (newMonth < 1) {
    newMonth = 12;
    newYear--;
  }
  loadCalendar(newYear, newMonth);
}

function setCalendarMode(mode) {
  calendarMode = mode === 'week' ? 'week' : 'month';
  document.querySelectorAll('#calendar-view-tabs .filter-tab').forEach(btn => {
    btn.classList.toggle('active', btn.dataset.view === calendarMode);
  });

  const monthCard = document.getElementById('calendar-month-card');
  const weekGrid = document.getElementById('calendar-week-grid');
  const subtitle = document.getElementById('calendar-subtitle');

  if (calendarMode === 'week') {
    if (monthCard) monthCard.style.display = 'none';
    if (weekGrid) weekGrid.style.display = 'grid';
    if (subtitle) subtitle.textContent = 'Upcoming 7-day meal schedule';
  } else {
    if (monthCard) monthCard.style.display = 'block';
    if (weekGrid) weekGrid.style.display = 'none';
    if (subtitle) subtitle.textContent = 'Click any day to view or plan meals';
  }

  loadCalendar(currentYear, currentMonth);
}

function stepCalendarPeriod(delta) {
  if (calendarMode === 'week') {
    weekStartDate = addDaysToDateString(weekStartDate, delta * 7);
    loadCalendar(currentYear, currentMonth);
  } else {
    changeMonth(delta);
  }
}

async function goToToday() {
  const now = new Date();
  selectedDate = getTodayDateString();
  if (calendarMode === 'week') {
    weekStartDate = selectedDate;
    await loadCalendar(now.getFullYear(), now.getMonth() + 1);
    return;
  }
  const ok = await loadCalendar(now.getFullYear(), now.getMonth() + 1);
  if (!ok) return;
  View.highlightSelectedDay(selectedDate);
  const todayMeals = monthMealsByDate[selectedDate] || {};
  View.openDayMealsModal(selectedDate, todayMeals);
}

function selectCalendarDay(dateStr) {
  selectedDate = dateStr;
  View.highlightSelectedDay(dateStr);
  const selectedDayMeals = monthMealsByDate[selectedDate] || {};
  View.openDayMealsModal(selectedDate, selectedDayMeals);
}

// ── Calendar meal selector & assignment ───────────────────────────
async function openMealSelector(mealType) {
  activeMealType = mealType;
  if (!recipes || recipes.length === 0) {
    try {
      const data = await apiFetch('/api/recipes');
      recipes = Array.isArray(data) ? data : (data && Array.isArray(data.recipes) ? data.recipes : []);
    } catch (_) {
      // Continue with empty list if fails
    }
  }
  View.openMealSelectorModal(mealType, recipes, selectedDate);
}

async function handleMealRecipeSearch(val) {
  const query = val.trim();
  const requestId = ++mealSearchRequestId;

  if (!query) {
    View.renderMealPickerList(recipes);
    return;
  }

  try {
    const data = await apiFetch(`/api/recipes/search?q=${encodeURIComponent(query)}`);
    if (requestId !== mealSearchRequestId) return;
    const results = Array.isArray(data) ? data : (data && Array.isArray(data.recipes) ? data.recipes : []);
    View.renderMealPickerList(results);
  } catch (err) {
    if (requestId !== mealSearchRequestId) return;
    View.showToast('Could not search recipes: ' + err.message);
  }
}

async function selectRecipeForMeal(recipeId) {
  if (isSavingMeal) return;
  const mealType = activeMealType || document.getElementById('selected-meal-type').value;
  if (!mealType) return;

  isSavingMeal = true;
  const payload = {
    date: selectedDate,
    meal_type: mealType,
    recipe_id: Number(recipeId),
  };

  try {
    const updated = await apiFetch('/api/calendar/meals', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(payload),
    });

    if (!monthMealsByDate[selectedDate]) {
      monthMealsByDate[selectedDate] = {};
    }
    monthMealsByDate[selectedDate][mealType] = updated;

    View.closeMealModal();
    View.renderCalendar(monthMealsByDate[selectedDate]);
    View.updateDayCellMeals(selectedDate, monthMealsByDate[selectedDate]);
    if (calendarMode === 'week') {
      View.renderWeekGrid({ startDateStr: weekStartDate, mealsByDate: monthMealsByDate });
    }

    const recipeName = (updated && updated.recipe && updated.recipe.name) ? updated.recipe.name : 'Recipe';
    const displayType = mealType.charAt(0).toUpperCase() + mealType.slice(1);
    View.showToast(`"${recipeName}" assigned to ${displayType}!`);
    if (updated.pantry_notice) showAssignmentPantryNotice();
  } catch (err) {
    View.showToast('Could not assign meal: ' + err.message);
  } finally {
    isSavingMeal = false;
  }
}

let assignmentPantryTimer;
function showAssignmentPantryNotice() {
  clearTimeout(assignmentPantryTimer);
  View.showPantryNotice('Insufficient pantry items');
  const notice = document.getElementById('pantry-availability-notice');
  if (!notice) return;
  const text = notice.querySelector('span');
  text.replaceChildren();
  const heading = document.createElement('strong');
  heading.textContent = 'Insufficient pantry items';
  const detail = document.createElement('small');
  detail.textContent = 'Try adding the recipe to your grocery list.';
  detail.style.display = 'block';
  text.append(heading, detail);
  assignmentPantryTimer = setTimeout(() => { notice.hidden = true; }, 5000);
}

const completingMeals = new Set();
async function completeCalendarMeal(id) {
  if (completingMeals.has(id)) return;
  if (!window.confirm("Mark this meal as cooked and deduct its ingredients from your pantry? This cannot be undone automatically.")) return;
  completingMeals.add(id);
  try {
    const result = await apiFetch("/api/calendar/meals/complete", {method:"POST", headers:{"Content-Type":"application/json"}, body:JSON.stringify({meal_id:id})});
    await loadCalendar();
    await loadPantryItems();
    View.showToast(result.already_completed ? "Meal already completed." : "Meal completed. Pantry updated!");
    clearTimeout(assignmentPantryTimer);
    if (result.notices?.length) View.showPantryNotice("Some ingredients could not be fully deducted: " + result.notices.join(", "));
  } catch(err) { View.showToast("Could not complete meal: " + err.message); }
  finally { completingMeals.delete(id); }
}

async function removeMeal(mealType) {
  if (isRemovingMeal) return;
  const date = selectedDate;
  if (!window.confirm(`Remove the ${mealType} assignment for ${date}?`)) return;
  isRemovingMeal = true;
  try {
    await apiFetch(`/api/calendar/meals?date=${date}&meal_type=${mealType}`, {
      method: 'DELETE',
    });

    if (monthMealsByDate[date]) {
      delete monthMealsByDate[date][mealType];
    }

    if (selectedDate === date) View.renderCalendar(monthMealsByDate[date] || {});
    View.updateDayCellMeals(date, monthMealsByDate[date] || {});
    if (calendarMode === 'week') {
      View.renderWeekGrid({ startDateStr: weekStartDate, mealsByDate: monthMealsByDate });
    }

    const displayType = mealType.charAt(0).toUpperCase() + mealType.slice(1);
    View.showToast(`Removed recipe from ${displayType}.`);
  } catch (err) {
    View.showToast('Could not remove meal: ' + err.message);
  } finally {
    isRemovingMeal = false;
  }
}

function openMealSelectorForDate(dateStr, mealType) {
  selectedDate = dateStr;
  openMealSelector(mealType);
}

function openDetailModalForDate(recipeId, dateStr) {
  selectedDate = dateStr;
  View.openDetailModal(recipeId, recipes, monthMealsByDate[dateStr] || {}, currentAccount);
}

function removeMealOnDate(dateStr, mealType) {
  selectedDate = dateStr;
  removeMeal(mealType);
}

// ── Meal Rescheduling ─────────────────────────────────────────────
function openRescheduleForDate(dateStr, mealType) {
  const dayMeals = monthMealsByDate[dateStr] || {};
  const meal = dayMeals[mealType];
  if (!meal || !meal.recipe) return;
  if (meal.completed) { View.showToast("Completed meals cannot be moved."); return; }
  View.openRescheduleModal({
    sourceDate: dateStr,
    sourceType: mealType,
    recipe: meal.recipe,
    mealId: meal.id,
  });
}

function openRescheduleModal(mealType) {
  openRescheduleForDate(selectedDate, mealType);
}

async function submitRescheduleMeal(e) {
  e.preventDefault();
  if (isReschedulingMeal) return;

  const { sourceDate, sourceType, mealId, recipeId, targetDate, targetType } = View.readRescheduleForm();
  if (!targetDate || !targetType || !Number.isInteger(mealId) || mealId < 1) {
    View.showToast('Please choose a valid date and meal slot.');
    return;
  }
  if (sourceDate === targetDate && sourceType === targetType) {
    View.closeRescheduleModal();
    return;
  }

  const payload = {
    source: { id: mealId, recipe_id: recipeId },
    source_date: sourceDate,
    source_type: sourceType,
    target_date: targetDate,
    target_type: targetType,
  };
  const moveMeal = () => apiFetch('/api/calendar/meals/reschedule', {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify(payload),
  });

  isReschedulingMeal = true;
  try {
    const moved = await moveMeal().catch(error => {
      const target = error.body?.target;
      if (error.status !== 409 || !target) throw error;
      if (!window.confirm(`Replace "${target.recipe_name}" for ${targetType} on ${targetDate}?`)) return null;
      payload.replace = { id: target.id, recipe_id: target.recipe_id };
      return moveMeal();
    });
    if (!moved) return;
    View.closeRescheduleModal();
    await loadCalendar(currentYear, currentMonth);
    View.showToast(`Meal moved to ${targetType} on ${targetDate}!`);
    if (moved.pantry_notice) showAssignmentPantryNotice();
  } catch (error) {
    View.showToast('Could not move meal: ' + error.message);
  } finally {
    isReschedulingMeal = false;
  }
}

// ── Auto-Generate Grocery List ────────────────────────────────────
function requestGroceryGeneration(recipeIds, addToList, scale = 1) {
  return apiFetch('/api/grocery-list/generate', {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({
      recipe_ids: recipeIds,
      add_to_list: addToList,
      scale,
      estimate_missing: true,
    }),
  });
}

async function openGenerateGroceryModal() {
  if (!recipes || recipes.length === 0) {
    try {
      const data = await apiFetch('/api/recipes');
      recipes = Array.isArray(data) ? data : (data && Array.isArray(data.recipes) ? data.recipes : []);
    } catch (_) {
      // Continue with empty list
    }
  }
  View.openGenerateGroceryModal(recipes, []);
}

async function selectUpcomingWeekRecipes() {
  try {
    const start = getTodayDateString();
    const data = await apiFetch(`/api/calendar?start=${start}&days=7`);
    const ids = [];
    if (data && Array.isArray(data.days)) {
      data.days.forEach(day => {
        if (Array.isArray(day.meals)) {
          day.meals.forEach(meal => {
            if (meal && !meal.completed && meal.recipe_id) ids.push(Number(meal.recipe_id));
          });
        }
      });
    }
    if (ids.length === 0) {
      View.showToast('No meals planned for the upcoming 7 days.');
      return;
    }
    View.renderGenerateRecipeList(recipes, ids);
    View.showToast(`Selected ${ids.length} planned meal${ids.length === 1 ? '' : 's'} from the upcoming week.`);
  } catch (err) {
    View.showToast('Could not load upcoming week: ' + err.message);
  }
}

function clearGenerateRecipeSelection() {
  View.renderGenerateRecipeList(recipes, []);
  const previewSection = document.getElementById('generate-preview-section');
  if (previewSection) previewSection.style.display = 'none';
}

async function runGenerateGrocery(addToList) {
  if (isGeneratingGrocery) return;
  const recipeIds = View.readGenerateSelectedRecipeIds();
  if (recipeIds.length === 0) {
    View.showToast('Select at least one recipe.');
    return;
  }

  isGeneratingGrocery = true;
  try {
    const data = await requestGroceryGeneration(recipeIds, addToList);

    if (!addToList) {
      View.renderGeneratePreview(data.requirements, data.estimated);
      return;
    }

    const added = (data && Array.isArray(data.added)) ? data.added : [];
    View.closeGenerateGroceryModal();
    await loadGroceryItems();
    if (added.length > 0) {
      View.showToast(`Added ${added.length} missing item${added.length === 1 ? '' : 's'} to your grocery list!`);
    } else if (data.requirements.some(req => !req.pantry_comparable)) {
      View.showToast('Some pantry units could not be compared. Review the ingredient quantities.');
    } else {
      View.showToast('All required ingredients are already in your pantry!');
    }
  } catch (err) {
    View.showToast('Could not generate grocery list: ' + err.message);
  } finally {
    isGeneratingGrocery = false;
  }
}

async function generateGroceryFromDetail() {
  if (isGeneratingGrocery) return;
  const recipeId = Number(View.getDetailRecipeId());
  if (!Number.isInteger(recipeId) || recipeId < 1) return;

  const scale = View.getDetailScale();

  isGeneratingGrocery = true;
  try {
    const data = await requestGroceryGeneration([recipeId], true, scale);
    const count = data.added.length;
    if (count > 0) {
      View.showToast(`Added ${count} missing item${count === 1 ? '' : 's'} (${scale}x) to grocery list!`);
    } else if (data.requirements.some(req => !req.pantry_comparable)) {
      View.showToast('Some pantry units could not be compared. Review the ingredient quantities.');
    } else {
      View.showToast('All required ingredients are already in your pantry!');
    }
  } catch (err) {
    View.showToast('Could not add missing ingredients: ' + err.message);
  } finally {
    isGeneratingGrocery = false;
  }
}

// ── Account Auth & Profile Controller ─────────────────────────────
async function loadAccountSession() {
  const version = accountSessionVersion;
  try {
    const account = await apiFetch('/api/account');
    if (version === accountSessionVersion) currentAccount = account;
  } catch (error) {
    if (version === accountSessionVersion && error.status === 401) currentAccount = null;
  }
  if (version === accountSessionVersion) {
    View.renderNavAccount(currentAccount);
  }
}

async function reloadAccountScopedData() {
  searchRequestId++;
  mealSearchRequestId++;
  pantryLoadRequestId++;
  pantryInFlightIds.clear();
  pantryItemUpdateVersions.clear();
  groceryItemUpdateVersions.clear();

  ingredientsList = [];
  pantryItems = [];
  groceryItems = [];
  monthMealsByDate = {};
  View.renderIngredientDatalist([]);

  const tasks = [loadRecipes(), loadCalendar(currentYear, currentMonth)];
  const groceryView = document.getElementById('grocery-view');
  if (groceryView && groceryView.style.display !== 'none') {
    tasks.push(loadGroceryItems());
  } else {
    View.renderGroceryList([], groceryFilter, grocerySearchQuery);
  }
  const pantryView = document.getElementById('pantry-view');
  if (pantryView && pantryView.style.display !== 'none') {
    tasks.push(loadPantryItems());
  } else {
    View.renderPantryList([], pantryFilter, pantrySearchQuery);
  }
  await Promise.all(tasks);
}

async function submitAuthForm(e) {
  e.preventDefault();
  if (isAuthenticating) return;

  isAuthenticating = true;
  try {
    const { mode, payload } = View.readAuthForm();
    const endpoint = mode === 'register' ? '/api/accounts' : '/api/accounts/login';
    const account = await apiFetch(endpoint, {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(payload),
    });
    accountSessionVersion++;
    currentAccount = account;
    View.renderNavAccount(currentAccount);
    View.closeAuthModal();
    await reloadAccountScopedData();
    View.showToast(mode === 'register' ? `Welcome, ${account.name}!` : `Signed in as ${account.name}!`);
  } catch (err) {
    View.showToast(err.message);
  } finally {
    isAuthenticating = false;
  }
}

async function submitProfileForm(e) {
  e.preventDefault();
  if (isSavingProfile || !currentAccount) return;

  isSavingProfile = true;
  try {
    const payload = View.readProfileForm();
    const updated = await apiFetch('/api/account', {
      method: 'PUT',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(payload),
    });
    accountSessionVersion++;
    currentAccount = updated;
    View.renderNavAccount(currentAccount);
    View.closeProfileModal();
    View.showToast('Profile and preferences saved!');
  } catch (err) {
    View.showToast('Could not update profile: ' + err.message);
  } finally {
    isSavingProfile = false;
  }
}

async function logoutAccount() {
  if (isLoggingOut) return;
  isLoggingOut = true;
  try {
    await apiFetch('/api/accounts/logout', { method: 'POST' });
    guestSessionReady = null;
    accountSessionVersion++;
    currentAccount = null;
    View.renderNavAccount(null);
    View.closeProfileModal();
    await reloadAccountScopedData();
    View.showToast('Signed out.');
  } catch (err) {
    View.showToast('Could not sign out: ' + err.message);
  } finally {
    isLoggingOut = false;
  }
}

// ── Bind event handlers to window for inline HTML attributes ───────
Object.assign(window, {
  navigateTo,
  showCalendar,
  showRecipes,
  showGrocery,
  showPantry,
  handleSearch,
  openModal: View.openModal,
  closeModal: View.closeModal,
  submitRecipe,
  openEditModal: openStructuredEdit,
  removeRecipe,
  editFromDetail,
  openDetailModal: (id) => View.openDetailModal(id, recipes, monthMealsByDate[selectedDate] || {}, currentAccount),
  closeDetailModal: View.closeDetailModal,
  backdropClick: View.backdropClick,
  backdropDetailClick: View.backdropDetailClick,
  backdropMealClick: View.backdropMealClick,
  openMealSelector,
  handleMealRecipeSearch,
  selectRecipeForMeal,
  completeCalendarMeal,
  removeMeal,
  closeMealModal: View.closeMealModal,
  changeMonth,
  goToToday,
  selectCalendarDay,
  closeDayMealsModal: View.closeDayMealsModal,
  backdropDayMealsClick: View.backdropDayMealsClick,
  openGroceryModal: View.openGroceryModal,
  closeGroceryModal: View.closeGroceryModal,
  backdropGroceryClick: View.backdropGroceryClick,
  submitGroceryItem,
  toggleGroceryItem,
  removeGroceryItem,
  clearPurchasedGroceryItems,
  movePurchasedToPantry,
  setGroceryFilter,
  handleGrocerySearch,
  openPantryModal,
  openEditPantryModal: (id) => View.openEditPantryModal(id, pantryItems),
  closePantryModal: View.closePantryModal,
  backdropPantryClick: View.backdropPantryClick,
  handlePantryNameInput,
  submitPantryItem,
  adjustPantryQuantity,
  depletePantryItem,
  setPantryFilter,
  handlePantrySearch,
  setDetailScale: View.setDetailScale,
  adjustDetailScale: View.adjustDetailScale,
  setCalendarMode,
  stepCalendarPeriod,
  openMealSelectorForDate,
  openDetailModalForDate,
  removeMealOnDate,
  openRescheduleModal,
  openRescheduleForDate,
  closeRescheduleModal: View.closeRescheduleModal,
  backdropRescheduleClick: View.backdropRescheduleClick,
  submitRescheduleMeal,
  openGenerateGroceryModal,
  closeGenerateGroceryModal: View.closeGenerateGroceryModal,
  backdropGenerateGroceryClick: View.backdropGenerateGroceryClick,
  selectUpcomingWeekRecipes,
  clearGenerateRecipeSelection,
  runGenerateGrocery,
  generateGroceryFromDetail,
  openAuthModal: View.openAuthModal,
  closeAuthModal: View.closeAuthModal,
  backdropAuthClick: View.backdropAuthClick,
  setAuthMode: View.setAuthMode,
  submitAuthForm,
  openProfileModal: openAccountSettings,
  closeProfileModal: View.closeProfileModal,
  backdropProfileClick: View.backdropProfileClick,
  submitProfileForm,
  logoutAccount,
  toggleProfileChip: View.toggleProfileChip,
  syncProfileChips: View.syncProfileChips,
});

// ── Keyboard shortcuts ────────────────────────────────────────────
document.addEventListener('keydown', e => {
  if (e.key === 'Escape') {
    const profileModal = document.getElementById('profile-modal-backdrop');
    if (profileModal && profileModal.style.display !== 'none') {
      View.closeProfileModal();
      return;
    }
    const authModal = document.getElementById('auth-modal-backdrop');
    if (authModal && authModal.style.display !== 'none') {
      View.closeAuthModal();
      return;
    }
    const rescheduleModal = document.getElementById('reschedule-modal-backdrop');
    if (rescheduleModal && rescheduleModal.style.display !== 'none') {
      View.closeRescheduleModal();
      return;
    }
    const genGroceryModal = document.getElementById('generate-grocery-modal-backdrop');
    if (genGroceryModal && genGroceryModal.style.display !== 'none') {
      View.closeGenerateGroceryModal();
      return;
    }
    const pantryModal = document.getElementById('pantry-modal-backdrop');
    if (pantryModal && pantryModal.style.display !== 'none') {
      View.closePantryModal();
      return;
    }
    const groceryModal = document.getElementById('grocery-modal-backdrop');
    if (groceryModal && groceryModal.style.display !== 'none') {
      View.closeGroceryModal();
      return;
    }
    const mealModal = document.getElementById('meal-modal-backdrop');
    if (mealModal && mealModal.style.display !== 'none') {
      View.closeMealModal();
      return;
    }
    const detailModal = document.getElementById('detail-backdrop');
    if (detailModal && detailModal.style.display !== 'none') {
      View.closeDetailModal();
      return;
    }
    const recipeModal = document.getElementById('modal-backdrop');
    if (recipeModal && recipeModal.style.display !== 'none') {
      View.closeModal();
      return;
    }
    const dayModal = document.getElementById('day-meals-backdrop');
    if (dayModal && dayModal.style.display !== 'none') {
      View.closeDayMealsModal();
    }
  }
});

// ── Init ──────────────────────────────────────────────────────────
if (document.readyState === 'loading') {
  document.addEventListener('DOMContentLoaded', () => {
    loadAccountSession();
    loadRecipes();
    loadCalendar();
  });
} else {
  loadAccountSession();
  loadRecipes();
  loadCalendar();
}

async function openStructuredEdit(id) {
  try {
    const data = await apiFetch(`/api/recipes/${id}/ingredients`);
    View.openEditModal(id, recipes, data.ingredients || []);
  } catch (err) { View.showToast('Could not load recipe ingredients: ' + err.message); }
}
document.getElementById('add-ingredient-row').addEventListener('click', () => View.addRecipeIngredientRow());

const measurementUnits = {"g": ["mass", 1.0], "gram": ["mass", 1.0], "grams": ["mass", 1.0], "kg": ["mass", 1000.0], "kilogram": ["mass", 1000.0], "kilograms": ["mass", 1000.0], "mg": ["mass", 0.001], "oz": ["mass", 28.349523125], "ounce": ["mass", 28.349523125], "ounces": ["mass", 28.349523125], "lb": ["mass", 453.59237], "lbs": ["mass", 453.59237], "pound": ["mass", 453.59237], "pounds": ["mass", 453.59237], "ml": ["volume", 1.0], "milliliter": ["volume", 1.0], "milliliters": ["volume", 1.0], "l": ["volume", 1000.0], "liter": ["volume", 1000.0], "liters": ["volume", 1000.0], "tsp": ["volume", 4.92892159375], "teaspoon": ["volume", 4.92892159375], "teaspoons": ["volume", 4.92892159375], "tbsp": ["volume", 14.78676478125], "tablespoon": ["volume", 14.78676478125], "tablespoons": ["volume", 14.78676478125], "cup": ["volume", 236.5882365], "cups": ["volume", 236.5882365], "each": ["count", 1.0], "ea": ["count", 1.0], "piece": ["count", 1.0], "pieces": ["count", 1.0], "whole": ["count", 1.0], "pcs": ["count", 1.0], "pc": ["count", 1.0], "count": ["count", 1.0]};
function measurementFactor(from,to) { const a=(from||"each").trim().toLowerCase(), b=(to||"each").trim().toLowerCase(); if(a===b)return 1; const x=measurementUnits[a],y=measurementUnits[b]; return x&&y&&x[0]===y[0]?x[1]/y[1]:null; }

function refreshRecipeFilters(){
 for(const [id,key,title] of [['recipe-category-filter','category','All categories'],['recipe-tag-filter','tags','All tags'],['recipe-diet-filter','dietary','All diets']]){
 const el=document.getElementById(id); if(!el)continue; const old=el.value;
 const vals=[...new Set(recipes.flatMap(r=>key==='category'?[r[key]||'']:(r[key]||'').split(',')).map(v=>v.trim().toLowerCase()).filter(Boolean))].sort();
 el.replaceChildren(new Option(title,''),...vals.map(v=>new Option(v,v))); if(vals.includes(old))el.value=old;
 }
}
for(const id of ['recipe-category-filter','recipe-tag-filter','recipe-diet-filter','recipe-difficulty-filter','recipe-prep-filter','recipe-pantry-filter']) document.getElementById(id)?.addEventListener('change',()=>applyRecipeSearchAndFilters());

// Recipe import and account AI settings
const importDialog = document.getElementById('recipe-import-dialog');
const importForm = document.getElementById('recipe-import-form');
const importSource = document.getElementById('recipe-import-source');
const importStatus = document.getElementById('recipe-import-status');
const importPreview = document.getElementById('recipe-import-preview');
const importFile = document.getElementById('recipe-import-file');
const importJSON = document.getElementById('recipe-import-json');
let importRequest;

function setFormStatus(element, message = '', error = false) {
  element.dataset.error = String(error);
  element.textContent = message;
}

function syncImportSource() {
  for (const panel of importForm.querySelectorAll('[data-import-source]')) {
    const active = panel.dataset.importSource === importSource.value;
    panel.hidden = !active;
    for (const field of panel.querySelectorAll('input, textarea')) field.disabled = !active;
  }
  setFormStatus(importStatus);
}

document.getElementById('open-recipe-import').addEventListener('click', () => {
  importForm.reset();
  syncImportSource();
  importDialog.showModal();
});
document.getElementById('close-recipe-import').addEventListener('click', () => importDialog.close());
importDialog.addEventListener('close', () => importRequest?.abort());
importSource.addEventListener('change', syncImportSource);
importFile.addEventListener('change', async () => {
  const file = importFile.files[0];
  if (!file) return;
  try {
    if (!file.name.toLowerCase().endsWith('.json')) throw new Error('Choose a .json file.');
    if (file.size > 256 * 1024) throw new Error('Recipe JSON must be 256 KiB or smaller.');
    const text = await file.text();
    if (importDialog.open && importFile.files[0] === file) {
      importJSON.value = text;
      setFormStatus(importStatus);
    }
  } catch (err) {
    setFormStatus(importStatus, err.message, true);
  }
});

importForm.addEventListener('submit', async event => {
  event.preventDefault();
  if (importPreview.disabled) return;
  const source = importSource.value;
  const input = document.getElementById(`recipe-import-${source}`).value.trim();
  if (!input) {
    setFormStatus(importStatus, 'Enter a recipe source first.', true);
    return;
  }
  let body;
  if (source === 'json') {
    if (new TextEncoder().encode(input).length > 256 * 1024) {
      setFormStatus(importStatus, 'Recipe JSON must be 256 KiB or smaller.', true);
      return;
    }
    try {
      JSON.parse(input);
    } catch {
      setFormStatus(importStatus, 'Enter valid recipe JSON.', true);
      return;
    }
    body = `{"source":"json","json":${input}}`;
  } else {
    body = JSON.stringify({ source, [source]: input });
  }

  const request = new AbortController();
  const sessionVersion = accountSessionVersion;
  importRequest = request;
  importPreview.disabled = true;
  importSource.disabled = true;
  setFormStatus(importStatus, 'Preparing recipe preview…');
  try {
    const draft = await apiFetch('/api/recipes/import', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      signal: request.signal,
      body,
    });
    if (!importDialog.open || sessionVersion !== accountSessionVersion) return;
    importDialog.close();
    View.openRecipeDraft(draft);
  } catch (err) {
    if (err.name !== 'AbortError') setFormStatus(importStatus, err.message, true);
  } finally {
    importRequest = undefined;
    importPreview.disabled = false;
    importSource.disabled = false;
  }
});

const aiForm = document.getElementById('ai-settings-form');
const aiBaseURL = document.getElementById('ai-base-url');
const aiModel = document.getElementById('ai-model');
const aiKey = document.getElementById('ai-api-key');
const aiKeyState = document.getElementById('ai-key-state');
const aiStatus = document.getElementById('ai-settings-status');
const aiSave = document.getElementById('ai-save');
const aiTest = document.getElementById('ai-test');
const aiDeleteKey = document.getElementById('ai-delete-key');
const aiSettingsPath = '/api/account/ai-settings';
let aiRequest;
let savedAISettings;

function renderAISettings(settings) {
  savedAISettings = settings;
  aiBaseURL.value = settings.base_url || '';
  aiModel.value = settings.model || '';
  aiKey.value = '';
  aiKeyState.textContent = settings.api_key_configured
    ? 'Key saved. Changing the Base URL clears it unless you enter a new key.'
    : 'No key saved. You can leave this blank if your provider allows it.';
  aiDeleteKey.hidden = !settings.api_key_configured;
}

async function runAISettings(label, action) {
  if (aiRequest) return;
  const request = new AbortController();
  const sessionVersion = accountSessionVersion;
  aiRequest = request;
  for (const field of aiForm.elements) field.disabled = true;
  setFormStatus(aiStatus, label);
  try {
    const { settings, message } = await action(request.signal);
    if (aiRequest !== request || sessionVersion !== accountSessionVersion) return;
    if (settings) renderAISettings(settings);
    setFormStatus(aiStatus, message);
  } catch (err) {
    if (aiRequest === request && sessionVersion === accountSessionVersion && err.name !== 'AbortError') {
      setFormStatus(aiStatus, err.message, true);
    }
  } finally {
    if (aiRequest === request) {
      aiRequest = undefined;
      for (const field of aiForm.elements) field.disabled = false;
      aiDeleteKey.disabled = !savedAISettings?.api_key_configured;
      aiTest.disabled = !savedAISettings?.base_url;
    }
  }
}

function openAccountSettings() {
  if (!currentAccount) return;
  View.openProfileModal(currentAccount);
  aiRequest?.abort();
  aiRequest = undefined;
  renderAISettings({});
  runAISettings('Loading AI settings…', async signal => ({
    settings: await apiFetch(aiSettingsPath, { signal }),
  }));
}

function saveAISettings(deleteKey = false) {
  if (!deleteKey && !aiForm.reportValidity()) return;
  const local = ['localhost', '127.0.0.1', '[::1]'].includes(location.hostname);
  if (!deleteKey && aiKey.value.trim() && location.protocol !== 'https:' && !local) {
    setFormStatus(aiStatus, 'Open the app over HTTPS to save an API key.', true);
    return;
  }
  const input = deleteKey
    ? { base_url: savedAISettings.base_url, model: savedAISettings.model, delete_api_key: true }
    : { base_url: aiBaseURL.value.trim(), model: aiModel.value.trim(), api_key: aiKey.value };
  runAISettings(deleteKey ? 'Deleting API key…' : 'Saving AI settings…', async signal => ({
    settings: await apiFetch(aiSettingsPath, {
      method: 'PUT',
      headers: { 'Content-Type': 'application/json' },
      signal,
      body: JSON.stringify(input),
    }),
    message: deleteKey ? 'API key deleted.' : 'AI settings saved.',
  }));
}

aiForm.addEventListener('submit', event => {
  event.preventDefault();
  saveAISettings();
});
aiDeleteKey.addEventListener('click', () => saveAISettings(true));
aiTest.addEventListener('click', () => runAISettings('Testing saved connection…', async signal => {
  await apiFetch(`${aiSettingsPath}/test`, { method: 'POST', signal });
  return { message: 'Provider connection succeeded.' };
}));

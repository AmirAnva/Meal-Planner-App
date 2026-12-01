import { randomUUID } from 'node:crypto';
import { expect } from '@playwright/test';
import { test } from './fixtures.js';

async function createRecipe(page, recipe) {
  await page.locator('#recipes-nav').click();
  await expect(page.locator('#recipes-view')).toBeVisible();
  await page.getByRole('button', { name: 'New Recipe' }).click();
  const form = page.locator('#modal-backdrop');
  await form.getByLabel('Description').fill('A simple carrot recipe.');
  await form.locator('#f-name').fill(recipe.name);
  await form.getByLabel('Prep Time (minutes)').fill(recipe.minutes);
  await form.getByLabel('Difficulty').selectOption(recipe.difficulty);
  await form.getByLabel('Category').fill(recipe.category);
  await form.getByLabel('Tags (comma separated)').fill(recipe.tags);
  await form.getByLabel('Dietary labels').fill(recipe.diet);
  await form.getByLabel('Ingredient name').fill(recipe.ingredient ?? 'Carrot');
  await form.getByLabel('Quantity').fill('1');
  await form.getByLabel('Unit', { exact: true }).fill('cup');
  await form.locator('#f-instructions').fill('Chop and cook the vegetables.');
  await form.getByRole('button', { name: 'Save Recipe' }).click();
  await expect(form).toBeHidden();
  await expect(page.locator('.recipe-card').filter({ hasText: recipe.name })).toBeVisible();
}

test('persists recipe labels and filters the grid by labels and prep time', async ({ signedInPage: page }) => {
  const suffix = randomUUID().slice(0, 8);
  const salad = `Carrot Salad ${suffix}`;
  const stew = `Carrot Stew ${suffix}`;
  await page.goto('/');
  await createRecipe(page, {
    name: salad, minutes: '10', difficulty: 'easy',
    category: 'Lunch', tags: 'Quick, Budget-friendly', diet: 'Vegan',
  });
  await createRecipe(page, {
    name: stew, minutes: '45', difficulty: 'medium',
    category: 'Dinner', tags: 'Batch cooking', diet: 'Gluten-free',
  });

  await page.reload();
  await page.locator('#recipes-nav').click();
  await expect(page.locator('#recipes-view')).toBeVisible();
  const saladCard = page.locator('.recipe-card').filter({ hasText: salad });
  const stewCard = page.locator('.recipe-card').filter({ hasText: stew });
  await expect(saladCard.getByText('A simple carrot recipe.', { exact: true })).toBeVisible();
  await expect(saladCard.getByText('Lunch', { exact: true })).toBeVisible();
  await expect(saladCard.getByText('Quick, Budget-friendly', { exact: true })).toBeVisible();
  await expect(saladCard.getByText('Vegan', { exact: true })).toBeVisible();
  await expect(stewCard).toBeVisible();

  for (const [filter, value] of [
    ['#recipe-category-filter', 'lunch'],
    ['#recipe-tag-filter', 'budget-friendly'],
    ['#recipe-diet-filter', 'vegan'],
    ['#recipe-difficulty-filter', 'easy'],
    ['#recipe-prep-filter', '0-15'],
  ]) {
    const select = page.locator(filter);
    await select.selectOption(value);
    await expect(stewCard).toBeHidden();
    await expect(saladCard).toBeVisible();
    await select.selectOption('');
    await expect(stewCard).toBeVisible();
  }
});

test('searches, views, edits, and deletes a recipe', async ({ signedInPage: page }) => {
  const suffix = randomUUID().slice(0, 8);
  const name = `Roasted vegetables ${suffix}`;
  const editedName = `Roasted roots ${suffix}`;
  const ingredient = `Parsnip ${suffix}`;
  await page.goto('/');
  await createRecipe(page, {
    name, ingredient, minutes: '25', difficulty: 'medium',
    category: 'Dinner', tags: 'Roasted', diet: 'Vegan',
  });

  const search = page.locator('#search-input');
  const card = page.locator('.recipe-card').filter({ hasText: name });
  await search.fill(randomUUID());
  await expect(card).toBeHidden();
  await search.fill(ingredient);
  await expect(card).toBeVisible();

  await card.click();
  const detail = page.locator('#detail-backdrop');
  const ingredients = detail.locator('#d-ingredients-list');
  await expect(detail.getByRole('heading', { name, exact: true })).toBeVisible();
  await expect(detail.getByText('Chop and cook the vegetables.')).toBeVisible();
  await expect(ingredients).toContainText(`1 cup ${ingredient}`);
  await detail.getByRole('button', { name: '2x', exact: true }).click();
  await expect(ingredients).toContainText(`2 cup ${ingredient}`);
  await detail.getByRole('button', { name: 'Edit', exact: true }).click();

  const form = page.locator('#modal-backdrop');
  await expect(form.locator('#f-name')).toHaveValue(name);
  await expect(form.getByLabel('Ingredient name')).toHaveValue(ingredient);
  await form.locator('#f-name').fill(editedName);
  await form.getByRole('button', { name: 'Save Recipe' }).click();
  await expect(form).toBeHidden();
  const editedCard = page.locator('.recipe-card').filter({ hasText: editedName });
  await expect(editedCard).toBeVisible();

  await page.reload();
  await page.locator('#recipes-nav').click();
  await expect(page.locator('#recipes-view')).toBeVisible();
  await search.fill(suffix);
  await expect(editedCard).toBeVisible();
  page.once('dialog', dialog => dialog.accept());
  await editedCard.getByTitle('Remove recipe').click();
  await expect(editedCard).toBeHidden();
  await page.reload();
  await page.locator('#recipes-nav').click();
  await expect(page.locator('#recipes-view')).toBeVisible();
  await search.fill(suffix);
  await expect(page.locator('#empty-state')).toBeVisible();
});

test('adds only the missing recipe quantity to the grocery list', async ({ signedInPage: page }) => {
  const name = 'Pantry Stock Soup';
  const ingredient = `Lentils ${randomUUID().slice(0, 8)}`;
  await page.goto('/');
  await createRecipe(page, {
    name, ingredient, minutes: '30', difficulty: 'easy',
    category: 'Dinner', tags: 'Soup', diet: 'Vegan',
  });

  await page.locator('#pantry-nav').click();
  await page.locator('#pantry-view').getByRole('button', { name: 'Add Ingredient', exact: true }).click();
  const pantryForm = page.locator('#pantry-modal-backdrop');
  await pantryForm.getByLabel('Ingredient Name').fill(ingredient);
  await pantryForm.getByLabel('Quantity').fill('1');
  await pantryForm.getByLabel('Unit').fill('cup');
  await pantryForm.getByRole('button', { name: 'Save to Pantry' }).click();
  const stock = page.locator('.pantry-item').filter({ hasText: ingredient });
  await expect(stock.locator('.pantry-qty-display')).toHaveText('1 cup');

  await page.locator('#recipes-nav').click();
  await page.locator('.recipe-card').filter({ hasText: name }).click();
  const detail = page.locator('#detail-backdrop');
  await detail.getByRole('button', { name: '4x', exact: true }).click();
  await detail.getByRole('button', { name: 'Missing to Grocery' }).click();
  await expect(page.getByText('Added 1 missing item (4x) to grocery list!')).toBeVisible();
  await detail.getByRole('button', { name: 'Close', exact: true }).click();

  await page.locator('#grocery-nav').click();
  const grocery = page.locator('.grocery-item').filter({ hasText: ingredient });
  await expect(grocery.getByText('3 cup', { exact: true })).toBeVisible();
});

import { randomUUID } from 'node:crypto';
import { expect, test } from '@playwright/test';

async function createRecipe(page, recipe) {
  await page.getByRole('button', { name: 'New Recipe' }).click();
  const form = page.locator('#modal-backdrop');
  await form.getByLabel('Description').fill('A simple carrot recipe.');
  await form.locator('#f-name').fill(recipe.name);
  await form.getByLabel('Prep Time (minutes)').fill(recipe.minutes);
  await form.getByLabel('Difficulty').selectOption(recipe.difficulty);
  await form.getByLabel('Category').fill(recipe.category);
  await form.getByLabel('Tags (comma separated)').fill(recipe.tags);
  await form.getByLabel('Dietary labels').fill(recipe.diet);
  await form.getByLabel('Ingredient name').fill('Carrot');
  await form.getByLabel('Quantity').fill('1');
  await form.getByLabel('Unit', { exact: true }).fill('cup');
  await form.locator('#f-instructions').fill('Chop and cook the carrot.');
  await form.getByRole('button', { name: 'Save Recipe' }).click();
  await expect(form).toBeHidden();
  await expect(page.locator('.recipe-card').filter({ hasText: recipe.name })).toBeVisible();
}

test('persists recipe labels and filters the grid by labels and prep time', async ({ page }) => {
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

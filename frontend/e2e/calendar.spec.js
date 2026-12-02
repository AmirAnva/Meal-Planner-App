import { randomUUID } from 'node:crypto';
import { expect } from '@playwright/test';
import { test } from './fixtures.js';

async function createRecipe(page, name) {
  await page.locator('#recipes-nav').click();
  await expect(page.locator('#recipes-view')).toBeVisible();
  await page.getByRole('button', { name: 'New Recipe' }).click();
  const form = page.locator('#modal-backdrop');
  await form.locator('#f-name').fill(name);
  await form.getByLabel('Description').fill('A recipe for the calendar workflow.');
  await form.getByLabel('Prep Time (minutes)').fill('20');
  await form.getByLabel('Difficulty').selectOption('easy');
  await form.getByLabel('Ingredient name').fill('Rice');
  await form.getByLabel('Quantity').fill('1');
  await form.getByLabel('Unit', { exact: true }).fill('cup');
  await form.locator('#f-instructions').fill('Cook the rice.');
  await form.getByRole('button', { name: 'Save Recipe' }).click();
  await expect(form).toBeHidden();
  await expect(page.locator('.recipe-card').filter({ hasText: name })).toBeVisible();
}

test('assigns, persists, and removes a meal from today in the calendar', async ({ signedInPage: page }) => {
  const recipeName = `Calendar Meal ${randomUUID().slice(0, 8)}`;
  await page.goto('/');
  await expect(page.locator('#calendar-view')).toBeVisible();
  await expect(page.locator('#calendar-week-grid')).toBeVisible();
  await expect(page.locator('#calendar-month-card')).toBeHidden();
  await createRecipe(page, recipeName);

  await page.locator('#calendar-nav').click();
  await page.getByRole('button', { name: 'Month', exact: true }).click();
  await expect(page.locator('#calendar-view')).toBeVisible();
  await expect(page.locator('#calendar-month-card')).toBeVisible();
  const today = page.locator('.cal-day-cell.today');
  await expect(today).toHaveCount(1);
  await today.click();

  const dayModal = page.locator('#day-meals-backdrop');
  await expect(dayModal).toBeVisible();
  const lunch = dayModal.locator('#meal-slot-lunch');
  await lunch.getByRole('button', { name: 'Add Recipe' }).click();
  const picker = page.locator('#meal-modal-backdrop');
  await expect(picker).toBeVisible();
  await picker.locator('.meal-picker-item').filter({ hasText: recipeName }).click();

  await expect(picker).toBeHidden();
  await expect(lunch).toContainText(recipeName);
  await expect(today).toContainText(recipeName);

  await page.reload();
  await page.locator('#calendar-nav').click();
  await page.getByRole('button', { name: 'Month', exact: true }).click();
  const reloadedToday = page.locator('.cal-day-cell.today');
  await expect(reloadedToday).toContainText(recipeName);
  await reloadedToday.click();
  const reloadedLunch = page.locator('#day-meals-backdrop #meal-slot-lunch');
  await expect(reloadedLunch).toContainText(recipeName);
  const remove = reloadedLunch.getByRole('button', { name: 'Remove' });
  await remove.click();
  await expect(reloadedLunch).toContainText(recipeName);
  page.once('dialog', dialog => dialog.accept());
  await remove.click();
  await expect(reloadedLunch).toContainText('No recipe assigned');
  await expect(reloadedToday).not.toContainText(recipeName);

  await page.locator('#day-meals-backdrop').getByRole('button', { name: 'Close' }).click();
  await page.getByRole('button', { name: 'Week', exact: true }).click();
  await expect(page.locator('#calendar-week-grid')).toBeVisible();
  await expect(page.locator('#calendar-month-card')).toBeHidden();
  await page.getByRole('button', { name: 'Month', exact: true }).click();
  await expect(page.locator('#calendar-month-card')).toBeVisible();
});

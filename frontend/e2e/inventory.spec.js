import { randomUUID } from 'node:crypto';
import { expect } from '@playwright/test';
import { test } from './fixtures.js';

test('moves purchased groceries into pantry and updates inventory stock', async ({ signedInPage: page }) => {
  const itemName = `E2E Pantry Item ${randomUUID().slice(0, 8)}`;
  const grocery = page.locator('#grocery-view');
  const pantry = page.locator('#pantry-view');

  await page.goto('/');
  await page.locator('#grocery-nav').click();
  await expect(grocery).toBeVisible();

  await grocery.getByRole('button', { name: 'Add Item' }).click();
  const groceryModal = page.locator('#grocery-modal-backdrop');
  await groceryModal.locator('#g-name').fill(itemName);
  await groceryModal.locator('#g-quantity').fill('2');
  await groceryModal.locator('#g-unit').fill('cans');
  await groceryModal.getByRole('button', { name: 'Add to List' }).click();

  const groceryRow = page.locator('.grocery-item').filter({ hasText: itemName });
  await expect(groceryRow).toBeVisible();
  await expect(groceryRow.getByText('2 cans', { exact: true })).toBeVisible();
  await groceryRow.getByRole('button', { name: `Mark as purchased: ${itemName}` }).click();
  await expect(groceryRow).toHaveClass(/purchased/);
  await expect(page.locator('#btn-move-to-pantry')).toBeVisible();

  page.once('dialog', dialog => dialog.accept());
  await page.locator('#btn-move-to-pantry').click();
  await expect(groceryRow).toHaveCount(0);

  await page.locator('#pantry-nav').click();
  await expect(pantry).toBeVisible();
  const pantryRow = page.locator('.pantry-item').filter({ hasText: itemName });
  await expect(pantryRow).toBeVisible();
  await expect(pantryRow.locator('.pantry-qty-display')).toHaveText('2 cans');

  const isStockUpdate = response =>
    new URL(response.url()).pathname === '/api/pantry-items' && response.request().method() === 'PUT';
  const increaseSaved = page.waitForResponse(isStockUpdate);
  await pantryRow.getByRole('button', { name: `Increase ${itemName} quantity` }).click();
  expect((await increaseSaved).ok()).toBe(true);
  await expect(pantryRow.locator('.pantry-qty-display')).toHaveText('3 cans');

  const depletionSaved = page.waitForResponse(isStockUpdate);
  await pantryRow.getByRole('button', { name: `Mark ${itemName} as used up` }).click();
  expect((await depletionSaved).ok()).toBe(true);
  await expect(pantryRow).toHaveClass(/out-of-stock/);
  await expect(pantryRow.getByText('Out of stock')).toBeVisible();

  await page.locator('#pantry-filter-tabs').getByRole('button', { name: 'Out of Stock' }).click();
  await expect(pantryRow).toBeVisible();
  await page.locator('#pantry-search-input').fill('no matching ingredient');
  await expect(pantryRow).toBeHidden();
  await expect(page.locator('#pantry-empty-text')).toHaveText('No out-of-stock ingredients.');

  await page.reload();
  await page.locator('#pantry-nav').click();
  const persistedRow = page.locator('.pantry-item').filter({ hasText: itemName });
  await expect(persistedRow).toBeVisible();
  await expect(persistedRow.locator('.pantry-qty-display')).toHaveText('0 cans');
});

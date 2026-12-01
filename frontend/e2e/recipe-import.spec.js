import { randomUUID } from 'node:crypto';
import { expect } from '@playwright/test';
import { test } from './fixtures.js';

test('previews pasted and uploaded JSON, then saves only the confirmed draft', async ({ signedInPage: page }) => {
  const name = `Soup ${randomUUID()}`;
  const recipe = {
    '@type': 'Recipe',
    name,
    description: 'Quick soup',
    prepTime: 'PT10M',
    recipeIngredient: ['2 cups water', 'salt to taste'],
    recipeInstructions: [{ '@type': 'HowToStep', text: 'Boil and season.' }],
  };
  const dialog = page.getByRole('dialog', { name: 'Import Recipe' });
  const editor = page.locator('#modal-backdrop');
  const openImport = page.getByRole('button', { name: 'Import Recipe' });
  const card = page.locator('.recipe-card').filter({ hasText: name });

  await page.goto('/');
  await page.locator('#recipes-nav').click();
  await openImport.click();
  await dialog.getByLabel('Import source').selectOption('json');
  await dialog.getByLabel('Paste recipe JSON').fill('{');
  await dialog.getByRole('button', { name: 'Preview Recipe' }).click();
  await expect(dialog.getByRole('status')).toHaveText('Enter valid recipe JSON.');
  await dialog.getByLabel('Paste recipe JSON').fill(JSON.stringify(recipe));
  await dialog.getByRole('button', { name: 'Preview Recipe' }).click();
  await expect(editor.getByRole('heading')).toHaveText('Review Imported Recipe');
  await expect(editor.getByLabel('Prep Time (minutes)')).toHaveValue('10');
  await expect(editor.getByLabel('Ingredient lines')).toHaveValue('2 cups water\nsalt to taste');
  await editor.getByRole('button', { name: 'Cancel' }).click();
  await expect(card).toHaveCount(0);

  await openImport.click();
  await dialog.getByLabel('Import source').selectOption('json');
  await dialog.getByLabel('Or load a JSON file').setInputFiles({
    name: 'soup.json',
    mimeType: 'application/json',
    buffer: Buffer.from(JSON.stringify(recipe)),
  });
  await expect(dialog.getByLabel('Paste recipe JSON')).toHaveValue(JSON.stringify(recipe));
  await dialog.getByRole('button', { name: 'Preview Recipe' }).click();
  await expect(editor.getByLabel('Description')).toHaveValue('Quick soup');
  await editor.getByRole('button', { name: 'Save Recipe' }).click();
  await expect(card).toBeVisible();

  await card.click();
  const detail = page.locator('#detail-backdrop');
  await expect(detail.getByText('salt to taste')).toBeVisible();
  await detail.getByRole('button', { name: 'Edit', exact: true }).click();
  await expect(editor.getByLabel('Ingredient lines')).toHaveValue('2 cups water\nsalt to taste');
});

test('saves provider settings and explains when text import needs a provider', async ({ signedInPage: page }) => {
  await page.goto('/');
  await page.locator('#recipes-nav').click();
  await page.getByRole('button', { name: 'Import Recipe' }).click();
  const dialog = page.getByRole('dialog', { name: 'Import Recipe' });
  await dialog.getByLabel('Import source').selectOption('text');
  await dialog.getByLabel('Paste recipe text').fill('Soup. Boil the water and season to taste.');
  await dialog.getByRole('button', { name: 'Preview Recipe' }).click();
  await expect(dialog.getByRole('status')).toContainText('configure an AI provider');
  await dialog.getByRole('button', { name: 'Close import' }).click();

  const profileButton = page.locator('#nav-profile-btn');
  const settings = page.locator('#ai-settings-form');
  await profileButton.click();
  await settings.getByLabel('Base URL').fill('https://example.com/v1');
  await settings.getByLabel('Model name').fill('recipe-model');
  await settings.getByLabel('API key', { exact: true }).fill('playwright-fake-key');
  await settings.getByRole('button', { name: 'Save AI Settings' }).click();
  await expect(settings.getByRole('status')).toHaveText('AI settings saved.');
  await page.reload();
  await profileButton.click();
  await expect(settings.getByLabel('Base URL')).toHaveValue('https://example.com/v1');
  await expect(settings.getByLabel('Model name')).toHaveValue('recipe-model');
  await expect(settings.getByLabel('API key', { exact: true })).toBeEmpty();
  const deleteKey = settings.getByRole('button', { name: 'Delete Key' });
  await expect(deleteKey).toBeVisible();
  await settings.getByLabel('Base URL').fill('https://example.com/new/v1');
  await settings.getByRole('button', { name: 'Save AI Settings' }).click();
  await expect(deleteKey).toBeHidden();
});

import { randomUUID } from 'node:crypto';
import { expect, test } from '@playwright/test';

test('registers, updates dietary settings, and restores them on sign-in', async ({ page }) => {
  const username = `e2e-${randomUUID()}`;
  const password = 'TestPassword42!';
  const auth = page.locator('#auth-modal-backdrop');
  const profile = page.locator('#profile-modal-backdrop');
  const profileButton = page.locator('#nav-profile-btn');

  await page.goto('/');
  await page.getByRole('button', { name: 'Sign Up', exact: true }).click();
  await auth.getByLabel('Username').fill(username);
  await auth.getByLabel('Password').fill(password);
  await auth.getByLabel('Typical Number of Servings').fill('3');
  await auth.getByLabel('Dietary Preferences').fill('Vegetarian');
  await auth.locator('#auth-submit-btn').click();

  await expect(profileButton).toContainText(username);
  await page.reload();
  await expect(profileButton).toContainText(username);
  await profileButton.click();
  await expect(profile.getByLabel('Typical Servings')).toHaveValue('3');
  await expect(profile.getByLabel('Dietary Preferences')).toHaveValue('Vegetarian');
  await profile.getByLabel('Typical Servings').fill('4');
  await profile.getByRole('button', { name: 'High-protein', exact: true }).click();
  await profile.getByRole('button', { name: 'Gluten-free', exact: true }).click();
  await profile.getByRole('button', { name: 'Save Changes' }).click();
  await expect(profile).toBeHidden();

  await profileButton.click();
  await profile.getByRole('button', { name: 'Sign Out' }).click();
  await expect(profileButton).toBeHidden();
  await page.reload();
  await page.locator('#nav-signin-btn').click();
  await auth.getByLabel('Username').fill(username);
  await auth.getByLabel('Password').fill(password);
  await auth.locator('#auth-submit-btn').click();

  await expect(profileButton).toContainText(username);
  await profileButton.click();
  await expect(profile.getByLabel('Typical Servings')).toHaveValue('4');
  await expect(profile.getByLabel('Dietary Preferences')).toHaveValue('Vegetarian, High-protein');
  await expect(profile.getByLabel('Dietary Restrictions')).toHaveValue('Gluten-free');
});

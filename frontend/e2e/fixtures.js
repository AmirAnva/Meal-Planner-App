import { randomUUID } from 'node:crypto';
import { expect, test as base } from '@playwright/test';

export const test = base.extend({
  signedInPage: async ({ page }, use) => {
    const response = await page.request.post('/api/accounts', {
      data: { name: `e2e-${randomUUID()}`, password: 'TestPassword42!', typical_servings: 2 },
    });
    await expect(response).toBeOK();
    await use(page);
  },
});

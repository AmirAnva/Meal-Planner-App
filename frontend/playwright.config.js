import { defineConfig } from '@playwright/test';

export default defineConfig({
  testDir: './e2e',
  use: { baseURL: 'http://127.0.0.1:15173', trace: 'retain-on-failure' },
  webServer: [
    {
      command: 'go run . -port 18080 -database :memory:',
      cwd: '../backend',
      env: { MEAL_PLANNER_AI_ENCRYPTION_KEY: Buffer.alloc(32, 1).toString('base64') },
      url: 'http://127.0.0.1:18080/api/recipes',
      timeout: 120_000,
    },
    {
      command: 'npm run dev -- --host 127.0.0.1 --port 15173 --strictPort',
      env: { MEAL_PLANNER_API_TARGET: 'http://127.0.0.1:18080' },
      url: 'http://127.0.0.1:15173',
    },
  ],
});

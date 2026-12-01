import { defineConfig } from 'vite';

export default defineConfig({
  resolve: {
    preserveSymlinks: true,
  },
  server: {
    port: 5173,
    proxy: {
      '/api': {
        target: process.env.MEAL_PLANNER_API_TARGET || 'http://localhost:8080',
        changeOrigin: true,
      },
    },
  },
});
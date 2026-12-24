import { defineConfig, devices } from '@playwright/test'

/**
 * E2E 测试配置 — Health Edu RAG 前后端联调
 * 前端 dev server (5173) 代理 /api → 后端 (5230)
 */
export default defineConfig({
  testDir: './tests/e2e',
  fullyParallel: false,
  forbidOnly: true,
  retries: 0,
  workers: 1,
  reporter: [['list'], ['html', { open: 'never' }]],
  timeout: 30_000,
  expect: { timeout: 10_000 },
  use: {
    baseURL: 'http://127.0.0.1:5173',
    trace: 'retain-on-failure',
    screenshot: 'only-on-failure',
    channel: 'chromium',
    video: process.env.CI ? 'retain-on-failure' : 'off',
    actionTimeout: 10_000,
  },
  projects: [
    { name: 'chromium', use: { ...devices['Pixel 5'] } },
  ],
})

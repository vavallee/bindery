import { defineConfig } from '@playwright/test'

const ci = !!process.env.CI

// One config for the container run and for CI. Output goes under .out/ (ignored
// by git): the HTML report, the traces, and the screenshots and videos of
// failed tests only.
export default defineConfig({
  testDir: './specs',
  outputDir: './.out/results',
  fullyParallel: true,
  workers: 2,
  retries: ci ? 1 : 0,
  forbidOnly: ci,
  // The keyboard walk of a long page takes 45 seconds on a laptop; leave room for a slower runner.
  timeout: 120_000,
  expect: { timeout: 10_000 },
  reporter: [
    ['list'],
    ['html', { outputFolder: './.out/report', open: 'never' }],
    ['json', { outputFile: './.out/results.json' }],
  ],
  use: {
    trace: 'on-first-retry',
    screenshot: 'only-on-failure',
    video: 'retain-on-failure',
    locale: 'en-US',
    timezoneId: 'UTC',
    viewport: { width: 1440, height: 900 },
    actionTimeout: 10_000,
    navigationTimeout: 20_000,
  },
  projects: [{ name: 'chromium', use: { browserName: 'chromium' } }],
})

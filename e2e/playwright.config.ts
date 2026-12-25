// Playwright for the e2e container. One worker: the stages
// share one Minimill and run in order.
import { defineConfig } from '@playwright/test'

export default defineConfig({
  testDir: 'tests',
  outputDir: 'out/test-results',
  workers: 1,
  fullyParallel: false,
  retries: 0,
  // Each stage sets its own timeout (lib/stages.ts); this is the default.
  timeout: 60_000,
  reporter: [['list'], ['html', { outputFolder: 'out/report', open: 'never' }]],
  use: {
    browserName: 'chromium',
    headless: true,
    viewport: { width: 1280, height: 860 },
    trace: 'retain-on-failure',
    screenshot: 'only-on-failure',
  },
})

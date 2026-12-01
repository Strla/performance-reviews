import { defineConfig, devices } from '@playwright/test'

// End-to-end tests against the real app and database, started by `make e2e` or CI's image job. The tests set
// up an organization, so there is no default address: one could point at a development database.
const baseURL = process.env.E2E_BASE_URL
if (!baseURL) {
  throw new Error('Set E2E_BASE_URL to the APP_URL of a throwaway stack, or run `make e2e`, which starts one.')
}

export default defineConfig({
  testDir: './e2e',
  forbidOnly: !!process.env.CI,
  // The flow uses single-use links and one-time setup, so it cannot be retried or run in parallel.
  retries: 0,
  workers: 1,
  reporter: process.env.CI ? [['github'], ['html', { open: 'never' }]] : [['list'], ['html', { open: 'never' }]],
  use: {
    // Must be the origin in APP_URL, since the admin commands' links start with it.
    baseURL,
    trace: 'retain-on-failure',
    screenshot: 'only-on-failure',
  },
  projects: [
    {
      name: 'chromium',
      use: {
        ...devices['Desktop Chrome'],
        // The identity provider for single sign-on, Dex, has the address http://dex:15556/dex for the app and
        // the browser alike; the browser finds it at the port compose publishes on this machine.
        launchOptions: { args: ['--host-resolver-rules=MAP dex 127.0.0.1'] },
      },
    },
  ],
})

import { playwright } from '@vitest/browser-playwright'
import { defineConfig, mergeConfig } from 'vitest/config'
import viteConfig from './vite.config.ts'

// Two projects: *.test.ts files test plain functions in Node; *.test.tsx files render components and routes in
// a real Chromium, with the app's CSS and React's StrictMode.
export default mergeConfig(
  viteConfig,
  defineConfig({
    test: {
      projects: [
        {
          extends: true,
          test: {
            name: 'unit',
            environment: 'node',
            include: ['src/**/*.test.ts'],
            setupFiles: ['./src/test/setup.ts'],
          },
        },
        {
          extends: true,
          test: {
            name: 'browser',
            include: ['src/**/*.test.tsx'],
            setupFiles: ['./src/test/browser-setup.ts'],
            browser: {
              enabled: true,
              // Vitest runs headless only in CI by default; locally that needs full Chromium, not the shell.
              headless: true,
              provider: playwright(),
              instances: [{ browser: 'chromium' }],
              // A laptop screen; Vitest's default is a phone, where the sidebar becomes a closed sheet.
              viewport: { width: 1280, height: 800 },
            },
          },
        },
      ],
    },
  }),
)

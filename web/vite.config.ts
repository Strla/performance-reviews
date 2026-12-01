import tailwindcss from '@tailwindcss/vite'
import { tanstackRouter } from '@tanstack/router-plugin/vite'
import react from '@vitejs/plugin-react'
import { defineConfig } from 'vite'

export default defineConfig({
  plugins: [
    // Before react(), so route files are split into chunks before the React transform sees them.
    tanstackRouter({ target: 'react', autoCodeSplitting: true }),
    react(),
    tailwindcss(),
  ],
  resolve: {
    tsconfigPaths: true,
  },
  build: {
    // Never inline assets as data: URIs; the Content-Security-Policy would block fonts loaded that way.
    assetsInlineLimit: 0,
    // The main chunk is about 540 kB minified (171 kB gzip): React DOM about 38 %, Zod 16 %, the router 15 %,
    // i18next 9 % (measured 2026-12-01). The limit sits above, so the warning returns when it grows noticeably.
    chunkSizeWarningLimit: 600,
  },
  server: {
    proxy: {
      '/api': 'http://localhost:8080',
    },
  },
})

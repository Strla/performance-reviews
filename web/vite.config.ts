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
    // The main chunk is about 520 kB minified (166 kB gzip), most of it React DOM, Zod and the router. The
    // limit sits just above, so the warning returns when the bundle grows noticeably.
    chunkSizeWarningLimit: 600,
  },
  server: {
    proxy: {
      '/api': 'http://localhost:8080',
    },
  },
})

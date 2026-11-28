import { config } from 'zod'

// Imported first in main.tsx: Zod probes `new Function` when a schema is created, and the
// Content-Security-Policy forbids eval, so the probe would log a violation on every page load.
config({ jitless: true })

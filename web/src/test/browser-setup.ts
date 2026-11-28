// Component and route tests (Chromium): the app's setup and styles, rendered in StrictMode as in main.tsx.
import 'vitest-browser-react'
import { configure } from 'vitest-browser-react/pure'
import '@/zod-config.ts'
import '@/i18n/index.ts'
import '@/index.css'

configure({ reactStrictMode: true })

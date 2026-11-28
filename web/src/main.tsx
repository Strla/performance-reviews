import './zod-config.ts'
import './i18n/index.ts'
import './index.css'
import { StrictMode } from 'react'
import { createRoot } from 'react-dom/client'
import { App } from './App.tsx'
import { createApp } from './create-app.ts'

createRoot(document.getElementById('root')!).render(
  <StrictMode>
    <App app={createApp()} />
  </StrictMode>,
)

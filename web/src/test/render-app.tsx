import { createMemoryHistory } from '@tanstack/react-router'
import { vi } from 'vitest'
import { page } from 'vitest/browser'
import { render } from 'vitest-browser-react'
import { App } from '@/App'
import { createApp } from '@/create-app'

// Renders the whole app at path, as someone who opens that address sees it.
export async function renderApp(path: string) {
  const app = createApp({ history: createMemoryHistory({ initialEntries: [path] }) })
  const screen = await render(<App app={app} />)
  return { ...app, screen }
}

// Whether the browser says it can make a passkey here. Chromium always says yes, with a phone if nothing else,
// so each test decides.
export function canMakePasskeys(able: boolean) {
  vi.spyOn(PublicKeyCredential, 'getClientCapabilities').mockResolvedValue({ passkeyPlatformAuthenticator: able })
}

// Undoes what a test changed outside React, for an afterEach: stubbed globals and spies, stored settings, the
// theme and the screen size.
export async function resetBrowser() {
  vi.unstubAllGlobals()
  vi.restoreAllMocks()
  localStorage.clear()
  document.documentElement.classList.remove('dark')
  await page.viewport(1280, 800)
}

import { createMemoryHistory } from '@tanstack/react-router'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { page, userEvent } from 'vitest/browser'
import { render } from 'vitest-browser-react'
import { App } from '@/App'
import { createApp } from '@/create-app'
import { seedPasskey, virtualAuthenticator } from '@/test/authenticator'
import { ana, fakeApi } from '@/test/fake-api'

async function renderApp(path: string) {
  const app = createApp({ history: createMemoryHistory({ initialEntries: [path] }) })
  const screen = await render(<App app={app} />)
  return { ...app, screen }
}

// Whether the browser says it can make a passkey here. Chromium always says yes, so each test decides.
function canMakePasskeys(able: boolean) {
  vi.spyOn(PublicKeyCredential, 'getClientCapabilities').mockResolvedValue({ passkeyPlatformAuthenticator: able })
}

beforeEach(() => {
  canMakePasskeys(true)
})

afterEach(() => {
  vi.unstubAllGlobals()
  vi.restoreAllMocks()
  localStorage.clear()
})

describe('signing in with a passkey', () => {
  it('signs in with a passkey and goes on to where the person was going', async () => {
    const api = fakeApi()
    await virtualAuthenticator()
    const credential = await seedPasskey(api)
    const { screen, router } = await renderApp(`/sign-in?redirect=${encodeURIComponent('/?tab=2')}`)

    await screen.getByRole('button', { name: 'Sign in with a passkey' }).click()

    await expect.element(screen.getByRole('heading', { name: 'Welcome, Ana Kovač' })).toBeVisible()
    expect(router.state.location.href).toBe('/?tab=2')
    expect(api.requestsTo('POST', '/api/auth/passkey')).toEqual([
      { method: 'POST', path: '/api/auth/passkey', body: expect.objectContaining({ id: credential.id, type: 'public-key' }) },
    ])
  })

  it('says so when the browser finishes without a passkey, and lets the person try again', async () => {
    const api = fakeApi()
    await virtualAuthenticator()
    const { screen } = await renderApp('/sign-in')

    await screen.getByRole('button', { name: 'Sign in with a passkey' }).click()

    await expect.element(screen.getByText("Signing in with a passkey didn't finish.", { exact: false })).toBeVisible()
    await expect.element(screen.getByRole('button', { name: 'Sign in with a passkey' })).toBeEnabled()
    expect(api.requestsTo('POST', '/api/auth/passkey')).toEqual([])
  })

  it('says so when the server does not know the passkey', async () => {
    const api = fakeApi()
    await virtualAuthenticator()
    await seedPasskey(api, { register: false })
    const { screen } = await renderApp('/sign-in')

    await screen.getByRole('button', { name: 'Sign in with a passkey' }).click()

    await expect.element(screen.getByText("This passkey couldn't sign you in", { exact: false })).toBeVisible()
    expect(api.state.me).toBeNull()
  })

  it('asks the person to wait when too many sign-ins are open', async () => {
    const api = fakeApi()
    api.state.passkeySignInBusy = true
    const { screen } = await renderApp('/sign-in')

    await screen.getByRole('button', { name: 'Sign in with a passkey' }).click()

    await expect.element(screen.getByText('Try again in a minute.', { exact: false })).toBeVisible()
  })

  it('offers only sign-in links in a browser without passkeys', async () => {
    fakeApi()
    vi.stubGlobal('PublicKeyCredential', undefined)
    const { screen } = await renderApp('/sign-in')

    await expect.element(screen.getByText(/Ask an administrator for a sign-in link/)).toBeVisible()
    await expect.element(screen.getByRole('button', { name: 'Sign in with a passkey' })).not.toBeInTheDocument()
  })
})

describe('the passkey step after a sign-in link', () => {
  async function signInWithLink(api: ReturnType<typeof fakeApi>, redirect = '/?tab=2') {
    api.state.signInTokens.add('good')
    const app = await renderApp(`/sign-in?redirect=${encodeURIComponent(redirect)}#token=good`)
    await app.screen.getByRole('button', { name: 'Continue' }).click()
    return app
  }

  it('suggests a passkey to someone without one, and Not now goes on', async () => {
    const api = fakeApi()
    const { screen, router } = await signInWithLink(api)

    await expect.element(screen.getByRole('heading', { name: 'Create a passkey' })).toBeVisible()
    expect(router.state.location.pathname).toBe('/create-passkey')
    expect(document.title).toBe('Create a passkey · Performance Reviews')
    await expect.element(screen.getByRole('navigation', { name: 'Main' })).not.toBeInTheDocument()

    await screen.getByRole('button', { name: 'Not now' }).click()

    await expect.element(screen.getByRole('heading', { name: 'Welcome, Ana Kovač' })).toBeVisible()
    expect(router.state.location.href).toBe('/?tab=2')
  })

  it('creates a passkey, says it is ready, and goes on', async () => {
    const api = fakeApi()
    const authenticator = await virtualAuthenticator()
    const { screen, router } = await signInWithLink(api)

    await screen.getByRole('button', { name: 'Create a passkey' }).click()

    const ready = screen.getByRole('heading', { name: 'Your passkey is ready' })
    await expect.element(ready).toHaveFocus()
    expect(api.state.passkeys).toHaveLength(1)
    expect(api.state.passkeys[0]?.name).toMatch(/^HeadlessChrome on (macOS|Linux|Windows)$/)
    await expect.element(screen.getByText(api.state.passkeys[0]?.name ?? '')).toBeVisible()
    expect(await authenticator.credentials()).toHaveLength(1)

    await screen.getByRole('button', { name: 'Continue' }).click()

    await expect.element(screen.getByRole('heading', { name: 'Welcome, Ana Kovač' })).toBeVisible()
    expect(router.state.location.href).toBe('/?tab=2')
  })

  it('goes straight on for someone who has a passkey', async () => {
    const api = fakeApi()
    await virtualAuthenticator()
    await seedPasskey(api)
    const { screen, router } = await signInWithLink(api)

    await expect.element(screen.getByRole('heading', { name: 'Welcome, Ana Kovač' })).toBeVisible()
    expect(router.state.location.href).toBe('/?tab=2')
  })

  it('goes straight on when this device cannot make a passkey', async () => {
    const api = fakeApi()
    canMakePasskeys(false)
    const { screen, router } = await signInWithLink(api)

    await expect.element(screen.getByRole('heading', { name: 'Welcome, Ana Kovač' })).toBeVisible()
    expect(router.state.location.href).toBe('/?tab=2')
    expect(api.requestsTo('GET', '/api/me/passkeys')).toEqual([])
  })

  it('suggests a passkey after setup too', async () => {
    const api = fakeApi()
    api.state.setupTokens.add('setup')
    const { screen, router } = await renderApp('/setup#token=setup')

    await screen.getByLabelText('Organization name').fill('Example')
    await screen.getByLabelText('Your name').fill('Ana Kovač')
    await screen.getByLabelText('Your work email').fill('ana@example.com')
    await screen.getByRole('button', { name: 'Create organization' }).click()

    await expect.element(screen.getByRole('heading', { name: 'Create a passkey' })).toBeVisible()
    expect(router.state.location.href).toBe('/create-passkey')
  })
})

describe('the Security page', () => {
  it('opens from the account menu and shows that there are no passkeys yet', async () => {
    const api = fakeApi()
    api.state.me = ana
    const { screen, router } = await renderApp('/')

    await screen.getByRole('button', { name: /Ana Kovač/ }).click()
    await screen.getByRole('menuitem', { name: 'Security' }).click()

    await expect.element(screen.getByRole('heading', { name: 'Security', level: 1 })).toBeVisible()
    expect(router.state.location.pathname).toBe('/settings/security')
    await expect.element(screen.getByText('No passkeys yet')).toBeVisible()
  })

  it('adds a passkey and lists it', async () => {
    const api = fakeApi()
    api.state.me = ana
    await virtualAuthenticator()
    const { screen } = await renderApp('/settings/security')

    await screen.getByRole('button', { name: 'Add a passkey' }).click()

    const name = await vi.waitUntil(() => api.state.passkeys[0]?.name)
    const row = screen.getByRole('list', { name: 'Passkeys' }).getByRole('listitem').filter({ hasText: name })
    await expect.element(row).toMatchTextContent('This device only')
    await expect.element(row).toMatchTextContent('Not used yet')
    await expect.element(screen.getByRole('status')).toHaveTextContent(`Added “${name}”.`)
  })

  it('says so when the authenticator already has a passkey for the person', async () => {
    const api = fakeApi()
    api.state.me = ana
    await virtualAuthenticator()
    await seedPasskey(api)
    const { screen } = await renderApp('/settings/security')

    await screen.getByRole('button', { name: 'Add a passkey' }).click()

    await expect.element(screen.getByText('already has a passkey for your account', { exact: false })).toBeVisible()
    expect(api.state.passkeys).toHaveLength(1)
  })

  it('shows when each passkey was made and last used, and whether it syncs', async () => {
    const api = fakeApi()
    api.state.me = ana
    await virtualAuthenticator()
    const yesterday = new Date()
    yesterday.setDate(yesterday.getDate() - 1)
    await seedPasskey(api, { name: 'iCloud Keychain', createdAt: new Date(2026, 10, 28, 12), lastUsedAt: yesterday })
    await seedPasskey(api, { name: 'YubiKey', synced: false, createdAt: new Date(2026, 9, 2, 12), lastUsedAt: new Date(2026, 9, 3, 12) })
    const { screen } = await renderApp('/settings/security')

    const rows = screen.getByRole('list', { name: 'Passkeys' }).getByRole('listitem')
    await expect.element(rows.nth(0)).toHaveTextContent('iCloud KeychainCreated Nov 28, 2026 · Last used yesterdaySynced')
    await expect.element(rows.nth(1)).toHaveTextContent('YubiKeyCreated Oct 2, 2026 · Last used Oct 3, 2026This device only')
  })

  it('renames a passkey', async () => {
    const api = fakeApi()
    api.state.me = ana
    await virtualAuthenticator()
    await seedPasskey(api)
    const { screen } = await renderApp('/settings/security')

    await screen.getByRole('button', { name: 'Actions for Chrome on macOS' }).click()
    await screen.getByRole('menuitem', { name: 'Rename' }).click()
    const dialog = screen.getByRole('dialog', { name: 'Rename passkey' })
    const field = dialog.getByLabelText('Name')
    await expect.element(field).toHaveValue('Chrome on macOS')

    await field.clear()
    await dialog.getByRole('button', { name: 'Save' }).click()
    await expect.element(dialog.getByText('This field is required.')).toBeVisible()

    await field.fill('  Work laptop  ')
    await dialog.getByRole('button', { name: 'Save' }).click()

    await expect.element(dialog).not.toBeInTheDocument()
    await expect.element(screen.getByRole('list', { name: 'Passkeys' }).getByRole('listitem')).toMatchTextContent('Work laptop')
    expect(api.requestsTo('PATCH', `/api/me/passkeys/${api.state.passkeys[0]?.id}`)).toEqual([
      expect.objectContaining({ body: { name: 'Work laptop' } }),
    ])
    await expect.element(screen.getByRole('status')).toHaveTextContent('Renamed the passkey to “Work laptop”.')
  })

  it('warns before deleting the only passkey, deletes it, and moves focus to Add', async () => {
    const api = fakeApi()
    api.state.me = ana
    await virtualAuthenticator()
    await seedPasskey(api)
    const { screen } = await renderApp('/settings/security')

    await screen.getByRole('button', { name: 'Actions for Chrome on macOS' }).click()
    await screen.getByRole('menuitem', { name: 'Delete' }).click()
    const dialog = screen.getByRole('alertdialog', { name: 'Delete “Chrome on macOS”?' })
    await expect.element(dialog).toMatchTextContent('This is your only passkey.')

    await dialog.getByRole('button', { name: 'Delete passkey' }).click()

    await expect.element(dialog).not.toBeInTheDocument()
    await expect.element(screen.getByText('No passkeys yet')).toBeVisible()
    await expect.element(screen.getByRole('button', { name: 'Add a passkey' })).toHaveFocus()
    expect(api.state.passkeys).toEqual([])
    await expect.element(screen.getByRole('status')).toHaveTextContent('Deleted “Chrome on macOS”.')
  })

  it('keeps a passkey when deleting is cancelled, and returns focus to its menu button', async () => {
    const api = fakeApi()
    api.state.me = ana
    await virtualAuthenticator()
    await seedPasskey(api, { name: 'Laptop' })
    await seedPasskey(api, { name: 'Phone' })
    const { screen } = await renderApp('/settings/security')

    const menuButton = screen.getByRole('button', { name: 'Actions for Phone' })
    await menuButton.click()
    await screen.getByRole('menuitem', { name: 'Delete' }).click()
    const dialog = screen.getByRole('alertdialog', { name: 'Delete “Phone”?' })
    await expect.element(dialog).not.toMatchTextContent('This is your only passkey.')

    await userEvent.keyboard('{Escape}')

    await expect.element(dialog).not.toBeInTheDocument()
    await expect.element(menuButton).toHaveFocus()
    expect(api.state.passkeys).toHaveLength(2)
  })

  it('stops offering Add at the most passkeys allowed', async () => {
    const api = fakeApi()
    api.state.me = ana
    for (let i = 0; i < 20; i++) {
      api.state.passkeys.push({ id: crypto.randomUUID(), name: `Key ${i}`, synced: false, createdAt: new Date().toISOString(), credentialId: `key-${i}` })
    }
    const { screen } = await renderApp('/settings/security')

    await expect.element(screen.getByRole('button', { name: 'Add a passkey' })).toBeDisabled()
    await expect.element(screen.getByText('You have 20 passkeys, the most allowed.', { exact: false })).toBeVisible()
  })

  it('explains that this browser cannot create passkeys', async () => {
    const api = fakeApi()
    api.state.me = ana
    vi.stubGlobal('PublicKeyCredential', undefined)
    const { screen } = await renderApp('/settings/security')

    await expect.element(screen.getByText("This browser can't create passkeys.", { exact: false })).toBeVisible()
    await expect.element(screen.getByRole('button', { name: 'Add a passkey' })).not.toBeInTheDocument()
  })

  it('works on a phone', async () => {
    const api = fakeApi()
    api.state.me = ana
    await page.viewport(390, 844)
    const { screen } = await renderApp('/settings/security')

    await expect.element(screen.getByRole('heading', { name: 'Security', level: 1 })).toBeVisible()
    await expect.element(screen.getByRole('button', { name: 'Add a passkey' })).toBeVisible()
    await page.viewport(1280, 800)
  })
})

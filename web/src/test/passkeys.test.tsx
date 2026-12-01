import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { page, userEvent } from 'vitest/browser'
import { animationsDone } from '@/test/animations'
import { seedPasskey, virtualAuthenticator } from '@/test/authenticator'
import { ana, fakeApi } from '@/test/fake-api'
import { canMakePasskeys, renderApp, resetBrowser } from '@/test/render-app'

beforeEach(() => {
  canMakePasskeys(true)
})

afterEach(resetBrowser)

const wait = (ms: number) => new Promise((resolve) => setTimeout(resolve, ms))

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
    await expect.element(passkeysStatus(screen)).toHaveTextContent(`Added “${name}”.`)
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
    await expect.element(passkeysStatus(screen)).toHaveTextContent('Renamed the passkey to “Work laptop”.')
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
    await expect.element(passkeysStatus(screen)).toHaveTextContent('Deleted “Chrome on macOS”.')
  })

  it('moves focus to the Passkeys heading after deleting, in a browser without passkeys and so without Add', async () => {
    const api = fakeApi()
    api.state.me = ana
    api.state.passkeys.push({ id: crypto.randomUUID(), name: 'Phone', synced: true, createdAt: new Date().toISOString(), credentialId: 'phone' })
    vi.stubGlobal('PublicKeyCredential', undefined)
    const { screen } = await renderApp('/settings/security')

    await screen.getByRole('button', { name: 'Actions for Phone' }).click()
    await screen.getByRole('menuitem', { name: 'Delete' }).click()
    await screen.getByRole('alertdialog').getByRole('button', { name: 'Delete passkey' }).click()

    await expect.element(screen.getByText('No passkeys yet')).toBeVisible()
    await expect.element(screen.getByRole('heading', { name: 'Passkeys', level: 2 })).toHaveFocus()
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

  it('asks the person to sign in again before adding a passkey, when the session is old', async () => {
    const api = fakeApi()
    api.state.me = ana
    api.state.staleSession = true
    await virtualAuthenticator()
    const { screen } = await renderApp('/settings/security')

    await screen.getByRole('button', { name: 'Add a passkey' }).click()

    await expect.element(screen.getByText('To change your passkeys, sign in again first', { exact: false })).toBeVisible()
    await expect
      .element(screen.getByRole('link', { name: 'Sign in again' }))
      .toHaveAttribute('href', `/sign-in?again=true&redirect=${encodeURIComponent('/settings/security')}`)
    expect(screen.getByText("couldn't", { exact: false }).query()).toBeNull()
    expect(api.state.passkeys).toEqual([])
  })

  it('asks the person to sign in again before deleting a passkey, when the session is old', async () => {
    const api = fakeApi()
    api.state.me = ana
    await virtualAuthenticator()
    await seedPasskey(api)
    api.state.staleSession = true
    const { screen } = await renderApp('/settings/security')

    await screen.getByRole('button', { name: 'Actions for Chrome on macOS' }).click()
    await screen.getByRole('menuitem', { name: 'Delete' }).click()
    const dialog = screen.getByRole('alertdialog', { name: 'Delete “Chrome on macOS”?' })
    await dialog.getByRole('button', { name: 'Delete passkey' }).click()

    await expect.element(dialog.getByRole('link', { name: 'Sign in again' })).toBeVisible()
    expect(api.state.passkeys).toHaveLength(1)
  })

  it('lets a signed-in person sign in again, and goes back to Security', async () => {
    const api = fakeApi()
    api.state.me = ana
    await virtualAuthenticator()
    await seedPasskey(api)
    const { screen, router } = await renderApp(`/sign-in?again=true&redirect=${encodeURIComponent('/settings/security')}`)

    await expect.element(screen.getByText('Sign in again to change how you sign in.')).toBeVisible()
    await screen.getByRole('button', { name: 'Sign in with a passkey' }).click()

    await expect.poll(() => router.state.location.pathname).toBe('/settings/security')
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
  })
})

describe('edge cases from the fourth review', () => {
  it('moves focus to Add after deleting a passkey, also when the list loads slowly', async () => {
    const api = fakeApi()
    api.state.me = ana
    await virtualAuthenticator()
    await seedPasskey(api, { name: 'Laptop' })
    await seedPasskey(api, { name: 'Phone' })
    const { screen } = await renderApp('/settings/security')
    await expect.element(screen.getByRole('list', { name: 'Passkeys' })).toBeVisible()

    // The list fetched again after the delete answers late.
    const answer = globalThis.fetch
    let deleted = false
    vi.stubGlobal('fetch', async (input: RequestInfo | URL, init?: RequestInit) => {
      if (deleted && String(input) === '/api/me/passkeys' && (init?.method ?? 'GET') === 'GET') await wait(800)
      if (init?.method === 'DELETE') deleted = true
      return answer(input, init)
    })

    await screen.getByRole('button', { name: 'Actions for Phone' }).click()
    await screen.getByRole('menuitem', { name: 'Delete' }).click()
    const dialog = screen.getByRole('alertdialog')
    await dialog.getByRole('button', { name: 'Delete passkey' }).click()

    await expect.element(dialog).not.toBeInTheDocument()
    await expect.element(screen.getByRole('button', { name: 'Add a passkey' })).toHaveFocus()
  })

  it('goes to sign-in when the session ended before creating a passkey on the step', async () => {
    const api = fakeApi()
    api.state.me = ana
    const { screen, router } = await renderApp('/create-passkey')
    await expect.element(screen.getByRole('heading', { name: 'Create a passkey' })).toBeVisible()

    api.state.me = null
    await screen.getByRole('button', { name: 'Create a passkey' }).click()

    await expect.element(screen.getByText(/Ask an administrator for a sign-in link/)).toBeVisible()
    expect(router.state.location.pathname).toBe('/sign-in')
  })

  it('wraps a long passkey name on a 320 px screen, in the list and in the delete dialog', async () => {
    const api = fakeApi()
    api.state.me = ana
    await page.viewport(320, 640)
    const long = `YubiKey-5C-NFC-serial-12345678-${'x'.repeat(60)}`
    api.state.passkeys.push({ id: crypto.randomUUID(), name: long, synced: true, createdAt: new Date().toISOString(), credentialId: 'k1' })
    const { screen } = await renderApp('/settings/security')
    await expect.element(screen.getByRole('list', { name: 'Passkeys' })).toBeVisible()
    expect(document.documentElement.scrollWidth).toBeLessThanOrEqual(320)

    await screen.getByRole('button', { name: `Actions for ${long}` }).click()
    await screen.getByRole('menuitem', { name: 'Delete' }).click()
    const dialog = screen.getByRole('alertdialog')
    await expect.element(dialog).toBeVisible()
    expect(dialog.element().getBoundingClientRect().right).toBeLessThanOrEqual(320)
    expect(document.documentElement.scrollWidth).toBeLessThanOrEqual(320)
  })

  it('announces renaming to the same name a second time', async () => {
    const api = fakeApi()
    api.state.me = ana
    api.state.passkeys.push({ id: crypto.randomUUID(), name: 'Laptop', synced: true, createdAt: new Date().toISOString(), credentialId: 'k1' })
    const { screen } = await renderApp('/settings/security')
    const status = passkeysStatus(screen)

    const announcements: Node[] = []
    for (let i = 0; i < 2; i++) {
      await screen.getByRole('button', { name: /Actions for/ }).click()
      await screen.getByRole('menuitem', { name: 'Rename' }).click()
      const dialog = screen.getByRole('dialog', { name: 'Rename passkey' })
      await dialog.getByLabelText('Name').fill('Work laptop')
      await dialog.getByRole('button', { name: 'Save' }).click()
      await expect.element(dialog).not.toBeInTheDocument()
      await expect.element(status).toHaveTextContent('Renamed the passkey to “Work laptop”.')
      announcements.push(status.element().firstChild as Node)
    }

    // A new node each time, which screen readers read again although the words are the same.
    expect(announcements[1]).not.toBe(announcements[0])
  })

  it('says that deleting a passkey signs out the other devices, and signs them out on request', async () => {
    const api = fakeApi()
    api.state.me = ana
    api.state.otherSessions = 2
    await virtualAuthenticator()
    await seedPasskey(api, { name: 'Laptop' })
    const { screen } = await renderApp('/settings/security')

    await screen.getByRole('button', { name: 'Actions for Laptop' }).click()
    await screen.getByRole('menuitem', { name: 'Delete' }).click()
    await expect.element(screen.getByRole('alertdialog')).toMatchTextContent('you will be signed out on your other devices')
    await userEvent.keyboard('{Escape}')

    await screen.getByRole('button', { name: 'Sign out of other devices' }).click()
    await expect.element(screen.getByText('Signed out of 2 other devices.')).toBeVisible()
    await screen.getByRole('button', { name: 'Sign out of other devices' }).click()
    await expect.element(screen.getByText('You were not signed in on any other device.')).toBeVisible()
  })

  it('signs in with a passkey whose toJSON fails, as some password-manager extensions give', async () => {
    const api = fakeApi()
    await virtualAuthenticator()
    const registered = await seedPasskey(api)
    const { screen } = await renderApp('/sign-in')

    // The extension's credential: the real one's members, on an object whose inherited toJSON() throws.
    const get = navigator.credentials.get.bind(navigator.credentials)
    vi.spyOn(navigator.credentials, 'get').mockImplementation(async (options) => {
      const real = (await get(options)) as PublicKeyCredential
      const copy = Object.create(PublicKeyCredential.prototype) as PublicKeyCredential
      for (const name of ['id', 'rawId', 'type', 'response', 'authenticatorAttachment'] as const) {
        Object.defineProperty(copy, name, { value: real[name] })
      }
      Object.defineProperty(copy, 'getClientExtensionResults', { value: () => real.getClientExtensionResults() })
      expect(() => copy.toJSON()).toThrow(TypeError)
      return copy
    })

    await screen.getByRole('button', { name: 'Sign in with a passkey' }).click()

    await expect.element(screen.getByRole('heading', { name: 'Welcome, Ana Kovač' })).toBeVisible()
    expect(api.requestsTo('POST', '/api/auth/passkey')[0]?.body).toMatchObject({
      id: registered.id,
      rawId: registered.id,
      type: 'public-key',
      response: { clientDataJSON: expect.any(String), authenticatorData: expect.any(String), signature: expect.any(String) },
    })
  })
})

describe('the session across tabs', () => {
  it('shows who another tab signed in as', async () => {
    const api = fakeApi()
    api.state.me = ana
    const { screen } = await renderApp('/')
    await expect.element(screen.getByRole('heading', { name: 'Welcome, Ana Kovač' })).toBeVisible()

    api.state.me = { ...ana, id: '0193b0c4-8a9e-7c3e-9a51-6f2d1c0b9e12', name: 'Bo Babić' }
    const otherTab = new BroadcastChannel('performance-reviews:session')
    otherTab.postMessage({ from: 'another tab' })
    otherTab.close()

    await expect.element(screen.getByRole('heading', { name: 'Welcome, Bo Babić' })).toBeVisible()
  })

  it('tells the other tabs about signing out', async () => {
    const api = fakeApi()
    api.state.me = ana
    const { screen } = await renderApp('/')
    const heard: unknown[] = []
    const otherTab = new BroadcastChannel('performance-reviews:session')
    otherTab.onmessage = (event) => heard.push(event.data)

    await screen.getByRole('button', { name: /Ana Kovač/ }).click()
    await screen.getByRole('menuitem', { name: 'Sign out' }).click()

    await vi.waitUntil(() => heard.length > 0)
    otherTab.close()
    expect(heard).toEqual([{ from: expect.any(String) }])
  })

  it('keeps the account menu on a phone screen', async () => {
    const api = fakeApi()
    api.state.me = ana

    for (const width of [320, 390]) {
      await page.viewport(width, 800)
      const { screen } = await renderApp('/')
      await screen.getByRole('button', { name: 'Show or hide the sidebar' }).first().click()
      await screen.getByRole('button', { name: /Ana Kovač/ }).click()
      const menu = screen.getByRole('menu')
      await expect.element(menu).toBeVisible()
      await animationsDone()

      const { left, right } = menu.element().getBoundingClientRect()
      expect(left).toBeGreaterThanOrEqual(0)
      expect(right).toBeLessThanOrEqual(width)
      screen.unmount()
    }
  })
})

// The Passkeys section's announcements, which screen readers hear after a change there.
function passkeysStatus(screen: Awaited<ReturnType<typeof renderApp>>['screen']) {
  return screen.getByRole('region', { name: 'Passkeys' }).getByRole('status')
}

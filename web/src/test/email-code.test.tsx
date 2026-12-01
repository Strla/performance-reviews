import { afterEach, beforeEach, describe, expect, it, onTestFinished, vi } from 'vitest'
import { userEvent } from 'vitest/browser'
import { seedPasskey, virtualAuthenticator } from '@/test/authenticator'
import { fakeApi } from '@/test/fake-api'
import { canMakePasskeys, renderApp, resetBrowser } from '@/test/render-app'

beforeEach(() => {
  canMakePasskeys(false)
})

afterEach(resetBrowser)

// A fake API whose server sends email codes.
function emailApi() {
  const api = fakeApi()
  api.state.emailCodes = true
  return api
}

describe('signing in with a code by email', () => {
  it('offers the email field, with passkeys among its suggestions, and the passkey button', async () => {
    emailApi()
    const { screen } = await renderApp('/sign-in')

    const email = screen.getByRole('textbox', { name: 'Email' })
    await expect.element(email).toHaveAttribute('autocomplete', 'username webauthn')
    await expect.element(email).toHaveFocus()
    await expect.element(screen.getByRole('button', { name: 'Email me a code' })).toBeVisible()
    await expect.element(screen.getByRole('button', { name: 'Sign in with a passkey' })).toBeVisible()
  })

  it('sends an international domain as typed, from a field with the email keyboard', async () => {
    const api = emailApi()
    const { screen } = await renderApp('/sign-in')

    const email = screen.getByRole('textbox', { name: 'Email' })
    await expect.element(email).toHaveAttribute('inputmode', 'email')
    await expect.element(email).toHaveAttribute('autocapitalize', 'none')
    await userEvent.fill(email, 'ana@bücher.de')
    await screen.getByRole('button', { name: 'Email me a code' }).click()

    await expect.element(screen.getByRole('heading', { name: 'Check your email' })).toBeVisible()
    expect(api.requestsTo('POST', '/api/auth/email-code').map(({ body }) => body)).toEqual([{ email: 'ana@bücher.de' }])
  })

  it('keeps the passkey page when the server sends no email', async () => {
    fakeApi()
    const { screen } = await renderApp('/sign-in')

    await expect.element(screen.getByRole('button', { name: 'Sign in with a passkey' })).toBeVisible()
    expect(screen.getByRole('textbox', { name: 'Email' }).query()).toBeNull()
  })

  it('sends the code, and signs in with it typed with a space, to where the person was going', async () => {
    const api = emailApi()
    const { screen, router } = await renderApp(`/sign-in?redirect=${encodeURIComponent('/?tab=2')}`)

    await userEvent.fill(screen.getByRole('textbox', { name: 'Email' }), ' ana@example.com ')
    await screen.getByRole('button', { name: 'Email me a code' }).click()

    await expect.element(screen.getByRole('heading', { name: 'Check your email' })).toHaveFocus()
    await expect.element(screen.getByText('If ana@example.com belongs to an account here', { exact: false })).toBeVisible()
    expect(api.requestsTo('POST', '/api/auth/email-code').map(({ body }) => body)).toEqual([{ email: 'ana@example.com' }])
    // The address never shows in the address bar.
    expect(router.state.location.href).toBe(`/sign-in/code?redirect=${encodeURIComponent('/?tab=2')}`)

    const code = screen.getByRole('textbox', { name: 'Code' })
    await expect.element(code).toHaveAttribute('autocomplete', 'one-time-code')
    await expect.element(code).toHaveAttribute('inputmode', 'numeric')
    await userEvent.fill(code, '482 913')
    await screen.getByRole('button', { name: 'Sign in' }).click()

    await expect.element(screen.getByRole('heading', { name: 'Welcome, Ana Kovač' })).toBeVisible()
    expect(router.state.location.href).toBe('/?tab=2')
    expect(api.requestsTo('POST', '/api/auth/email-code/sign-in').map(({ body }) => body)).toEqual([{ code: '482913' }])
  })

  it('checks the address and the code before sending them', async () => {
    const api = emailApi()
    const { screen } = await renderApp('/sign-in')

    await userEvent.fill(screen.getByRole('textbox', { name: 'Email' }), 'ana')
    await screen.getByRole('button', { name: 'Email me a code' }).click()
    await expect.element(screen.getByRole('textbox', { name: 'Email' })).toHaveAccessibleDescription('Enter an email address such as name@example.com.')
    expect(api.requestsTo('POST', '/api/auth/email-code')).toEqual([])

    await userEvent.fill(screen.getByRole('textbox', { name: 'Email' }), 'ana@example.com')
    await screen.getByRole('button', { name: 'Email me a code' }).click()
    await userEvent.fill(screen.getByRole('textbox', { name: 'Code' }), '48291')
    await screen.getByRole('button', { name: 'Sign in' }).click()

    await expect.element(screen.getByRole('textbox', { name: 'Code' })).toHaveAccessibleDescription(
      'The 6 digits from the email. Enter the 6-digit code from the email.',
    )
    expect(api.requestsTo('POST', '/api/auth/email-code/sign-in')).toEqual([])
  })

  it('explains a wrong code, a code that can no longer be used, and too many tries', async () => {
    const api = emailApi()
    const { screen } = await renderApp('/sign-in')
    await userEvent.fill(screen.getByRole('textbox', { name: 'Email' }), 'ana@example.com')
    await screen.getByRole('button', { name: 'Email me a code' }).click()
    const code = screen.getByRole('textbox', { name: 'Code' })

    await userEvent.fill(code, '111111')
    await screen.getByRole('button', { name: 'Sign in' }).click()
    await expect.element(code).toHaveAccessibleDescription(expect.stringContaining('That code is not right.'))
    await expect.element(code).toHaveFocus()
    await expect.element(code).toHaveAttribute('aria-invalid', 'true')

    // Typing again clears the server's message.
    await userEvent.type(code, '2')
    await expect.element(code).not.toHaveAccessibleDescription(expect.stringContaining('That code is not right.'))

    api.state.codeGone = true
    await userEvent.fill(code, '482913')
    await screen.getByRole('button', { name: 'Sign in' }).click()
    await expect.element(code).toHaveAccessibleDescription(expect.stringContaining('This code can no longer be used. Send a new code.'))

    api.state.codeTriesLocked = true
    await screen.getByRole('button', { name: 'Sign in' }).click()
    await expect.element(code).toHaveAccessibleDescription(expect.stringContaining('Too many tries.'))
  })

  it('says so when too many codes were asked for', async () => {
    const api = emailApi()
    api.state.codeRequestsRefused = true
    const { screen } = await renderApp('/sign-in')

    await userEvent.fill(screen.getByRole('textbox', { name: 'Email' }), 'ana@example.com')
    await screen.getByRole('button', { name: 'Email me a code' }).click()

    await expect.element(screen.getByText('Too many codes were asked for.', { exact: false })).toBeVisible()
    await expect.element(screen.getByRole('heading', { name: 'Sign in' })).toBeVisible()
  })

  it('goes back to sign-in with the address filled in, to use a different one', async () => {
    emailApi()
    const { screen } = await renderApp('/sign-in')
    await userEvent.fill(screen.getByRole('textbox', { name: 'Email' }), 'ana@example.com')
    await screen.getByRole('button', { name: 'Email me a code' }).click()

    await screen.getByRole('link', { name: 'Use a different email' }).click()

    await expect.element(screen.getByRole('textbox', { name: 'Email' })).toHaveValue('ana@example.com')
  })

  it('offers a new code only after a while, and says when it went', async () => {
    emailApi()
    const { screen } = await renderApp('/sign-in')
    await userEvent.fill(screen.getByRole('textbox', { name: 'Email' }), 'ana@example.com')
    await screen.getByRole('button', { name: 'Email me a code' }).click()

    await expect.element(screen.getByRole('button', { name: 'Send a new code' })).toBeDisabled()
    await expect.element(screen.getByText('You can ask for a new code a minute after the last one.', { exact: false })).toBeVisible()
  })

  it('says that a new code went in a status region that was there all along, so screen readers hear it', async () => {
    emailApi()
    fakeTimers()
    const { screen } = await renderApp('/sign-in')
    await userEvent.fill(screen.getByRole('textbox', { name: 'Email' }), 'ana@example.com')
    await screen.getByRole('button', { name: 'Email me a code' }).click()
    await expect.element(screen.getByRole('heading', { name: 'Check your email' })).toBeVisible()

    const status = screen.getByRole('status')
    await expect.element(status).toBeInTheDocument()
    const region = status.element()

    vi.advanceTimersByTime(60_000)
    await screen.getByRole('button', { name: 'Send a new code' }).click()

    await expect.element(status).toHaveTextContent('We sent a new code. Use the newest one.')
    expect(status.element()).toBe(region)
  })

  it('goes to sign-in when the code step is opened without asking for a code', async () => {
    emailApi()
    const { screen, router } = await renderApp('/sign-in/code')

    await expect.element(screen.getByRole('textbox', { name: 'Email' })).toBeVisible()
    expect(router.state.location.pathname).toBe('/sign-in')
  })
})

describe('passkeys among the email field’s suggestions', () => {
  it('offers them while the page is open, and the button cancels that request before asking in a dialog', async () => {
    const api = emailApi()
    await virtualAuthenticator()
    await seedPasskey(api)
    vi.spyOn(PublicKeyCredential, 'getClientCapabilities').mockResolvedValue({ conditionalGet: true, passkeyPlatformAuthenticator: false })

    // The button's request waits until the test has looked at the sign-in page.
    let answer = () => {}
    const answered = new Promise<void>((resolve) => (answer = resolve))
    const calls = credentialRequests({ dialog: (options, real) => answered.then(() => real(options)) })

    const { screen } = await renderApp('/sign-in')
    await expect.poll(() => calls.map(({ mediation }) => mediation)).toEqual(['conditional'])

    await screen.getByRole('button', { name: 'Sign in with a passkey' }).click()

    await expect.poll(() => calls.map(({ mediation }) => mediation)).toEqual(['conditional', undefined])
    expect(calls[0]?.signal?.aborted).toBe(true)
    // No error for the cancelled suggestion request.
    expect(alertTexts()).toEqual([])

    answer()
    await expect.element(screen.getByRole('heading', { name: 'Welcome, Ana Kovač' })).toBeVisible()
  })

  it('renews the suggestions before the server would refuse a passkey picked from them', async () => {
    const api = emailApi()
    const calls = credentialRequests()
    fakeTimers()

    await renderApp('/sign-in')
    await expect.poll(() => calls.length).toBe(1)

    vi.advanceTimersByTime(autofillRenewMs)

    await expect.poll(() => calls.map(({ mediation }) => mediation)).toEqual(['conditional', 'conditional'])
    expect(calls[0]?.signal?.aborted).toBe(true)
    expect(api.requestsTo('POST', '/api/auth/passkey/options')).toHaveLength(2)
  })

  it('leaves the button\'s request open when the suggestions would have been renewed', async () => {
    emailApi()
    const calls = credentialRequests()
    fakeTimers()

    const { screen } = await renderApp('/sign-in')
    await expect.poll(() => calls.length).toBe(1)
    await screen.getByRole('button', { name: 'Sign in with a passkey' }).click()
    await expect.poll(() => calls.map(({ mediation }) => mediation)).toEqual(['conditional', undefined])

    vi.advanceTimersByTime(autofillRenewMs)

    // A renewal would ask the server and then cancel the button's request in the browser's dialog.
    await new Promise((resolve) => setTimeout(resolve, 300))
    expect(calls).toHaveLength(2)
    expect(calls[1]?.signal?.aborted).toBe(false)
  })

  it('says nothing when the browser gives up offering passkeys before anyone picked one', async () => {
    const api = emailApi()
    vi.spyOn(PublicKeyCredential, 'getClientCapabilities').mockResolvedValue({ conditionalGet: true, passkeyPlatformAuthenticator: false })
    const get = vi.spyOn(navigator.credentials, 'get').mockRejectedValue(new DOMException('No passkeys', 'NotAllowedError'))

    const { screen } = await renderApp('/sign-in')

    await expect.poll(() => get.mock.calls.length).toBe(1)
    await new Promise((resolve) => setTimeout(resolve, 300))
    expect(screen.getByText("didn't finish", { exact: false }).query()).toBeNull()
    expect(get).toHaveBeenCalledTimes(1)
    expect(api.requestsTo('POST', '/api/auth/passkey')).toEqual([])
  })

  it('signs in with the passkey picked from the suggestions', async () => {
    const api = emailApi()
    await virtualAuthenticator()
    await seedPasskey(api)
    pickFromSuggestions()

    const { screen } = await renderApp('/sign-in')

    await expect.element(screen.getByRole('heading', { name: 'Welcome, Ana Kovač' })).toBeVisible()
  })

  it('says once that a picked passkey was refused, and offers it again only when the field is focused again', async () => {
    const api = emailApi()
    await virtualAuthenticator()
    await seedPasskey(api, { register: false })
    pickFromSuggestions()

    const { screen } = await renderApp('/sign-in')

    await expect.element(screen.getByText("This passkey couldn't sign you in", { exact: false })).toBeVisible()
    await new Promise((resolve) => setTimeout(resolve, 500))
    expect(api.requestsTo('POST', '/api/auth/passkey')).toHaveLength(1)

    await screen.getByRole('button', { name: 'Email me a code' }).click()
    await screen.getByRole('textbox', { name: 'Email' }).click()
    await expect.poll(() => api.requestsTo('POST', '/api/auth/passkey')).toHaveLength(2)
  })
})

// Makes the browser answer the email field's passkey suggestions as if the person picked their passkey at once:
// the request goes on as a dialog, which the virtual authenticator answers.
function pickFromSuggestions() {
  vi.spyOn(PublicKeyCredential, 'getClientCapabilities').mockResolvedValue({ conditionalGet: true, passkeyPlatformAuthenticator: false })
  const real = navigator.credentials.get.bind(navigator.credentials)
  vi.spyOn(navigator.credentials, 'get').mockImplementation((options) => real({ ...options, mediation: undefined }))
}

// How often the sign-in page renews its passkey suggestions (sign-in.tsx).
const autofillRenewMs = 4.5 * 60_000

type CredentialRequest = { mediation?: CredentialMediationRequirement; signal?: AbortSignal }

// Records the browser's passkey requests. Headless Chromium shows no suggestions to pick from, so a conditional
// request waits as the browser would, until it is cancelled; a request for the browser's dialog does too,
// unless `dialog` answers it, given the real request.
function credentialRequests({
  dialog,
}: { dialog?: (options: CredentialRequestOptions, real: (options: CredentialRequestOptions) => Promise<Credential | null>) => Promise<Credential | null> } = {}) {
  vi.spyOn(PublicKeyCredential, 'getClientCapabilities').mockResolvedValue({ conditionalGet: true, passkeyPlatformAuthenticator: false })
  const real = navigator.credentials.get.bind(navigator.credentials)
  const calls: CredentialRequest[] = []
  vi.spyOn(navigator.credentials, 'get').mockImplementation((options = {}) => {
    calls.push({ mediation: options.mediation, signal: options.signal ?? undefined })
    if (options.mediation !== 'conditional' && dialog) return dialog(options, real)
    return new Promise((_, reject) => {
      options.signal?.addEventListener('abort', () => reject(new DOMException('Cancelled', 'AbortError')))
    })
  })
  return calls
}

// Lets the test move the clock forward, while time still passes as usual between.
function fakeTimers() {
  vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'], shouldAdvanceTime: true })
  onTestFinished(() => {
    vi.useRealTimers()
  })
}

// The text of every alert on the page that has any.
function alertTexts() {
  return [...document.querySelectorAll('[role="alert"]')].map((alert) => alert.textContent ?? '').filter((text) => text !== '')
}

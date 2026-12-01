import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { page } from '@/lib/single-sign-on'
import { fakeApi } from '@/test/fake-api'
import { canMakePasskeys, renderApp, resetBrowser } from '@/test/render-app'

beforeEach(() => {
  canMakePasskeys(false)
})

afterEach(resetBrowser)

// A fake API whose server signs in with an identity provider called Acme SSO.
function singleSignOnApi(options: { emailCodes?: boolean } = {}) {
  const api = fakeApi()
  api.state.singleSignOn = 'Acme SSO'
  api.state.emailCodes = options.emailCodes ?? true
  return api
}

describe('signing in with the identity provider', () => {
  it('offers it first, and leaves for the provider with where the person was going', async () => {
    const api = singleSignOnApi()
    const leave = vi.spyOn(page, 'leave').mockImplementation(() => {})
    const { screen } = await renderApp(`/sign-in?redirect=${encodeURIComponent('/settings/security')}`)

    const button = screen.getByRole('button', { name: 'Sign in with Acme SSO' })
    await expect.element(button).toBeVisible()
    expect(screen.getByRole('button').all()[0]?.element()).toBe(button.element())
    await expect.element(screen.getByText('Sign in with Acme SSO, get a sign-in code by email, or use a passkey.')).toBeVisible()
    // The email field keeps the focus, so the browser can offer passkeys among its suggestions.
    await expect.element(screen.getByRole('textbox', { name: 'Email' })).toHaveFocus()
    await expect.element(screen.getByRole('button', { name: 'Sign in with a passkey' })).toBeVisible()
    expect(screen.getByText('or', { exact: true }).all()).toHaveLength(1)

    await button.click()

    await expect.poll(() => leave.mock.calls).toEqual([['https://sso.example.com/auth?state=fake']])
    expect(api.requestsTo('POST', '/api/auth/oidc/start').map(({ body }) => body)).toEqual([{ redirect: '/settings/security' }])
    // It stays disabled while the browser leaves.
    await expect.element(button).toBeDisabled()
  })

  it('works again when the browser shows the page as it was left, from its back/forward cache', async () => {
    singleSignOnApi()
    vi.spyOn(page, 'leave').mockImplementation(() => {})
    const { screen } = await renderApp('/sign-in')
    const button = screen.getByRole('button', { name: 'Sign in with Acme SSO' })

    await button.click()
    await expect.element(button).toBeDisabled()

    window.dispatchEvent(new PageTransitionEvent('pageshow', { persisted: true }))

    await expect.element(button).toBeEnabled()
  })

  it('leaves only for a web address', () => {
    expect(() => page.leave('javascript:alert(1)')).toThrow('not a web address')
    expect(() => page.leave('data:text/html,<p>Sign in</p>')).toThrow('not a web address')
  })

  it('is missing when the server has no identity provider', async () => {
    const api = fakeApi()
    api.state.emailCodes = true
    const { screen } = await renderApp('/sign-in')

    await expect.element(screen.getByRole('button', { name: 'Email me a code' })).toBeVisible()
    expect(screen.getByRole('button', { name: /Sign in with Acme/ }).query()).toBeNull()
    await expect.element(screen.getByText('Enter your email address and we will send you a sign-in code, or use a passkey.')).toBeVisible()
  })

  it('comes before the passkey button when the server sends no email', async () => {
    singleSignOnApi({ emailCodes: false })
    const { screen } = await renderApp('/sign-in')

    await expect.element(screen.getByRole('button', { name: 'Sign in with Acme SSO' })).toBeVisible()
    await expect.element(screen.getByRole('button', { name: 'Sign in with a passkey' })).toBeVisible()
    await expect.element(screen.getByText('or', { exact: true })).toBeVisible()
  })

  it('is the only way in for a browser without passkeys when the server sends no email', async () => {
    singleSignOnApi({ emailCodes: false })
    vi.stubGlobal('PublicKeyCredential', undefined)
    const { screen } = await renderApp('/sign-in')

    await expect.element(screen.getByRole('button', { name: 'Sign in with Acme SSO' })).toBeVisible()
    expect(screen.getByRole('button').all()).toHaveLength(1)
    expect(screen.getByText('or', { exact: true }).query()).toBeNull()
  })

  it.each([
    ['unavailable', 'Acme SSO can’t be reached right now.'],
    ['tooMany', 'Too many sign-ins were started from here.'],
  ] as const)('says so when the server cannot start it (%s)', async (answer, message) => {
    const api = singleSignOnApi()
    api.state.singleSignOnStart = answer
    const leave = vi.spyOn(page, 'leave').mockImplementation(() => {})
    const { screen } = await renderApp('/sign-in')

    await screen.getByRole('button', { name: 'Sign in with Acme SSO' }).click()

    await expect.element(screen.getByText(message.replace('’', "'"), { exact: false })).toBeVisible()
    await expect.element(screen.getByRole('button', { name: 'Sign in with Acme SSO' })).toBeEnabled()
    expect(leave).not.toHaveBeenCalled()
  })
})

describe('coming back from the identity provider without being signed in', () => {
  it.each([
    ['cancelled', 'Signing in with Acme SSO was cancelled.'],
    ['expired', 'That sign-in took too long or was started in another browser. Try again.'],
    ['failed', "Signing in with Acme SSO didn't work. Try again, or sign in another way."],
    ['unavailable', "Acme SSO can't be reached right now. Try again in a moment, or sign in another way."],
    ['outside', "That Acme SSO account isn't part of this organization. Sign in with your work account."],
    ['unverified', "Acme SSO didn't confirm that the account's email address is yours, so it can't be linked to your account here. Ask an administrator."],
    ['no-account', "That Acme SSO account can't sign in here. Ask an administrator to add you, or sign in another way."],
    ['deactivated', 'Your account here is deactivated. Ask an administrator if you need access.'],
  ])('says why (%s), once', async (reason, message) => {
    singleSignOnApi()
    const { screen, router } = await renderApp(`/sign-in?redirect=${encodeURIComponent('/goals')}&sso=${reason}`)

    await expect.element(screen.getByText(message)).toBeVisible()
    // The reason leaves the address, so reloading the page does not say it again; where to go stays.
    await expect.poll(() => router.state.location.href).toBe(`/sign-in?redirect=${encodeURIComponent('/goals')}`)
    await expect.element(screen.getByText(message)).toBeVisible()
  })

  it('ignores a reason it does not know', async () => {
    singleSignOnApi()
    const { screen } = await renderApp('/sign-in?sso=elsewhere')

    await expect.element(screen.getByRole('button', { name: 'Sign in with Acme SSO' })).toBeVisible()
    expect(screen.getByRole('alert').query()?.textContent ?? '').toBe('')
  })
})

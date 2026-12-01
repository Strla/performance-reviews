import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { page } from 'vitest/browser'
import { getMe } from '@/api/gen/me/me.ts'
import { meQueryKey } from '@/lib/session'
import { ana, fakeApi } from '@/test/fake-api'
import { canMakePasskeys, renderApp, resetBrowser } from '@/test/render-app'

// These tests are about links, sessions and the shell. Signing in with a link would stop at the step that
// suggests a passkey, which passkeys.test.tsx tests; here the browser says it cannot make one.
beforeEach(() => {
  canMakePasskeys(false)
})

afterEach(resetBrowser)

describe('signing in with a link', () => {
  it('sends a signed-out visitor to sign-in, with a way back', async () => {
    fakeApi()
    const { screen, router } = await renderApp('/')

    await expect.element(screen.getByText(/Ask an administrator for a sign-in link/)).toBeVisible()
    expect(router.state.location.pathname).toBe('/sign-in')
    expect(router.state.location.search).toEqual({ redirect: '/' })
  })

  it('takes the token out of the address bar and signs in only when the person clicks', async () => {
    const api = fakeApi()
    api.state.signInTokens.add('good')
    const { screen, router } = await renderApp('/sign-in#token=good')

    await expect.element(screen.getByRole('button', { name: 'Continue' })).toBeVisible()
    expect(router.state.location.hash).toBe('')
    expect(api.requestsTo('POST', '/api/auth/link')).toEqual([])

    await screen.getByRole('button', { name: 'Continue' }).click()

    await expect.element(screen.getByRole('heading', { name: 'Welcome, Ana Kovač' })).toBeVisible()
    expect(api.requestsTo('POST', '/api/auth/link')).toEqual([{ method: 'POST', path: '/api/auth/link', body: { token: 'good' } }])
    expect(document.title).toBe('Home · Performance Reviews')
  })

  it('signs in after the app has already seen the visitor signed out', async () => {
    const api = fakeApi()
    api.state.signInTokens.add('good')
    const { screen, router } = await renderApp('/')
    await expect.element(screen.getByText(/Ask an administrator for a sign-in link/)).toBeVisible()

    await router.navigate({ to: '/sign-in', hash: 'token=good' })
    await screen.getByRole('button', { name: 'Continue' }).click()

    await expect.element(screen.getByRole('heading', { name: 'Welcome, Ana Kovač' })).toBeVisible()
  })

  it.each([
    { redirect: '/?tab=2', want: '/?tab=2' },
    { redirect: 'https://evil.example/', want: '/' },
    { redirect: '//evil.example/', want: '/' },
  ])('returns to $redirect as $want after signing in', async ({ redirect, want }) => {
    const api = fakeApi()
    api.state.signInTokens.add('good')
    const { screen, router } = await renderApp(`/sign-in?redirect=${encodeURIComponent(redirect)}#token=good`)

    await screen.getByRole('button', { name: 'Continue' }).click()

    await expect.element(screen.getByRole('heading', { name: 'Welcome, Ana Kovač' })).toBeVisible()
    expect(router.state.location.href).toBe(want)
  })

  it('asks a signed-in person before signing in with a link, even after the token left the address bar', async () => {
    const api = fakeApi()
    api.state.me = { ...ana, name: 'Bo Babić' }
    api.state.signInTokens.add('good')
    const { screen, router } = await renderApp('/sign-in#token=good')

    await expect.element(screen.getByText('You are signed in as Bo Babić. Continuing signs you in as the person this link belongs to.')).toBeVisible()
    expect(router.state.location.hash).toBe('')
    await screen.getByRole('button', { name: 'Continue' }).click()

    await expect.element(screen.getByRole('heading', { name: 'Welcome, Ana Kovač' })).toBeVisible()
  })

  it('sends a signed-in person who opens sign-in without a link on to where they were going', async () => {
    const api = fakeApi()
    api.state.me = ana
    const { screen, router } = await renderApp('/sign-in?redirect=%2F%3Ftab%3D2')

    await expect.element(screen.getByRole('heading', { name: 'Welcome, Ana Kovač' })).toBeVisible()
    expect(router.state.location.href).toBe('/?tab=2')
  })

  it('explains a used or expired link', async () => {
    fakeApi()
    const { screen } = await renderApp('/sign-in#token=used')

    await screen.getByRole('button', { name: 'Continue' }).click()

    const heading = screen.getByRole('heading', { name: "This sign-in link can't be used" })
    await expect.element(heading).toBeVisible()
    await expect.element(heading).toHaveFocus()
  })
})

describe('first-admin setup', () => {
  it('checks each field and ties its message to it', async () => {
    const api = fakeApi()
    api.state.setupTokens.add('setup')
    const { screen } = await renderApp('/setup#token=setup')

    await screen.getByRole('button', { name: 'Create organization' }).click()

    const organization = screen.getByLabelText('Organization name')
    await expect.element(organization).toHaveAttribute('aria-invalid', 'true')
    await expect.element(organization).toHaveAccessibleDescription('This field is required.')
    await expect
      .element(screen.getByLabelText('Your work email'))
      .toHaveAccessibleDescription('Sign-in links and codes will go to this address. Enter an email address such as name@example.com.')
    expect(api.requestsTo('POST', '/api/auth/setup')).toEqual([])
  })

  it('sends the values without surrounding spaces and signs the admin in', async () => {
    const api = fakeApi()
    api.state.setupTokens.add('setup')
    const { screen } = await renderApp('/setup#token=setup')

    await screen.getByLabelText('Organization name').fill('  Example Ltd ')
    await screen.getByLabelText('Your name').fill(' Ana Kovač')
    await screen.getByLabelText('Your work email').fill('ana@example.com ')
    await screen.getByRole('button', { name: 'Create organization' }).click()

    await expect.element(screen.getByRole('heading', { name: 'Welcome, Ana Kovač' })).toBeVisible()
    expect(api.requestsTo('POST', '/api/auth/setup').map((request) => request.body)).toEqual([
      { token: 'setup', organizationName: 'Example Ltd', name: 'Ana Kovač', email: 'ana@example.com' },
    ])
  })

  it('sends an international domain as typed, from a field with the email keyboard', async () => {
    const api = fakeApi()
    api.state.setupTokens.add('setup')
    const { screen } = await renderApp('/setup#token=setup')

    const email = screen.getByLabelText('Your work email')
    await expect.element(email).toHaveAttribute('inputmode', 'email')
    await screen.getByLabelText('Organization name').fill('Bücher GmbH')
    await screen.getByLabelText('Your name').fill('Ana Kovač')
    await email.fill('ana@bücher.de')
    await screen.getByRole('button', { name: 'Create organization' }).click()

    await expect.element(screen.getByRole('heading', { name: 'Welcome, Ana Kovač' })).toBeVisible()
    expect(api.requestsTo('POST', '/api/auth/setup').map((request) => (request.body as { email: string }).email)).toEqual(['ana@bücher.de'])
  })

  it('explains a used setup link', async () => {
    fakeApi()
    const { screen } = await renderApp('/setup#token=used')

    await screen.getByLabelText('Organization name').fill('Example Ltd')
    await screen.getByLabelText('Your name').fill('Ana Kovač')
    await screen.getByLabelText('Your work email').fill('ana@example.com')
    await screen.getByRole('button', { name: 'Create organization' }).click()

    const heading = screen.getByRole('heading', { name: "This setup link can't be used" })
    await expect.element(heading).toBeVisible()
    await expect.element(heading).toHaveFocus()
  })

  it('asks for the link when the page is opened without one', async () => {
    fakeApi()
    const { screen } = await renderApp('/setup')

    await expect.element(screen.getByRole('heading', { name: 'Open the setup link' })).toBeVisible()
  })
})

describe('signed in', () => {
  it('signs out from the account menu', async () => {
    const api = fakeApi()
    api.state.me = ana
    const { screen, router } = await renderApp('/')

    await screen.getByRole('button', { name: /Ana Kovač/ }).click()
    await screen.getByRole('menuitem', { name: 'Sign out' }).click()

    await expect.element(screen.getByText(/Ask an administrator for a sign-in link/)).toBeVisible()
    expect(router.state.location.pathname).toBe('/sign-in')
    expect(api.requestsTo('POST', '/api/auth/sign-out')).toHaveLength(1)
  })

  it('goes to sign-in when the session ends while the page is open', async () => {
    const api = fakeApi()
    api.state.me = ana
    const { screen, router, queryClient } = await renderApp('/')
    await expect.element(screen.getByRole('heading', { name: 'Welcome, Ana Kovač' })).toBeVisible()

    api.state.me = null
    await expect(queryClient.query({ queryKey: ['probe'], queryFn: () => getMe(), retry: false })).rejects.toMatchObject({ status: 401 })

    await expect.element(screen.getByText(/Ask an administrator for a sign-in link/)).toBeVisible()
    expect(router.state.location.search).toEqual({ redirect: '/' })
  })

  it('says so, and keeps the person signed in, when signing out fails', async () => {
    const api = fakeApi()
    api.state.me = ana
    api.state.signOutFails = true
    const { screen, router } = await renderApp('/')

    await screen.getByRole('button', { name: /Ana Kovač/ }).click()
    await screen.getByRole('menuitem', { name: 'Sign out' }).click()

    await expect.element(screen.getByRole('alert')).toHaveTextContent('Signing out failed, so you are still signed in. Try again.')
    expect(router.state.location.pathname).toBe('/')
  })

  it('names the account button after the person, as it reads on screen', async () => {
    const api = fakeApi()
    api.state.me = ana

    const { screen } = await renderApp('/')

    await expect.element(screen.getByRole('button', { name: 'Ana Kovač ana@example.com' })).toBeVisible()
  })

  it('goes to sign-in when checking who is signed in finds the session ended', async () => {
    const api = fakeApi()
    api.state.me = ana
    const { screen, router, queryClient } = await renderApp('/')
    await expect.element(screen.getByRole('heading', { name: 'Welcome, Ana Kovač' })).toBeVisible()

    // As when the tab regains focus after another device signed this person in again, which ended this session.
    api.state.me = null
    await queryClient.refetchQueries({ queryKey: meQueryKey })

    await expect.element(screen.getByText(/Ask an administrator for a sign-in link/)).toBeVisible()
    expect(router.state.location.search).toEqual({ redirect: '/' })
  })

  it('shows the new person and forgets the old one when another tab signs in as someone else', async () => {
    const api = fakeApi()
    api.state.me = ana
    const { screen, queryClient } = await renderApp('/')
    await expect.element(screen.getByRole('heading', { name: 'Welcome, Ana Kovač' })).toBeVisible()
    queryClient.setQueryData(['/api/goals'], ["Ana's goals"])

    api.state.me = { ...ana, id: '0193b0c4-8a9e-7c3e-9a51-6f2d1c0b9e12', name: 'Bo Babić' }
    await queryClient.refetchQueries({ queryKey: meQueryKey })

    await expect.element(screen.getByRole('heading', { name: 'Welcome, Bo Babić' })).toBeVisible()
    expect(queryClient.getQueryData(['/api/goals'])).toBeUndefined()
  })

  it('does nothing about a 401 when nobody is signed in', async () => {
    fakeApi()
    const { screen, router, queryClient } = await renderApp('/sign-in')
    await expect.element(screen.getByText(/Ask an administrator for a sign-in link/)).toBeVisible()
    const invalidate = vi.spyOn(router, 'invalidate')

    await expect(queryClient.query({ queryKey: ['probe'], queryFn: () => getMe(), retry: false })).rejects.toMatchObject({ status: 401 })

    expect(invalidate).not.toHaveBeenCalled()
  })

  it('switches the theme from the account menu', async () => {
    const api = fakeApi()
    api.state.me = ana
    const { screen } = await renderApp('/')

    await screen.getByRole('button', { name: /Ana Kovač/ }).click()
    await screen.getByRole('menuitemradio', { name: 'Dark' }).click()
    expect(document.documentElement.classList.contains('dark')).toBe(true)
    expect(localStorage.getItem('theme')).toBe('dark')

    await screen.getByRole('menuitemradio', { name: 'Light' }).click()
    expect(document.documentElement.classList.contains('dark')).toBe(false)

    await screen.getByRole('menuitemradio', { name: 'System' }).click()
    expect(localStorage.getItem('theme')).toBeNull()
  })

  it('opens the navigation as a sheet on a phone', async () => {
    const api = fakeApi()
    api.state.me = ana
    await page.viewport(390, 844)
    const { screen } = await renderApp('/')
    await expect.element(screen.getByRole('heading', { name: 'Welcome, Ana Kovač' })).toBeVisible()
    await expect.element(screen.getByRole('button', { name: /Ana Kovač/ })).not.toBeInTheDocument()

    await screen.getByRole('button', { name: 'Show or hide the sidebar' }).click()

    await expect.element(screen.getByRole('dialog', { name: 'Navigation' })).toBeVisible()
    await expect.element(screen.getByRole('button', { name: /Ana Kovač/ })).toBeVisible()

    await screen.getByRole('link', { name: 'Home' }).click()
    await expect.element(screen.getByRole('dialog', { name: 'Navigation' })).not.toBeInTheDocument()
  })

  it('shows a page that does not exist as not found', async () => {
    const api = fakeApi()
    api.state.me = ana
    const { screen } = await renderApp('/no/such/page')

    await expect.element(screen.getByRole('main').getByRole('heading', { name: 'Page not found' })).toBeVisible()
    await expect.poll(() => document.title).toBe('Page not found · Performance Reviews')
  })

  it('shows an error page when the server fails, and recovers when asked to try again', async () => {
    const api = fakeApi()
    api.state.me = ana
    api.state.meFails = true
    const { screen } = await renderApp('/')

    // The query client retries a 500 twice, about three seconds in all.
    await expect
      .element(screen.getByText('Something went wrong on the server. Try again later.'), { timeout: 8000 })
      .toBeVisible()
    api.state.meFails = false
    await screen.getByRole('button', { name: 'Try again' }).click()

    await expect.element(screen.getByRole('heading', { name: 'Welcome, Ana Kovač' })).toBeVisible()
  })

  it('ignores a redirect parameter that is not text', async () => {
    fakeApi()
    const { screen, router } = await renderApp('/sign-in?redirect=42')

    await expect.element(screen.getByText(/Ask an administrator for a sign-in link/)).toBeVisible()
    expect(router.state.location.search).toEqual({})
  })
})

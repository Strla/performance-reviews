import type { Page } from '@playwright/test'
import { adminLink, expect, test } from './fixtures.ts'

// The tests run in order: the first sets up the organization, which needs a database where setup has not
// happened yet (`make e2e` starts one, and so does CI), and the second signs in as its admin.

test('the first admin sets up, signs out and signs back in with a sign-in link', async ({ page }) => {
  await test.step('set up the organization with the setup link', async () => {
    await page.goto(adminLink('setup-link'))
    await expect(page).toHaveURL(/\/setup$/)

    await page.getByLabel('Organization name').fill('Example Ltd')
    await page.getByLabel('Your name').fill('Ana Kovač')
    await page.getByLabel('Your work email').fill('ana@example.com')
    await page.getByRole('button', { name: 'Create organization' }).click()

    // Chromium can always make a passkey, with a phone if nothing else; the second test creates one.
    await expect(page.getByRole('heading', { name: 'Create a passkey' })).toBeVisible()
    await page.getByRole('button', { name: 'Not now' }).click()

    await expect(page.getByRole('heading', { name: 'Welcome, Ana Kovač' })).toBeVisible()
    await expect(page).toHaveTitle('Home · Performance Reviews')
  })

  await test.step('the session cookie cannot be read by scripts or sent by other sites', async () => {
    expect(await page.context().cookies()).toEqual([expect.objectContaining({ name: 'session', httpOnly: true, sameSite: 'Strict' })])
  })

  await test.step('sign out', async () => {
    await page.getByRole('button', { name: /Ana Kovač/ }).click()
    await page.getByRole('menuitem', { name: 'Sign out' }).click()

    await expect(page).toHaveURL(/\/sign-in$/)
    expect(await page.context().cookies()).toEqual([])

    await page.goto('/')
    await expect(page).toHaveURL(/\/sign-in\?redirect=%2F$/)
  })

  await test.step('sign in with a sign-in link and stay signed in after a reload', async () => {
    await page.goto(adminLink('login-link', 'ANA@example.com'))
    await expect(page).toHaveURL(/\/sign-in$/)
    await page.getByRole('button', { name: 'Continue' }).click()
    await page.getByRole('button', { name: 'Not now' }).click()

    await expect(page.getByRole('heading', { name: 'Welcome, Ana Kovač' })).toBeVisible()
    await page.reload()
    await expect(page.getByRole('heading', { name: 'Welcome, Ana Kovač' })).toBeVisible()
  })
})

test('the admin creates a passkey after a sign-in link, signs in with it, and deletes it', async ({ page, browserProblems }) => {
  // Chromium's virtual authenticator: a platform authenticator with user verification that answers at once.
  const cdp = await page.context().newCDPSession(page)
  await cdp.send('WebAuthn.enable', { enableUI: false })
  const { authenticatorId } = await cdp.send('WebAuthn.addVirtualAuthenticator', {
    options: {
      protocol: 'ctap2',
      ctap2Version: 'ctap2_1',
      transport: 'internal',
      hasResidentKey: true,
      hasUserVerification: true,
      isUserVerified: true,
      automaticPresenceSimulation: true,
    },
  })

  await test.step('sign in with a link and create a passkey', async () => {
    await page.goto(adminLink('login-link', 'ana@example.com'))
    await page.getByRole('button', { name: 'Continue' }).click()

    await expect(page.getByRole('heading', { name: 'Create a passkey' })).toBeVisible()
    await page.getByRole('button', { name: 'Create a passkey' }).click()

    await expect(page.getByRole('heading', { name: 'Your passkey is ready' })).toBeVisible()
    const { credentials } = await cdp.send('WebAuthn.getCredentials', { authenticatorId })
    expect(credentials).toEqual([expect.objectContaining({ isResidentCredential: true, rpId: 'localhost' })])

    await page.getByRole('button', { name: 'Continue' }).click()
    await expect(page.getByRole('heading', { name: 'Welcome, Ana Kovač' })).toBeVisible()
  })

  const passkeyRow = () => page.getByRole('list', { name: 'Passkeys' }).getByRole('listitem')

  await test.step('the Security page lists it', async () => {
    await page.getByRole('button', { name: /Ana Kovač/ }).click()
    await page.getByRole('menuitem', { name: 'Security' }).click()

    await expect(page).toHaveURL(/\/settings\/security$/)
    await expect(passkeyRow()).toHaveCount(1)
    await expect(passkeyRow()).toContainText('Not used yet')
  })

  await test.step('sign out and sign back in with the passkey', async () => {
    await signOut(page)
    await page.getByRole('button', { name: 'Sign in with a passkey' }).click()

    await expect(page.getByRole('heading', { name: 'Welcome, Ana Kovač' })).toBeVisible()
    await page.goto('/settings/security')
    await expect(passkeyRow()).toContainText('Last used today')
  })

  await test.step('delete it, after which it signs no one in', async () => {
    await page.getByRole('button', { name: /^Actions for / }).click()
    await page.getByRole('menuitem', { name: 'Delete' }).click()
    const dialog = page.getByRole('alertdialog')
    await expect(dialog).toContainText('This is your only passkey.')
    await dialog.getByRole('button', { name: 'Delete passkey' }).click()

    await expect(page.getByText('No passkeys yet')).toBeVisible()

    await signOut(page)
    // The authenticator still has the passkey, so the browser offers it and the server refuses it.
    await page.getByRole('button', { name: 'Sign in with a passkey' }).click()
    await expect(page.getByText("This passkey couldn't sign you in", { exact: false })).toBeVisible()

    // Chromium logs the refusal, a 403, as a failed resource load; that one was expected.
    const refusal = (problem: string) => problem.includes('status of 403') && problem.includes('/api/auth/passkey')
    expect(browserProblems.filter(refusal)).toHaveLength(1)
    browserProblems.splice(0, browserProblems.length, ...browserProblems.filter((problem) => !refusal(problem)))
  })
})

async function signOut(page: Page) {
  await page.getByRole('button', { name: /Ana Kovač/ }).click()
  await page.getByRole('menuitem', { name: 'Sign out' }).click()
  await expect(page).toHaveURL(/\/sign-in$/)
}

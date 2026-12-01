import type { Page } from '@playwright/test'
import { addVirtualAuthenticator, adminLink, expect, test } from './fixtures.ts'

// The tests run in order: the first sets up the organization, which needs a database where setup has not
// happened yet (`make e2e` starts one, and so does CI), and the second signs in as its admin.

test('the first admin sets up, signs out and signs back in with a sign-in link', async ({ page }) => {
  await addVirtualAuthenticator(page)

  await test.step('set up the organization with the setup link', async () => {
    await page.goto(adminLink('setup-link'))
    await expect(page).toHaveURL(/\/setup$/)

    await page.getByLabel('Organization name').fill('Example Ltd')
    await page.getByLabel('Your name').fill('Ana Kovač')
    await page.getByLabel('Your work email').fill('ana@example.com')
    await page.getByRole('button', { name: 'Create organization' }).click()

    // The browser can make a passkey, so the app suggests one; the second test creates it.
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
    // The session cookie is gone. The sign-in page may already have set the cookie of its passkey suggestions.
    expect((await page.context().cookies()).map(({ name }) => name)).not.toContain('session')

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
  const authenticator = await addVirtualAuthenticator(page)

  await test.step('sign in with a link and create a passkey', async () => {
    await page.goto(adminLink('login-link', 'ana@example.com'))
    await page.getByRole('button', { name: 'Continue' }).click()

    await expect(page.getByRole('heading', { name: 'Create a passkey' })).toBeVisible()
    await page.getByRole('button', { name: 'Create a passkey' }).click()

    await expect(page.getByRole('heading', { name: 'Your passkey is ready' })).toBeVisible()
    expect(await authenticator.credentials()).toEqual([expect.objectContaining({ isResidentCredential: true, rpId: 'localhost' })])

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

  await test.step('sign out, and the email field\'s passkey suggestions sign her back in', async () => {
    // Chromium's virtual authenticator answers the field's suggestions at once, as if she picked her passkey.
    await page.getByRole('button', { name: /Ana Kovač/ }).click()
    await page.getByRole('menuitem', { name: 'Sign out' }).click()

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
    // The authenticator still has the passkey: the field's suggestions offer it and the server refuses it,
    // once. The button sends it again, and its failure offers the suggestions once more, which the virtual
    // authenticator answers at once, where a person would have to pick it: three refusals, then no more.
    await expect(page.getByText("This passkey couldn't sign you in", { exact: false })).toBeVisible()
    await page.getByRole('button', { name: 'Sign in with a passkey' }).click()
    await expect(page.getByText("This passkey couldn't sign you in", { exact: false })).toBeVisible()

    // Chromium logs each refusal, a 403, as a failed resource load; those three were expected.
    const refusal = (problem: string) => problem.includes('status of 403') && problem.includes('/api/auth/passkey')
    await expect.poll(() => browserProblems.filter(refusal)).toHaveLength(3)
    await page.waitForTimeout(1000)
    expect(browserProblems.filter(refusal)).toHaveLength(3)
    browserProblems.splice(0, browserProblems.length, ...browserProblems.filter((problem) => !refusal(problem)))
  })
})

async function signOut(page: Page) {
  await page.getByRole('button', { name: /Ana Kovač/ }).click()
  await page.getByRole('menuitem', { name: 'Sign out' }).click()
  await expect(page).toHaveURL(/\/sign-in$/)
}

// Mailpit catches the stack's email; its API gives the tests the codes the app sends.
const mailpit = process.env.E2E_MAILPIT_URL

async function latestCode(page: Page, to: string): Promise<string> {
  const search = await page.request.get(`${mailpit}/api/v1/search?query=${encodeURIComponent(`to:"${to}"`)}`)
  const { messages } = (await search.json()) as { messages: { ID: string }[] }
  if (messages.length === 0) return ''

  const message = await page.request.get(`${mailpit}/api/v1/message/${messages[0]!.ID}`)
  const { Text } = (await message.json()) as { Text: string }
  return /^(\d{6}) is your sign-in code/.exec(Text)?.[1] ?? ''
}

test('the admin signs in with a code sent by email', async ({ page }) => {
  test.skip(!mailpit, 'Set E2E_MAILPIT_URL to the stack’s Mailpit, as make e2e and CI do.')
  await addVirtualAuthenticator(page)
  await page.request.delete(`${mailpit}/api/v1/messages`)

  await test.step('ask for a code', async () => {
    await page.goto('/sign-in')
    await page.getByRole('textbox', { name: 'Email' }).fill('Ana@Example.com')
    await page.getByRole('button', { name: 'Email me a code' }).click()

    await expect(page.getByRole('heading', { name: 'Check your email' })).toBeVisible()
    await expect(page).toHaveURL(/\/sign-in\/code$/)
  })

  await test.step('sign in with the code from the email', async () => {
    let code = ''
    await expect.poll(async () => (code = await latestCode(page, 'ana@example.com')), { timeout: 15_000 }).toMatch(/^\d{6}$/)

    await page.getByRole('textbox', { name: 'Code' }).fill(`${code.slice(0, 3)} ${code.slice(3)}`)
    await page.getByRole('button', { name: 'Sign in' }).click()

    // Ana deleted her passkey in the test before, so the app suggests one again.
    await expect(page.getByRole('heading', { name: 'Create a passkey' })).toBeVisible()
    await page.getByRole('button', { name: 'Not now' }).click()
    await expect(page.getByRole('heading', { name: 'Welcome, Ana Kovač' })).toBeVisible()
  })
})

// The name the app gives its identity provider, Dex, which the stack runs with the sso profile.
const singleSignOn = process.env.E2E_SINGLE_SIGN_ON

// Signs in on Dex's login page; every test user's password is "password" (web/e2e/dex.yaml).
async function signInAtDex(page: Page, email: string) {
  await expect(page).toHaveURL(/^http:\/\/dex:15556\/dex\//)
  await page.locator('#login').fill(email)
  await page.locator('#password').fill('password')
  await page.getByRole('button', { name: 'Login' }).click()
}

test('the admin signs in with single sign-on, which links her account by its verified address', async ({ page }) => {
  test.skip(!singleSignOn, 'Set E2E_SINGLE_SIGN_ON to the name the stack gives Dex, as make e2e and CI do.')
  await addVirtualAuthenticator(page)

  await test.step('sign in at the provider and come back to the page she was going to', async () => {
    await page.goto('/settings/security')
    await expect(page).toHaveURL(/\/sign-in\?redirect=%2Fsettings%2Fsecurity$/)
    await page.getByRole('button', { name: `Sign in with ${singleSignOn}` }).click()
    await signInAtDex(page, 'ana@example.com')

    // No step suggesting a passkey: single sign-on is her everyday way in.
    await expect(page).toHaveURL(/\/settings\/security$/)
    await expect(page).toHaveTitle('Security · Performance Reviews')
  })

  await test.step('the redirect back needed the one Lax cookie, and the session cookie stays Strict', async () => {
    const cookies = await page.context().cookies('http://localhost')
    expect(cookies).toEqual(
      expect.arrayContaining([
        expect.objectContaining({ name: 'session', httpOnly: true, sameSite: 'Strict' }),
        expect.objectContaining({ name: 'sso', httpOnly: true, sameSite: 'Lax' }),
      ]),
    )
  })

  await test.step('an account whose address the provider did not verify signs no one in', async () => {
    await signOut(page)
    await page.getByRole('button', { name: `Sign in with ${singleSignOn}` }).click()
    await signInAtDex(page, 'bo@example.com')

    await expect(page).toHaveURL(/\/sign-in$/)
    await expect(page.getByText(`${singleSignOn} didn't confirm that the account's email address is yours`, { exact: false })).toBeVisible()
  })

  await test.step('the linked account signs in again', async () => {
    await page.getByRole('button', { name: `Sign in with ${singleSignOn}` }).click()
    await signInAtDex(page, 'ana@example.com')
    await expect(page.getByRole('heading', { name: 'Welcome, Ana Kovač' })).toBeVisible()
  })
})

test('the admin adds a department and a person in it, opens their page and deactivates them', async ({ page }) => {
  await addVirtualAuthenticator(page)

  await test.step('sign in and open Departments', async () => {
    await page.goto(adminLink('login-link', 'ana@example.com'))
    await page.getByRole('button', { name: 'Continue' }).click()
    await page.getByRole('button', { name: 'Not now' }).click()
    await page.getByRole('link', { name: 'Departments' }).click()
    await expect(page).toHaveTitle('Departments · Performance Reviews')
  })

  await test.step('add a department', async () => {
    await page.getByRole('textbox', { name: 'Department name' }).fill('Engineering')
    await page.getByRole('button', { name: 'Add department' }).click()
    await expect(page.getByRole('list', { name: 'Departments' })).toContainText('Engineering')
  })

  await test.step('add a person in it, reporting to Ana', async () => {
    await page.getByRole('link', { name: 'People', exact: true }).click()
    await page.getByRole('button', { name: 'Add person' }).click()
    const dialog = page.getByRole('dialog', { name: 'Add a person' })
    await dialog.getByRole('textbox', { name: 'Name' }).fill('Cy Babić')
    await dialog.getByRole('textbox', { name: 'Work email' }).fill('Cy@xn--bcher-kva.de')
    await dialog.getByRole('textbox', { name: 'Job title' }).fill('Engineer')
    await dialog.getByRole('combobox', { name: 'Department' }).selectOption({ label: 'Engineering' })
    await dialog.getByRole('combobox', { name: 'Manager' }).fill('kovac')
    await page.getByRole('option', { name: /Ana Kovač/ }).click()
    await dialog.getByRole('button', { name: 'Add person' }).click()

    const row = page.getByRole('row', { name: /^Cy Babić/ })
    await expect(row).toContainText('Cy@bücher.de')
    await expect(row).toContainText('Engineering')
    await expect(row).toContainText('Ana Kovač')
  })

  await test.step('open their page, and deactivate them', async () => {
    await page.getByRole('link', { name: 'Cy Babić' }).click()
    await expect(page.getByRole('heading', { name: 'Cy Babić', level: 1 })).toBeVisible()
    await expect(page.getByRole('region', { name: 'Details' })).toContainText('Ana Kovač')

    await page.getByRole('button', { name: 'More actions for Cy Babić' }).click()
    await page.getByRole('menuitem', { name: 'Deactivate' }).click()
    await page.getByRole('alertdialog').getByRole('button', { name: 'Deactivate' }).click()
    await expect(page.getByRole('region', { name: 'Details' })).toContainText('Deactivated')
  })

  await test.step('find both changes in their history, and the server on the Status page', async () => {
    await page.getByRole('button', { name: 'More actions for Cy Babić' }).click()
    await page.getByRole('menuitem', { name: 'See history' }).click()
    await expect(page).toHaveTitle('Audit log · Performance Reviews')
    const rows = page.getByRole('table', { name: 'Events, newest first' }).getByRole('row')
    await expect(rows).toHaveCount(3)
    await expect(rows.nth(1)).toContainText('Deactivated Cy Babić')
    await expect(rows.nth(2)).toContainText('Added Cy Babić')
    for (const row of [rows.nth(1), rows.nth(2)]) await expect(row).toContainText(/Ana Kovačfrom \S+/)

    await page.getByRole('navigation', { name: 'Admin' }).getByRole('link', { name: 'Status' }).click()
    await expect(page.getByRole('region', { name: 'Findings' })).toBeVisible()
    await expect(page.getByText(/^19\./)).toBeVisible()
  })
})

// A company of 30 in three levels, saved as Excel in Croatia saves "CSV UTF-8": a byte-order mark, semicolons and
// CRLF. Reports come before their managers.
function thirtyPeopleCsv(): string {
  const lines = ['﻿Email;Name;Job title;Department;Manager email']
  for (let i = 29; i >= 0; i--) {
    const id = String(i).padStart(2, '0')
    const manager = i >= 10 ? `p${String((i % 3) + 1).padStart(2, '0')}@import.example` : i >= 1 ? 'p00@import.example' : ''
    lines.push(`p${id}@import.example;Osoba ${id} Šarić;Inženjer;Engineering;${manager}`)
  }
  return lines.join('\r\n') + '\r\n'
}

test('the admin imports a CSV of 30 people with managers', async ({ page }) => {
  await addVirtualAuthenticator(page)

  await test.step('sign in and open Import people', async () => {
    await page.goto(adminLink('login-link', 'ana@example.com'))
    await page.getByRole('button', { name: 'Continue' }).click()
    await page.getByRole('button', { name: 'Not now' }).click()
    await page.getByRole('link', { name: 'Import people' }).click()
    await expect(page).toHaveTitle('Import people · Performance Reviews')
  })

  await test.step('choose the file and check its preview', async () => {
    await page.getByLabel('Choose a CSV file').setInputFiles({ name: 'people.csv', mimeType: 'text/csv', buffer: Buffer.from(thirtyPeopleCsv()) })
    await expect(page.getByRole('heading', { name: '30 rows: 30 to add, 0 to update, 0 unchanged, 0 with problems.' })).toBeVisible()
    await expect(page.getByRole('row', { name: /^31 Osoba 00 Šarić/ })).toContainText('Adds them')
  })

  await test.step('import it, and find the people with their managers', async () => {
    await page.getByRole('button', { name: 'Import 30 people' }).click()
    await expect(page.getByRole('heading', { name: 'Imported' })).toBeFocused()
    await expect(page.getByText('30 added, 0 updated, 0 unchanged.')).toBeVisible()

    await page.getByRole('link', { name: 'See the people' }).click()
    await expect(page.getByRole('status').filter({ hasText: 'people' })).toHaveText('31 people')
    await page.getByRole('searchbox', { name: 'Search' }).fill('osoba 29')
    await page.getByRole('link', { name: 'Osoba 29 Šarić' }).click()
    await expect(page.getByRole('region', { name: 'Details' })).toContainText('Osoba 00 Šarić›Osoba 03 Šarić')
  })
})

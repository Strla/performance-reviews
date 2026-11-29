import { adminLink, expect, test } from './fixtures.ts'

// Needs a database where setup has not happened yet: `make e2e` starts one, and so does CI.
test('the first admin sets up, signs out and signs back in with a sign-in link', async ({ page }) => {
  await test.step('set up the organization with the setup link', async () => {
    await page.goto(adminLink('setup-link'))
    await expect(page).toHaveURL(/\/setup$/)

    await page.getByLabel('Organization name').fill('Example Ltd')
    await page.getByLabel('Your name').fill('Ana Kovač')
    await page.getByLabel('Your work email').fill('ana@example.com')
    await page.getByRole('button', { name: 'Create organization' }).click()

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

    await expect(page.getByRole('heading', { name: 'Welcome, Ana Kovač' })).toBeVisible()
    await page.reload()
    await expect(page.getByRole('heading', { name: 'Welcome, Ana Kovač' })).toBeVisible()
  })
})

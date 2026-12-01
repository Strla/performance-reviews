import { afterEach, beforeEach, describe, expect, it } from 'vitest'
import { page, userEvent } from 'vitest/browser'
import { ana, fakeApi } from '@/test/fake-api'
import { canMakePasskeys, renderApp, resetBrowser } from '@/test/render-app'

beforeEach(() => {
  canMakePasskeys(false)
})

afterEach(resetBrowser)

// What the route announcer last said, which screen readers read out.
const announced = () => document.querySelector('[aria-live="assertive"]')?.textContent ?? ''

describe('moving between pages', () => {
  it('says nothing about the first page, which the browser announces, and leaves focus alone', async () => {
    const api = fakeApi()
    api.state.me = ana
    const { screen } = await renderApp('/')

    await expect.element(screen.getByRole('heading', { name: 'Welcome, Ana Kovač' })).toBeVisible()
    expect(announced()).toBe('')
    expect(document.activeElement).toBe(document.body)
  })

  it('announces a page opened from a link that stays, and keeps focus where it was', async () => {
    const api = fakeApi()
    api.state.me = ana
    const { screen, router } = await renderApp('/')

    await screen.getByRole('button', { name: /Ana Kovač/ }).click()
    await screen.getByRole('menuitem', { name: 'Security' }).click()

    await expect.element(screen.getByRole('heading', { name: 'Security', level: 1 })).toBeVisible()
    expect(router.state.location.pathname).toBe('/settings/security')
    // The menu closed after its link was followed, and gave focus back to its button.
    await expect.element(screen.getByRole('menu')).not.toBeInTheDocument()
    await expect.element(screen.getByRole('button', { name: /Ana Kovač/ })).toHaveFocus()
    await expect.poll(announced).toBe('Security · Performance Reviews')

    await screen.getByRole('link', { name: 'Home' }).click()

    await expect.element(screen.getByRole('heading', { name: 'Welcome, Ana Kovač' })).toBeVisible()
    await expect.element(screen.getByRole('link', { name: 'Home' })).toHaveFocus()
    await expect.poll(announced).toBe('Home · Performance Reviews')
  })

  it('moves focus to the new page’s heading when what had focus is gone', async () => {
    canMakePasskeys(true)
    const api = fakeApi()
    api.state.me = ana
    const { screen } = await renderApp('/create-passkey')

    await screen.getByRole('button', { name: 'Not now' }).click()

    const heading = screen.getByRole('heading', { name: 'Welcome, Ana Kovač' })
    await expect.element(heading).toHaveFocus()
    expect(announced()).toBe('')
    // The heading takes focus from scripts only; Tab goes on from there to what follows it.
    expect(heading.element().tabIndex).toBe(-1)
  })

  it('leaves a page that moved focus to its heading itself as it is', async () => {
    const api = fakeApi()
    api.state.emailCodes = true
    const { screen } = await renderApp('/sign-in')

    await userEvent.fill(screen.getByRole('textbox', { name: 'Email' }), 'ana@example.com')
    await screen.getByRole('button', { name: 'Email me a code' }).click()

    await expect.element(screen.getByRole('heading', { name: 'Check your email' })).toHaveFocus()
    expect(announced()).toBe('')
  })
})

describe('the sidebar on a phone', () => {
  it('has a button that closes it', async () => {
    const api = fakeApi()
    api.state.me = ana
    await page.viewport(390, 800)
    const { screen } = await renderApp('/')

    await screen.getByRole('button', { name: 'Show or hide the sidebar' }).first().click()
    const sheet = screen.getByRole('dialog')
    await expect.element(sheet).toBeVisible()

    await sheet.getByRole('button', { name: 'Close' }).click()

    await expect.element(sheet).not.toBeInTheDocument()
  })
})

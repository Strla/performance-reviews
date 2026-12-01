import axe from 'axe-core'
import { afterEach, beforeEach, describe, expect, it } from 'vitest'
import { page, userEvent } from 'vitest/browser'
import { animationsDone } from '@/test/animations'
import { seedPasskey, virtualAuthenticator } from '@/test/authenticator'
import { ana, anaPerson, auditEvent, fakeApi, personNamed } from '@/test/fake-api'
import { canMakePasskeys, renderApp, resetBrowser } from '@/test/render-app'

// The app's screens, checked with axe-core for WCAG 2.2 A and AA and axe's best practices, in both themes.
// Colour contrast is among the checks, so a token change that drops below 4.5:1 fails here.

const tags = ['wcag2a', 'wcag2aa', 'wcag21a', 'wcag21aa', 'wcag22aa', 'best-practice']

// Waits for the dialogs' opening animations, then lists what axe finds wrong. An open menu or a combobox's list
// sits at the end of the page, outside the landmarks, as popups that open over a page do; axe's best-practice
// region rule, which wants all content in landmarks, runs without them, and every other rule with them.
async function violations() {
  await animationsDone()
  const all = await axe.run(document, { runOnly: { type: 'tag', values: tags }, rules: { region: { enabled: false } } })
  const regions = await axe.run({ include: [['body']], exclude: [['[role="menu"]'], ['[role="listbox"]']] }, { runOnly: { type: 'rule', values: ['region'] } })

  return [...all.violations, ...regions.violations].map(({ id, nodes }) => `${id}: ${nodes.map((node) => node.target.join(' ')).join(', ')}`)
}

beforeEach(() => {
  canMakePasskeys(true)
})

afterEach(resetBrowser)

describe.each(['light', 'dark'])('in the %s theme', (theme) => {
  beforeEach(() => {
    document.documentElement.classList.toggle('dark', theme === 'dark')
  })

  it('the sign-in page, also with an error', async () => {
    fakeApi()
    await virtualAuthenticator()
    const { screen } = await renderApp('/sign-in')
    await expect.element(screen.getByRole('button', { name: 'Sign in with a passkey' })).toBeVisible()
    expect(await violations()).toEqual([])

    await screen.getByRole('button', { name: 'Sign in with a passkey' }).click()
    await expect.element(screen.getByText("didn't finish", { exact: false })).toBeVisible()
    expect(await violations()).toEqual([])
  })

  it('the sign-in page with email codes, and the code step with its errors', async () => {
    const api = fakeApi()
    api.state.emailCodes = true
    const { screen } = await renderApp('/sign-in')
    await expect.element(screen.getByRole('textbox', { name: 'Email' })).toBeVisible()
    expect(await violations()).toEqual([])

    await screen.getByRole('button', { name: 'Email me a code' }).click()
    await expect.element(screen.getByRole('textbox', { name: 'Email' })).toHaveAttribute('aria-invalid', 'true')
    expect(await violations()).toEqual([])

    await userEvent.fill(screen.getByRole('textbox', { name: 'Email' }), 'ana@example.com')
    await screen.getByRole('button', { name: 'Email me a code' }).click()
    await expect.element(screen.getByRole('heading', { name: 'Check your email' })).toBeVisible()
    expect(await violations()).toEqual([])

    await userEvent.fill(screen.getByRole('textbox', { name: 'Code' }), '111111')
    await screen.getByRole('button', { name: 'Sign in' }).click()
    await expect.element(screen.getByRole('textbox', { name: 'Code' })).toHaveAttribute('aria-invalid', 'true')
    expect(await violations()).toEqual([])
  })

  it('the sign-in page with single sign-on, also with a reason it came back', async () => {
    const api = fakeApi()
    api.state.emailCodes = true
    api.state.singleSignOn = 'Acme SSO'
    const { screen } = await renderApp('/sign-in?sso=no-account')
    await expect.element(screen.getByText("can't sign in here", { exact: false })).toBeVisible()
    expect(await violations()).toEqual([])
  })

  it('a sign-in link', async () => {
    const api = fakeApi()
    api.state.signInTokens.add('good')
    const { screen } = await renderApp('/sign-in#token=good')
    await expect.element(screen.getByRole('button', { name: 'Continue' })).toBeVisible()
    expect(await violations()).toEqual([])
  })

  it('setup with its errors', async () => {
    const api = fakeApi()
    api.state.setupTokens.add('setup')
    const { screen } = await renderApp('/setup#token=setup')
    await screen.getByRole('button', { name: 'Create organization' }).click()
    await expect.element(screen.getByLabelText('Organization name')).toHaveAttribute('aria-invalid', 'true')
    expect(await violations()).toEqual([])
  })

  it('home and the account menu, also after a failed sign-out', async () => {
    const api = fakeApi()
    api.state.me = ana
    api.state.signOutFails = true
    const { screen } = await renderApp('/')
    await expect.element(screen.getByRole('heading', { name: 'Welcome, Ana Kovač' })).toBeVisible()
    expect(await violations()).toEqual([])

    await screen.getByRole('button', { name: /Ana Kovač/ }).click()
    expect(await violations()).toEqual([])

    await screen.getByRole('menuitem', { name: 'Sign out' }).click()
    await expect.element(screen.getByRole('menuitem', { name: /Signing out failed/ })).toBeVisible()
    expect(await violations()).toEqual([])
  })

  it('the Security page and its menus and dialogs', async () => {
    const api = fakeApi()
    api.state.me = ana
    await virtualAuthenticator()
    await seedPasskey(api, { name: 'Laptop' })
    const { screen } = await renderApp('/settings/security')
    await expect.element(screen.getByRole('list', { name: 'Passkeys' })).toBeVisible()
    expect(await violations()).toEqual([])

    await screen.getByRole('button', { name: 'Actions for Laptop' }).click()
    expect(await violations()).toEqual([])

    await screen.getByRole('menuitem', { name: 'Rename' }).click()
    const rename = screen.getByRole('dialog', { name: 'Rename passkey' })
    await rename.getByLabelText('Name').clear()
    await rename.getByRole('button', { name: 'Save' }).click()
    await expect.element(rename.getByText('This field is required.')).toBeVisible()
    expect(await violations()).toEqual([])

    await rename.getByRole('button', { name: 'Cancel' }).click()
    await expect.element(rename).not.toBeInTheDocument()
    await screen.getByRole('button', { name: 'Actions for Laptop' }).click()
    await screen.getByRole('menuitem', { name: 'Delete' }).click()
    await expect.element(screen.getByRole('alertdialog')).toBeVisible()
    expect(await violations()).toEqual([])
  })

  it('the Security page asking to sign in again', async () => {
    const api = fakeApi()
    api.state.me = ana
    api.state.staleSession = true
    await virtualAuthenticator()
    const { screen } = await renderApp('/settings/security')
    await screen.getByRole('button', { name: 'Add a passkey' }).click()
    await expect.element(screen.getByRole('link', { name: 'Sign in again' })).toBeVisible()
    expect(await violations()).toEqual([])
  })

  it('the step that suggests a passkey', async () => {
    const api = fakeApi()
    api.state.me = ana
    const { screen } = await renderApp('/create-passkey')
    await expect.element(screen.getByRole('heading', { name: 'Create a passkey' })).toBeVisible()
    expect(await violations()).toEqual([])
  })

  it('the page for an unknown address', async () => {
    const api = fakeApi()
    api.state.me = ana
    const { screen } = await renderApp('/nope')
    await expect.element(screen.getByRole('heading', { name: 'Page not found' })).toBeVisible()
    expect(await violations()).toEqual([])
  })

  it('the People list, the person form with its manager picker and an error', async () => {
    const api = peopleApi()
    const { screen } = await renderApp('/people')
    await expect.element(screen.getByRole('columnheader', { name: 'Name' })).toBeVisible()
    expect(await violations()).toEqual([])

    await screen.getByRole('button', { name: 'Add person' }).click()
    const dialog = screen.getByRole('dialog', { name: 'Add a person' })
    await dialog.getByRole('button', { name: 'Add person' }).click()
    await expect.element(dialog.getByRole('textbox', { name: 'Name' })).toHaveAttribute('aria-invalid', 'true')
    expect(await violations()).toEqual([])

    await userEvent.fill(dialog.getByRole('combobox', { name: 'Manager' }), 'a')
    await expect.element(screen.getByRole('option').first()).toBeVisible()
    expect(await violations()).toEqual([])
    expect(api.state.people).toHaveLength(3)
  })

  it('a person page and its deactivate dialog', async () => {
    const api = peopleApi()
    const { screen } = await renderApp(`/people/${api.state.people[1]!.id}`)
    await expect.element(screen.getByRole('heading', { name: 'Bo Horvat', level: 1 })).toBeVisible()
    expect(await violations()).toEqual([])

    await screen.getByRole('button', { name: 'More actions for Bo Horvat' }).click()
    await screen.getByRole('menuitem', { name: 'Deactivate' }).click()
    await expect.element(screen.getByRole('alertdialog')).toBeVisible()
    expect(await violations()).toEqual([])
  })

  it('the Departments page', async () => {
    peopleApi()
    const { screen } = await renderApp('/admin/departments')
    await expect.element(screen.getByRole('list', { name: 'Departments' })).toBeVisible()
    expect(await violations()).toEqual([])
  })

  it('the Import page with a preview that has problems and warnings', async () => {
    const api = peopleApi()
    api.state.importPreviews.push({
      delimiter: ';',
      problems: [],
      warnings: [{ code: 'ignored-columns', value: 'Hire date' }],
      rows: [
        { line: 2, email: 'cy@example.com', name: 'Cy', action: 'create', changes: [], problems: [], warnings: [{ code: 'new-department', value: 'Sales' }] },
        { line: 3, email: 'di@example.com', name: 'Di', action: 'error', changes: [], problems: [{ code: 'manager-self', field: 'manager_email' }], warnings: [] },
      ],
      newDepartments: ['Sales'],
      summary: { create: 1, update: 0, unchanged: 0, errors: 1, warnings: 2 },
      planHash: 'hash',
    })
    const { screen } = await renderApp('/admin/import')
    await expect.element(screen.getByRole('heading', { name: 'Import people', level: 1 })).toBeVisible()
    expect(await violations()).toEqual([])

    await userEvent.upload(screen.getByLabelText('Choose a CSV file'), new File(['email;name\n'], 'people.csv', { type: 'text/csv' }))
    await expect.element(screen.getByText("A person can't be their own manager.")).toBeVisible()
    expect(await violations()).toEqual([])
  })

  it('the Audit log with events, filters and more to show', async () => {
    const api = peopleApi()
    const bo = api.state.people[1]!
    api.state.auditPageSize = 1
    api.state.auditEvents = [
      auditEvent(0, { action: 'person.updated', subjectId: bo.id, subjectName: bo.name, clientIp: '192.0.2.7', details: { fields: ['title'] } }),
      auditEvent(1, { action: 'person.role_changed', subjectId: bo.id, subjectName: bo.name, details: { from: 'member', to: 'admin', source: 'import' } }),
      auditEvent(2, { action: 'audit_log.purged', actorType: 'system', actorId: undefined, actorName: undefined, subjectType: 'organization', details: { events: 3 } }),
    ]
    const { screen } = await renderApp(`/admin/audit-log?person=${bo.id}`)
    await expect.element(screen.getByRole('button', { name: 'Show older events' })).toBeVisible()
    expect(await violations()).toEqual([])
  })

  it('the Status page with findings and failed jobs', async () => {
    const api = peopleApi()
    api.state.status = {
      ...api.state.status,
      email: { configured: false },
      jobs: {
        available: 1,
        running: 0,
        retryable: 1,
        scheduled: 0,
        discarded: 1,
        oldestWaitingSeconds: 600,
        recentFailures: [
          { kind: 'send_security_notice', attempt: 5, maxAttempts: 5, at: '2026-12-02T08:30:00Z', error: 'dial tcp: connection refused', discarded: true },
          { kind: 'send_sign_in_code', attempt: 2, maxAttempts: 5, at: '2026-12-02T08:20:00Z', error: 'timeout', discarded: false },
        ],
      },
    }
    const { screen } = await renderApp('/admin/status')
    await expect.element(screen.getByRole('heading', { name: 'Recent failures' })).toBeVisible()
    expect(await violations()).toEqual([])
  })

  it('the sidebar on a phone', async () => {
    const api = fakeApi()
    api.state.me = ana
    await page.viewport(320, 640)
    const { screen } = await renderApp('/settings/security')
    await screen.getByRole('button', { name: 'Show or hide the sidebar' }).first().click()
    await expect.element(screen.getByRole('dialog', { name: 'Navigation' })).toBeVisible()
    expect(await violations()).toEqual([])
  })
})

// Ana, admin, with Bo, an engineer reporting to her, and Cy, who reports to Bo.
function peopleApi() {
  const api = fakeApi()
  api.state.me = ana
  const engineering = { id: crypto.randomUUID(), name: 'Engineering' }
  const bo = personNamed('Bo Horvat', { title: 'Engineer', departmentId: engineering.id, managerId: anaPerson.id })
  api.state.departments = [engineering]
  api.state.people = [{ ...anaPerson }, bo, personNamed('Cy Babić', { managerId: bo.id })]
  return api
}

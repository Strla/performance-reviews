import { afterEach, beforeEach, describe, expect, it } from 'vitest'
import { userEvent } from 'vitest/browser'
import { ana, anaPerson, auditEvent, fakeApi, personNamed } from '@/test/fake-api'
import { canMakePasskeys, renderApp, resetBrowser } from '@/test/render-app'

beforeEach(() => {
  canMakePasskeys(false)
})

afterEach(resetBrowser)

const bo = personNamed('Bo Babić')

function adminApi() {
  const api = fakeApi()
  api.state.me = ana
  api.state.people = [{ ...anaPerson }, bo]
  return api
}

const rows = () => [...document.querySelectorAll('tbody tr')].map((row) => row.textContent)

describe('the audit log', () => {
  it('reads each event as a sentence, with who did it, from where and when', async () => {
    const api = adminApi()
    api.state.auditEvents = [
      auditEvent(0, {
        action: 'person.updated',
        subjectId: bo.id,
        subjectName: bo.name,
        clientIp: '192.0.2.7',
        details: { fields: ['title', 'manager_id'] },
      }),
      auditEvent(1, { action: 'person.role_changed', subjectId: bo.id, subjectName: bo.name, details: { from: 'member', to: 'admin', source: 'import' } }),
      auditEvent(2, { action: 'department.renamed', subjectType: 'department', subjectId: crypto.randomUUID(), subjectName: 'Sales', details: { from: 'Sale', to: 'Sales' } }),
      auditEvent(3, { action: 'department.deleted', subjectType: 'department', subjectId: crypto.randomUUID(), details: { name: 'Legal' } }),
      auditEvent(4, { action: 'sign_in_link.created', actorType: 'cli', actorId: undefined, actorName: undefined, subjectId: bo.id, subjectName: bo.name }),
      auditEvent(5, { action: 'person.deactivated', subjectId: crypto.randomUUID(), details: { reports_moved: ['a', 'b'] } }),
      auditEvent(6, { action: 'audit_log.purged', actorType: 'system', actorId: undefined, actorName: undefined, subjectType: 'organization', details: { events: 1 } }),
      auditEvent(7, { action: 'people_import.applied', subjectType: 'organization', details: { created: 3, updated: 1, unchanged: 26 } }),
    ]
    const { screen } = await renderApp('/admin/audit-log')

    await expect.element(screen.getByRole('heading', { name: 'Audit log', level: 1 })).toBeVisible()
    expect(document.title).toBe('Audit log · Performance Reviews')
    await expect.element(screen.getByRole('table', { name: 'Events, newest first' })).toBeVisible()

    const changed = screen.getByRole('row').filter({ hasText: 'Changed the job title and manager of Bo Babić' })
    await expect.element(changed).toMatchTextContent('Ana Kovačfrom 192.0.2.7')
    await expect.element(changed.getByRole('link', { name: 'Bo Babić' })).toHaveAttribute('href', `/people/${bo.id}`)
    await expect.element(changed.getByRole('link', { name: 'Ana Kovač' })).toHaveAttribute('href', `/people/${ana.id}`)
    await expect.element(changed.getByRole('time')).toHaveAttribute('dateTime', '2026-12-02T09:00:00.000Z')

    expect(rows().slice(1)).toEqual([
      expect.stringContaining('Changed the role of Bo Babić from member to adminImport'),
      expect.stringContaining('Renamed the department Sale to Sales'),
      expect.stringContaining('Deleted the department Legal'),
      expect.stringMatching(/A command on the server.*Created a sign-in link for Bo Babić/),
      expect.stringContaining('Deactivated someone no longer here and moved 2 direct reports to another manager'),
      expect.stringMatching(/The app.*Deleted 1 event older than the retention period/),
      expect.stringContaining('Imported people: 3 added, 1 updated, 26 unchanged'),
    ])
    await expect.element(screen.getByText("That's every event kept.")).toBeVisible()
  })

  it('shows older events a page at a time, and says how many are shown', async () => {
    const api = adminApi()
    api.state.auditPageSize = 2
    api.state.auditEvents = [0, 1, 2, 3, 4].map((index) => auditEvent(index, { subjectId: bo.id, subjectName: `Person ${index}` }))
    const { screen } = await renderApp('/admin/audit-log')

    await expect.poll(() => rows().length).toBe(2)
    await screen.getByRole('button', { name: 'Show older events' }).click()
    await expect.poll(() => rows().length).toBe(4)
    await expect.element(screen.getByRole('status').filter({ hasText: 'Showing 4 events.' })).toBeInTheDocument()
    await expect.element(screen.getByRole('button', { name: 'Show older events' })).toHaveFocus()

    await screen.getByRole('button', { name: 'Show older events' }).click()
    await expect.poll(() => rows().length).toBe(5)
    expect(screen.getByRole('button', { name: 'Show older events' }).query()).toBeNull()
    expect(api.requestsTo('GET', `/api/audit-events?before=${api.state.auditEvents[3]!.id}`)).toHaveLength(1)
  })

  it('filters by action and person, from the address too, and clears the filters', async () => {
    const api = adminApi()
    api.state.auditEvents = [
      auditEvent(0, { action: 'person.created', subjectId: bo.id, subjectName: bo.name }),
      auditEvent(1, { action: 'department.created', subjectType: 'department', subjectId: crypto.randomUUID(), subjectName: 'Sales' }),
    ]
    const { screen, router } = await renderApp(`/admin/audit-log?person=${bo.id}`)

    await expect.element(screen.getByRole('combobox', { name: 'Person' })).toHaveValue('Bo Babić')
    await expect.poll(() => rows()).toEqual([expect.stringContaining('Added Bo Babić')])
    expect(api.requestsTo('GET', `/api/audit-events?person=${bo.id}`).length).toBeGreaterThan(0)

    await screen.getByRole('button', { name: 'Clear filters' }).click()
    await expect.poll(() => rows().length).toBe(2)
    expect(router.state.location.search).toEqual({})

    await userEvent.selectOptions(screen.getByRole('combobox', { name: 'Action' }), 'Department added')
    await expect.poll(() => rows()).toEqual([expect.stringContaining('Added the department Sales')])
    expect(router.state.location.search).toEqual({ action: 'department.created' })

    await userEvent.selectOptions(screen.getByRole('combobox', { name: 'Action' }), 'Person deactivated')
    await expect.element(screen.getByText('No events match these filters')).toBeVisible()
  })

  it('says when nothing has happened yet', async () => {
    adminApi()
    const { screen } = await renderApp('/admin/audit-log')

    await expect.element(screen.getByText('No events yet')).toBeVisible()
  })

  it('is for admins only', async () => {
    const api = fakeApi()
    api.state.me = { ...ana, role: 'member' }
    api.state.people = [{ ...anaPerson, role: 'member' }]
    const { screen } = await renderApp('/admin/audit-log')

    await expect.element(screen.getByRole('heading', { name: 'Only admins can see this page' })).toBeVisible()
    expect(api.requestsTo('GET', '/api/audit-events')).toEqual([])
    expect(screen.getByRole('link', { name: 'Audit log' }).query()).toBeNull()
  })

  it('opens from a person page with only their events', async () => {
    adminApi()
    const { screen, router } = await renderApp(`/people/${bo.id}`)

    await screen.getByRole('button', { name: `More actions for ${bo.name}` }).click()
    await screen.getByRole('menuitem', { name: 'See history' }).click()

    await expect.element(screen.getByRole('heading', { name: 'Audit log', level: 1 })).toBeVisible()
    expect(router.state.location.search).toEqual({ person: bo.id })
  })
})

describe('the status page', () => {
  it('says everything works when it does, with the details', async () => {
    const api = adminApi()
    const { screen } = await renderApp('/admin/status')

    await expect.element(screen.getByRole('heading', { name: 'Status', level: 1 })).toBeVisible()
    expect(document.title).toBe('Status · Performance Reviews')
    await expect.element(screen.getByRole('region', { name: 'Findings' })).toMatchTextContent('Working: Everything is working.')
    await expect.element(screen.getByText('smtp.example.com:587')).toBeVisible()
    await expect.element(screen.getByText('14, up to date')).toBeVisible()
    await expect.element(screen.getByText('365 days')).toBeVisible()
    await expect.element(screen.getByText('No background job has failed recently.')).toBeVisible()
    await expect.element(screen.getByRole('link', { name: 'Open the audit log' })).toHaveAttribute('href', '/admin/audit-log')

    await screen.getByRole('button', { name: 'Check again' }).click()
    await expect.poll(() => api.requestsTo('GET', '/api/admin/status').length).toBe(2)
  })

  it('lists what needs attention, worst first, and the failed jobs', async () => {
    const api = adminApi()
    api.state.status = {
      ...api.state.status,
      database: { serverVersion: '19.1', schemaVersion: 15, expectedSchemaVersion: 14 },
      email: { configured: false },
      people: { active: 3, deactivated: 0, admins: 1 },
      jobs: {
        available: 4,
        running: 0,
        retryable: 1,
        scheduled: 0,
        discarded: 2,
        oldestWaitingSeconds: 900,
        recentFailures: [
          { kind: 'send_security_notice', attempt: 5, maxAttempts: 5, at: '2026-12-02T08:30:00Z', error: 'dial tcp: connection refused', discarded: true },
          { kind: 'send_sign_in_code', attempt: 2, maxAttempts: 5, at: '2026-12-02T08:20:00Z', error: 'timeout', discarded: false },
        ],
      },
    }
    const { screen } = await renderApp('/admin/status')

    await expect.element(screen.getByRole('heading', { name: 'Findings' })).toBeVisible()
    const findings = [...document.querySelectorAll('section[aria-labelledby="findings-heading"] li')].map((item) => item.textContent)
    expect(findings).toEqual([
      'Problem: Background jobs have waited 15 minutes to run. Check that the server is running, and its logs.',
      'Problem: 2 background jobs failed every attempt, such as emails that couldn\'t be sent. The latest errors are below.',
      'Warning: The database was migrated by a newer release (schema 15; this release knows up to 14). Run the release that migrated it.',
      'Warning: 1 background job failed and will be tried again.',
      'Warning: Email is off: nobody can sign in with a code by email, and no notices are sent. Set SMTP_HOST and the other SMTP settings.',
      'Warning: Only one person is an admin. Make a second admin, so someone can manage people while they are away.',
    ])
    await expect.element(screen.getByRole('table', { name: 'The last background jobs that failed, newest first' })).toBeVisible()
    await expect.element(screen.getByRole('row').filter({ hasText: 'Security notice email' })).toMatchTextContent('Gave up5 of 5')
    await expect.element(screen.getByRole('row').filter({ hasText: 'Sign-in code email' })).toMatchTextContent('Will try again2 of 5')
    await expect.element(screen.getByText('15, newer than this release (14)')).toBeVisible()
    await expect.element(screen.getByText('900 s')).toBeVisible()
  })

  it('is reached from the sidebar', async () => {
    adminApi()
    const { screen } = await renderApp('/')

    await screen.getByRole('link', { name: 'Status' }).click()
    await expect.element(screen.getByRole('heading', { name: 'Status', level: 1 })).toBeVisible()
    await expect.element(screen.getByRole('link', { name: 'Status' })).toHaveAttribute('aria-current', 'page')
  })
})

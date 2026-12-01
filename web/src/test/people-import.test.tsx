import { afterEach, beforeEach, describe, expect, it } from 'vitest'
import { userEvent } from 'vitest/browser'
import type { PeopleImportPreviewOutput, PeopleImportRowOutput } from '@/api/gen/model'
import { ana, anaPerson, fakeApi } from '@/test/fake-api'
import { canMakePasskeys, renderApp, resetBrowser } from '@/test/render-app'

beforeEach(() => {
  canMakePasskeys(false)
})

afterEach(resetBrowser)

function adminApi() {
  const api = fakeApi()
  api.state.me = ana
  api.state.people = [{ ...anaPerson }]
  return api
}

function row(line: number, name: string, extra: Partial<PeopleImportRowOutput> = {}): PeopleImportRowOutput {
  const email = `${name.split(' ')[0]!.toLowerCase()}@example.com`
  return { line, email, name, action: 'create', changes: [], problems: [], warnings: [], ...extra }
}

function preview(rows: PeopleImportRowOutput[], extra: Partial<PeopleImportPreviewOutput> = {}): PeopleImportPreviewOutput {
  const count = (action: string) => rows.filter((r) => r.action === action).length
  return {
    delimiter: ';',
    problems: [],
    warnings: [],
    rows,
    newDepartments: [],
    summary: {
      create: count('create'),
      update: count('update'),
      unchanged: count('unchanged'),
      errors: count('error'),
      warnings: rows.reduce((n, r) => n + r.warnings.length, 0),
    },
    planHash: 'hash-1',
    ...extra,
  }
}

const csv = 'email;name;manager_email\ncy@example.com;Cy Babić;ana@example.com\n'

async function chooseFile(screen: Awaited<ReturnType<typeof renderApp>>['screen'], text = csv, name = 'people.csv') {
  await userEvent.upload(screen.getByLabelText('Choose a CSV file'), new File([text], name, { type: 'text/csv' }))
}

describe('importing people', () => {
  it('offers the template with the separator Excel uses here, and explains the rules', async () => {
    adminApi()
    const { screen } = await renderApp('/admin/import')

    await expect.element(screen.getByRole('heading', { name: 'Import people', level: 1 })).toBeVisible()
    expect(document.title).toBe('Import people · Performance Reviews')
    // The test browser's language is English (United States), where Excel separates with commas.
    await expect.element(screen.getByRole('link', { name: 'with commas' })).toHaveAttribute('href', '/api/people/import/template?delimiter=comma')
    await expect.element(screen.getByRole('link', { name: 'with semicolons (Excel in most of Europe)' })).toHaveAttribute('download')
    await expect.element(screen.getByText('People who aren\'t in the file stay as they are', { exact: false })).toBeVisible()
  })

  it('previews a file row by row, imports exactly that, and says what it did', async () => {
    const api = adminApi()
    api.state.importPreviews.push(
      preview([
        row(2, 'Cy Babić', { warnings: [{ code: 'new-department', field: 'department', value: 'Sales' }] }),
        row(3, 'Ana Kovač', { action: 'update', changes: [{ field: 'job_title', from: '', to: 'CEO' }] }),
        row(4, 'Di Novak', { action: 'unchanged' }),
      ]),
    )
    api.state.importAnswers.push({ created: 1, updated: 1, unchanged: 1 })
    const { screen } = await renderApp('/admin/import')

    await chooseFile(screen)

    await expect.element(screen.getByRole('heading', { name: '3 rows: 1 to add, 1 to update, 1 unchanged, 0 with problems.' })).toBeVisible()
    await expect.element(screen.getByText('people.csv, 1 KB')).toBeVisible()
    expect(api.requestsTo('POST', '/api/people/import/preview').map(({ body }) => body)).toEqual([{ csv }])
    const cy = screen.getByRole('row', { name: /^2 Cy Babić/ })
    await expect.element(cy).toMatchTextContent('Adds them')
    await expect.element(cy).toMatchTextContent('Creates the department Sales.')
    await expect.element(screen.getByRole('row', { name: /^3 Ana Kovač/ })).toMatchTextContent('Updates job titlejob title: — → CEO')

    await screen.getByRole('button', { name: 'Import 2 people' }).click()

    await expect.element(screen.getByRole('heading', { name: 'Imported' })).toHaveFocus()
    await expect.element(screen.getByText('1 added, 1 updated, 1 unchanged.')).toBeVisible()
    expect(api.requestsTo('POST', '/api/people/import').map(({ body }) => body)).toEqual([{ csv, planHash: 'hash-1' }])
    await expect.element(screen.getByRole('link', { name: 'See the people' })).toHaveAttribute('href', '/people')
  })

  it('keeps the import closed while rows have problems, and can show only those rows', async () => {
    const api = adminApi()
    api.state.importPreviews.push(
      preview([
        row(2, 'Cy Babić'),
        row(3, 'Di Novak', { action: 'error', problems: [{ code: 'manager-loop', field: 'manager_email', value: 'Di Novak → Ema Šarić → Di Novak' }] }),
        row(4, 'Ema Šarić', { action: 'error', problems: [{ code: 'email-duplicate', field: 'email', value: 'ema@example.com', lines: [6, 9] }] }),
      ]),
    )
    const { screen } = await renderApp('/admin/import')

    await chooseFile(screen)

    const apply = screen.getByRole('button', { name: 'Import 1 person' })
    await expect.element(apply).toBeDisabled()
    await expect.element(apply).toHaveAccessibleDescription('Fix the problems in the file, then choose it again.')
    await expect.element(screen.getByText('Managers form a loop: Di Novak → Ema Šarić → Di Novak. Change one of these managers.')).toBeVisible()
    await expect.element(screen.getByText('ema@example.com is also on line 6, 9. Each person can appear only once.')).toBeVisible()

    await screen.getByRole('checkbox', { name: 'Show only rows with problems or warnings' }).click()
    await expect.poll(() => document.querySelectorAll('tbody tr').length).toBe(2)
    expect(api.requestsTo('POST', '/api/people/import')).toEqual([])
  })

  it('says why a whole file cannot be read', async () => {
    const api = adminApi()
    api.state.importPreviews.push(preview([], { delimiter: '', problems: [{ code: 'not-utf8', count: 3 }] }))
    const { screen } = await renderApp('/admin/import')

    await chooseFile(screen)

    await expect.element(screen.getByRole('alert').filter({ hasText: "This file can't be imported" })).toMatchTextContent('line 3 is the first with one')
    expect(screen.getByRole('button', { name: /^Import \d/ }).query()).toBeNull()
    expect(api.requestsTo('POST', '/api/people/import')).toEqual([])
  })

  it('shows a fresh preview when people changed since the first', async () => {
    const api = adminApi()
    api.state.importPreviews.push(preview([row(2, 'Cy Babić')]), preview([row(2, 'Cy Babić', { action: 'unchanged' })], { planHash: 'hash-2' }))
    api.state.importAnswers.push('plan-changed')
    const { screen } = await renderApp('/admin/import')

    await chooseFile(screen)
    await screen.getByRole('button', { name: 'Import 1 person' }).click()

    await expect.element(screen.getByText('People changed since this preview.', { exact: false })).toBeVisible()
    await expect.element(screen.getByRole('heading', { name: '1 rows: 0 to add, 0 to update, 1 unchanged, 0 with problems.' })).toBeVisible()
    await expect.element(screen.getByRole('button', { name: 'Import 0 people' })).toHaveAccessibleDescription('Nothing to import: every row is already as the file says.')
  })

  it('refuses a file larger than the server takes before sending it', async () => {
    const api = adminApi()
    const { screen } = await renderApp('/admin/import')

    await chooseFile(screen, 'x'.repeat(1_000_001), 'huge.csv')

    await expect.element(screen.getByText('The file is larger than 1 MB.', { exact: false })).toBeVisible()
    expect(api.requestsTo('POST', '/api/people/import/preview')).toEqual([])
  })
})

describe('exporting people', () => {
  it('offers admins the export, with the separator Excel uses here', async () => {
    adminApi()
    const { screen } = await renderApp('/people')

    await expect.element(screen.getByRole('link', { name: 'Export' })).toHaveAttribute('href', '/api/people/export?delimiter=comma')
  })
})

import { afterEach, beforeEach, describe, expect, it } from 'vitest'
import { page, userEvent } from 'vitest/browser'
import { animationsDone } from '@/test/animations'
import { ana, anaPerson, fakeApi, personNamed } from '@/test/fake-api'
import { canMakePasskeys, renderApp, resetBrowser } from '@/test/render-app'

beforeEach(() => {
  canMakePasskeys(false)
})

afterEach(resetBrowser)

// Ana's organization: she leads Bo, an engineer, and Ema; Bo leads Cy, who leads Di. Fay left.
function organization(options: { signedIn?: 'ana' | 'bo' } = {}) {
  const api = fakeApi()
  const engineering = { id: crypto.randomUUID(), name: 'Engineering' }
  const bo = personNamed('Bo Horvat', { title: 'Engineer', departmentId: engineering.id, managerId: anaPerson.id })
  const ema = personNamed('Ema Šarić', { title: 'Designer', managerId: anaPerson.id })
  const cy = personNamed('Cy Babić', { managerId: bo.id })
  const di = personNamed('Di Novak', { managerId: cy.id })
  const fay = personNamed('Fay Ilić', { status: 'deactivated', deactivatedAt: '2026-11-02T09:00:00Z' })
  api.state.departments = [engineering]
  api.state.people = [{ ...anaPerson }, bo, ema, cy, di, fay]
  api.state.me = options.signedIn === 'bo' ? { ...ana, id: bo.id, name: bo.name, email: bo.email, role: 'member' } : ana
  return { api, engineering, bo, ema, cy, di, fay }
}

// The names in the table's rows, in order.
function namesInTable() {
  return [...document.querySelectorAll('tbody th a')].map((link) => link.textContent)
}

describe('the People list', () => {
  it('lists the active people by name, with their job title, department and manager', async () => {
    organization()
    const { screen } = await renderApp('/people')

    await expect.element(screen.getByRole('heading', { name: 'People', level: 1 })).toBeVisible()
    expect(document.title).toBe('People · Performance Reviews')
    await expect.element(screen.getByRole('status').filter({ hasText: 'people' })).toHaveTextContent('5 people')
    expect(namesInTable()).toEqual(['Ana Kovač', 'Bo Horvat', 'Cy Babić', 'Di Novak', 'Ema Šarić'])

    const bo = screen.getByRole('row', { name: /^Bo Horvat/ })
    await expect.element(bo).toMatchTextContent('Engineer')
    await expect.element(bo).toMatchTextContent('Engineering')
    await expect.element(bo.getByRole('link', { name: 'Ana Kovač' })).toHaveAttribute('href', `/people/${anaPerson.id}`)
    await expect.element(screen.getByRole('row', { name: /^Ana Kovač/ })).toMatchTextContent('Admin')
  })

  it('searches names, addresses and job titles without regard to case or diacritics, and keeps the search in the address', async () => {
    organization()
    const { screen, router } = await renderApp('/people')

    await userEvent.fill(screen.getByRole('searchbox', { name: 'Search' }), 'saric')

    await expect.poll(namesInTable).toEqual(['Ema Šarić'])
    await expect.poll(() => router.state.location.search).toEqual({ q: 'saric' })

    await userEvent.fill(screen.getByRole('searchbox', { name: 'Search' }), 'engineer')
    await expect.poll(namesInTable).toEqual(['Bo Horvat'])

    await screen.getByRole('button', { name: 'Clear filters' }).click()
    await expect.poll(namesInTable).toHaveLength(5)
  })

  it('sorts by a column, says so to screen readers, and keeps the sort in the address', async () => {
    organization()
    const { screen, router } = await renderApp('/people')

    const name = screen.getByRole('columnheader', { name: 'Name' })
    await expect.element(name).toHaveAttribute('aria-sort', 'ascending')

    await screen.getByRole('button', { name: 'Job title' }).click()
    const title = screen.getByRole('columnheader', { name: 'Job title' })
    await expect.element(title).toHaveAttribute('aria-sort', 'ascending')
    await expect.element(name).not.toHaveAttribute('aria-sort')
    // People without a title come last.
    expect(namesInTable().slice(0, 2)).toEqual(['Ema Šarić', 'Bo Horvat'])
    expect(router.state.location.search).toEqual({ sort: 'title' })

    await screen.getByRole('button', { name: 'Job title' }).click()
    await expect.element(title).toHaveAttribute('aria-sort', 'descending')
    expect(router.state.location.search).toEqual({ sort: '-title' })
    expect(document.querySelector('caption')?.textContent).toBe('People, sorted by Job title, descending. The buttons in the column headers sort the table.')
  })

  it('filters by department, and shows admins the people who left', async () => {
    const { engineering } = organization()
    const { screen, router } = await renderApp('/people')

    await screen.getByRole('combobox', { name: 'Department' }).selectOptions('Engineering')
    await expect.poll(namesInTable).toEqual(['Bo Horvat'])
    expect(router.state.location.search).toEqual({ department: engineering.id })

    await screen.getByRole('combobox', { name: 'Department' }).selectOptions('No department')
    await expect.poll(namesInTable).toEqual(['Ana Kovač', 'Cy Babić', 'Di Novak', 'Ema Šarić'])

    await screen.getByRole('combobox', { name: 'Department' }).selectOptions('All departments')
    await screen.getByRole('combobox', { name: 'Status' }).selectOptions('Deactivated')
    await expect.poll(namesInTable).toEqual(['Fay Ilić'])
    await expect.element(screen.getByRole('row', { name: /^Fay Ilić/ })).toMatchTextContent('Deactivated')
  })

  it('shows the last page for a page past the end, as after the list got shorter', async () => {
    organization()
    const { screen } = await renderApp('/people?page=9')

    await expect.element(screen.getByRole('status').filter({ hasText: 'people' })).toHaveTextContent('5 people')
    expect(namesInTable()).toHaveLength(5)
  })

  it('pages through more than 50 people', async () => {
    const { api } = organization()
    api.state.people.push(...Array.from({ length: 50 }, (_, i) => personNamed(`Zed ${String(i).padStart(2, '0')}`)))
    const { screen, router } = await renderApp('/people')

    await expect.element(screen.getByText('1–50 of 55')).toBeVisible()
    await screen.getByRole('button', { name: 'Next page' }).click()
    await expect.element(screen.getByText('51–55 of 55')).toBeVisible()
    expect(router.state.location.search).toEqual({ page: 2 })
    expect(namesInTable()).toEqual(['Zed 45', 'Zed 46', 'Zed 47', 'Zed 48', 'Zed 49'])
    await expect.element(screen.getByRole('button', { name: 'Next page' })).toBeDisabled()
  })
})

describe('adding a person', () => {
  it('adds a person with a job title, department and manager picked by name', async () => {
    const { api, engineering } = organization()
    const { screen } = await renderApp('/people')

    await screen.getByRole('button', { name: 'Add person' }).click()
    const dialog = screen.getByRole('dialog', { name: 'Add a person' })
    await userEvent.fill(dialog.getByRole('textbox', { name: 'Name' }), ' Gus Perić ')
    await userEvent.fill(dialog.getByRole('textbox', { name: 'Work email' }), 'gus@bücher.de')
    await userEvent.fill(dialog.getByRole('textbox', { name: 'Job title' }), 'Engineer')
    await dialog.getByRole('combobox', { name: 'Department' }).selectOptions('Engineering')
    await userEvent.fill(dialog.getByRole('combobox', { name: 'Manager' }), 'horvat')
    await screen.getByRole('option', { name: /Bo Horvat/ }).click()
    await dialog.getByRole('button', { name: 'Add person' }).click()

    await expect.element(dialog).not.toBeInTheDocument()
    expect(api.requestsTo('POST', '/api/people').map(({ body }) => body)).toEqual([
      { name: 'Gus Perić', email: 'gus@bücher.de', title: 'Engineer', departmentId: engineering.id, managerId: api.state.people[1]!.id, role: 'member' },
    ])
    await expect.poll(namesInTable).toContain('Gus Perić')
  })

  it('fits a phone screen, scrolling rather than cutting off its title', async () => {
    organization()
    await page.viewport(390, 640)
    const { screen } = await renderApp('/people')

    await screen.getByRole('button', { name: 'Add person' }).click()
    const dialog = screen.getByRole('dialog', { name: 'Add a person' })
    await expect.element(dialog).toBeVisible()
    await animationsDone()

    const { top, bottom } = dialog.element().getBoundingClientRect()
    expect(top).toBeGreaterThanOrEqual(0)
    expect(bottom).toBeLessThanOrEqual(640)
    expect(dialog.element().scrollHeight).toBeGreaterThan(dialog.element().clientHeight)
  })

  it('puts a taken address on the email field', async () => {
    organization()
    const { screen } = await renderApp('/people')

    await screen.getByRole('button', { name: 'Add person' }).click()
    const dialog = screen.getByRole('dialog', { name: 'Add a person' })
    await userEvent.fill(dialog.getByRole('textbox', { name: 'Name' }), 'Bo again')
    await userEvent.fill(dialog.getByRole('textbox', { name: 'Work email' }), 'BO@example.com')
    await dialog.getByRole('button', { name: 'Add person' }).click()

    const email = dialog.getByRole('textbox', { name: 'Work email' })
    await expect.element(email).toHaveAccessibleDescription('Someone else has this email address.')
    await expect.element(email).toHaveFocus()
  })
})

describe('a person page', () => {
  it('shows their details, manager, reporting line and direct reports', async () => {
    const { cy } = organization()
    const { screen } = await renderApp(`/people/${cy.id}`)

    await expect.element(screen.getByRole('heading', { name: 'Cy Babić', level: 1 })).toBeVisible()
    expect(document.title).toBe('Cy Babić · Performance Reviews')
    const details = screen.getByRole('region', { name: 'Details' })
    await expect.element(details).toMatchTextContent('cy@example.com')
    await expect.element(details).toMatchTextContent('Ana Kovač›Bo Horvat')
    await expect.element(details.getByRole('link', { name: 'Bo Horvat' }).first()).toHaveAttribute('href', expect.stringContaining('/people/'))
    await expect.element(screen.getByRole('list', { name: 'Direct reports' }).getByRole('link', { name: 'Di Novak' })).toBeVisible()
  })

  it('edits a person, and never offers someone below them as their manager', async () => {
    const { api, bo, cy } = organization()
    const { screen } = await renderApp(`/people/${bo.id}`)

    await screen.getByRole('button', { name: 'Edit' }).click()
    const dialog = screen.getByRole('dialog', { name: 'Edit Bo Horvat' })
    await expect.element(dialog.getByText('Changing the address emails a notice to the old one.')).toBeVisible()

    await userEvent.fill(dialog.getByRole('combobox', { name: 'Manager' }), 'Babić')
    await expect.element(screen.getByText('No one found.')).toBeVisible()
    await userEvent.fill(dialog.getByRole('combobox', { name: 'Manager' }), '')
    await userEvent.keyboard('{Escape}')

    await userEvent.fill(dialog.getByRole('textbox', { name: 'Job title' }), 'Staff engineer')
    await dialog.getByRole('button', { name: 'Save changes' }).click()

    await expect.element(dialog).not.toBeInTheDocument()
    await expect.element(screen.getByText('Staff engineer · Engineering')).toBeVisible()
    await expect.element(screen.getByRole('status').filter({ hasText: 'Saved' })).toHaveTextContent('Saved the changes to Bo Horvat.')
    expect(api.state.people.find(({ id }) => id === cy.id)?.managerId).toBe(bo.id)
  })

  it('deactivates a manager, whose reports move to the manager chosen for them', async () => {
    const { api, bo, cy } = organization()
    const { screen } = await renderApp(`/people/${bo.id}`)

    await screen.getByRole('button', { name: 'More actions for Bo Horvat' }).click()
    await screen.getByRole('menuitem', { name: 'Deactivate' }).click()
    const dialog = screen.getByRole('alertdialog', { name: 'Deactivate Bo Horvat?' })
    // Their manager is chosen to begin with.
    await expect.element(dialog.getByRole('combobox', { name: 'Their direct report moves to' })).toHaveValue('Ana Kovač')
    await dialog.getByRole('button', { name: 'Deactivate' }).click()

    await expect.element(dialog).not.toBeInTheDocument()
    await expect.element(screen.getByRole('heading', { name: 'Bo Horvat', level: 1 })).toBeVisible()
    await expect.element(screen.getByText('Deactivated', { exact: true }).first()).toBeVisible()
    expect(api.requestsTo('POST', `/api/people/${bo.id}/deactivate`).map(({ body }) => body)).toEqual([{ reportsMoveTo: anaPerson.id }])
    expect(api.state.people.find(({ id }) => id === cy.id)?.managerId).toBe(anaPerson.id)

    await screen.getByRole('button', { name: 'More actions for Bo Horvat' }).click()
    await screen.getByRole('menuitem', { name: 'Reactivate' }).click()
    await screen.getByRole('alertdialog', { name: 'Reactivate Bo Horvat?' }).getByRole('button', { name: 'Reactivate' }).click()
    await expect.element(screen.getByRole('status').filter({ hasText: 'Reactivated' })).toHaveTextContent('Reactivated Bo Horvat.')
  })

  it('asks for a new manager when the reports would otherwise be left without one', async () => {
    const { api, bo } = organization()
    const { screen } = await renderApp(`/people/${bo.id}`)

    await screen.getByRole('button', { name: 'More actions for Bo Horvat' }).click()
    await screen.getByRole('menuitem', { name: 'Deactivate' }).click()
    const dialog = screen.getByRole('alertdialog', { name: 'Deactivate Bo Horvat?' })
    await dialog.getByRole('button', { name: 'Clear' }).click()
    await dialog.getByRole('button', { name: 'Deactivate' }).click()

    await expect.element(dialog.getByRole('combobox', { name: 'Their direct report moves to' })).toHaveAccessibleDescription('Choose who their reports move to.')
    expect(api.requestsTo('POST', `/api/people/${bo.id}/deactivate`)).toEqual([])
  })

  it('does not let admins deactivate themselves', async () => {
    organization()
    const { screen } = await renderApp(`/people/${anaPerson.id}`)

    await screen.getByRole('button', { name: 'More actions for Ana Kovač' }).click()
    await expect.element(screen.getByRole('menuitem', { name: 'Deactivate' })).toHaveAttribute('aria-disabled', 'true')
  })

  it('says when the person is not there', async () => {
    organization()
    const { screen } = await renderApp(`/people/${crypto.randomUUID()}`)

    await expect.element(screen.getByText("There is no such person, or you can't see them.")).toBeVisible()
    await expect.element(screen.getByRole('link', { name: 'Back to People' })).toBeVisible()
  })
})

describe('members', () => {
  it('see the active people without admin actions, and no admin pages', async () => {
    const { fay } = organization({ signedIn: 'bo' })
    const { screen } = await renderApp('/people')

    await expect.element(screen.getByRole('heading', { name: 'People', level: 1 })).toBeVisible()
    expect(screen.getByRole('button', { name: 'Add person' }).query()).toBeNull()
    expect(screen.getByRole('combobox', { name: 'Status' }).query()).toBeNull()
    expect(namesInTable()).not.toContain(fay.name)
    expect(screen.getByRole('navigation', { name: 'Admin' }).query()).toBeNull()

    const { screen: person } = await renderApp(`/people/${anaPerson.id}`)
    await expect.element(person.getByRole('heading', { name: 'Ana Kovač', level: 1 }).last()).toBeVisible()
    expect(person.getByRole('button', { name: 'Edit' }).query()).toBeNull()

    const { screen: departments } = await renderApp('/admin/departments')
    await expect.element(departments.getByRole('heading', { name: 'Only admins can see this page' })).toBeVisible()
  })
})

describe('the Departments page', () => {
  it('adds, renames and deletes departments, and refuses a name that is taken', async () => {
    const { api } = organization()
    const { screen } = await renderApp('/admin/departments')

    await expect.element(screen.getByRole('heading', { name: 'Departments', level: 1 })).toBeVisible()
    const list = screen.getByRole('list', { name: 'Departments' })
    await expect.element(list.getByRole('link', { name: '1 person' })).toHaveAttribute('href', expect.stringContaining('/people?department='))

    const name = screen.getByRole('textbox', { name: 'Department name' })
    await userEvent.fill(name, 'engineering')
    await screen.getByRole('button', { name: 'Add department' }).click()
    await expect.element(name).toHaveAccessibleDescription('A department with this name exists.')

    await userEvent.fill(name, 'Design')
    await screen.getByRole('button', { name: 'Add department' }).click()
    await expect.element(list.getByText('Design', { exact: true })).toBeVisible()
    await expect.element(name).toHaveValue('')

    await screen.getByRole('button', { name: 'Actions for Design' }).click()
    await screen.getByRole('menuitem', { name: 'Rename' }).click()
    const rename = screen.getByRole('dialog', { name: 'Rename department' })
    await userEvent.fill(rename.getByRole('textbox', { name: 'Department name' }), 'Product design')
    await rename.getByRole('button', { name: 'Save' }).click()
    await expect.element(list.getByText('Product design', { exact: true })).toBeVisible()

    await screen.getByRole('button', { name: 'Actions for Engineering' }).click()
    await screen.getByRole('menuitem', { name: 'Delete' }).click()
    const remove = screen.getByRole('alertdialog', { name: 'Delete Engineering?' })
    await expect.element(remove).toMatchTextContent('Its 1 person will have no department.')
    await remove.getByRole('button', { name: 'Delete department' }).click()

    await expect.element(remove).not.toBeInTheDocument()
    await expect.element(name).toHaveFocus()
    expect(api.state.departments.map(({ name }) => name)).toEqual(['Product design'])
    await expect.element(screen.getByRole('status').filter({ hasText: 'Deleted' })).toHaveTextContent('Deleted Engineering.')
  })
})


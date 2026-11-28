import { afterEach, expect, it } from 'vitest'
import { userEvent } from 'vitest/browser'
import { render } from 'vitest-browser-react'
import { SidebarProvider, useSidebar } from './sidebar'

function State() {
  const { state } = useSidebar()
  return <p>Sidebar {state}</p>
}

afterEach(() => {
  localStorage.clear()
})

// Tests the two changes made to shadcn's sidebar.
it('toggles with Ctrl+B except while typing, and keeps the state in localStorage, not a cookie', async () => {
  const screen = await render(
    <SidebarProvider>
      <input aria-label="Name" />
      <State />
    </SidebarProvider>,
  )
  await expect.element(screen.getByText('Sidebar expanded')).toBeVisible()

  await userEvent.keyboard('{Control>}b{/Control}')
  await expect.element(screen.getByText('Sidebar collapsed')).toBeVisible()
  expect(localStorage.getItem('sidebar-open')).toBe('false')
  expect(document.cookie).toBe('')

  await screen.getByLabelText('Name').click()
  await userEvent.keyboard('{Control>}b{/Control}')
  await expect.element(screen.getByText('Sidebar collapsed')).toBeVisible()
})

import { expect, test } from './fixtures.ts'

// Shows that the fixture notices CSP violations under the server's real header, so a passing suite means the
// app's own pages caused none.
test('inline styles and scripts are blocked and reported', async ({ page, browserProblems }) => {
  await page.goto('/sign-in')

  await page.evaluate(() => {
    const style = document.createElement('style')
    style.textContent = 'body { color: red }'
    document.head.append(style)

    const script = document.createElement('script')
    script.textContent = 'document.body.dataset.injected = "yes"'
    document.head.append(script)
  })

  await expect.poll(() => browserProblems.filter((problem) => problem.startsWith('CSP violation')).length).toBe(2)
  await expect(page.locator('body')).not.toHaveAttribute('data-injected')
  // The violations were caused on purpose; clear them so the fixture's own check passes.
  browserProblems.length = 0
})

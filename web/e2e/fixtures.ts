import { execFileSync } from 'node:child_process'
import { test as base, expect, type Page } from '@playwright/test'

// Every test fails if the page logs an error or a warning, throws, or breaks the Content-Security-Policy.
// Chromium does not log CSP violations of inline styles and scripts to the console, so the page reports them.
export const test = base.extend<{ browserProblems: string[] }>({
  browserProblems: [
    async ({ page }, use) => {
      const problems: string[] = []

      page.on('console', (message) => {
        if (message.type() !== 'error' && message.type() !== 'warning') {
          return
        }
        // Chromium logs every failed response; a signed-out visitor's GET /api/me answers 401 on purpose.
        if (message.text().includes('status of 401') && new URL(message.location().url).pathname === '/api/me') {
          return
        }
        problems.push(`console.${message.type()}: ${message.text()} (${message.location().url})`)
      })
      page.on('pageerror', (error) => problems.push(`uncaught: ${error.message}`))

      await page.exposeFunction('reportCspViolation', (text: string) => problems.push(text))
      await page.addInitScript(() => {
        document.addEventListener('securitypolicyviolation', (event) => {
          const report = (window as unknown as { reportCspViolation: (text: string) => Promise<void> }).reportCspViolation
          void report(`CSP violation: ${event.effectiveDirective} blocked ${event.blockedURI || 'inline'} (${event.sourceFile}:${event.lineNumber})`)
        })
      })

      await use(problems)

      expect(problems, 'console errors and warnings, uncaught exceptions and CSP violations').toEqual([])
    },
    { auto: true },
  ],
})

export { expect }

// Runs an admin command in the compose stack, as people do, and returns the link it prints. It uses the
// environment's COMPOSE_PROJECT_NAME, so it reaches the stack the tests run against.
export function adminLink(...args: string[]): string {
  const output = execFileSync('docker', ['compose', 'run', '--rm', '--no-deps', '--no-TTY', 'migrate', 'admin', ...args], {
    cwd: new URL('../..', import.meta.url),
    encoding: 'utf8',
    stdio: ['ignore', 'pipe', 'inherit'],
  })

  const link = output.trim()
  if (!/^https?:\/\/\S+#token=[\w-]+$/.test(link)) {
    throw new Error(`admin ${args.join(' ')} printed ${JSON.stringify(output)}, not a link`)
  }

  return link
}

// Gives the page Chromium's virtual WebAuthn authenticator: a platform authenticator with user verification that
// keeps discoverable passkeys and answers at once. With it, Chromium says it can make a passkey on every
// platform; without it, headless Chromium says so on macOS but not on Linux, so the app's passkey step would
// come and go with the machine the tests run on.
export async function addVirtualAuthenticator(page: Page) {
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

  return {
    credentials: async () => (await cdp.send('WebAuthn.getCredentials', { authenticatorId })).credentials,
  }
}

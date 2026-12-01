import type { TFunction } from 'i18next'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { getMe } from '@/api/gen/me/me.ts'
import { errorMessage, statusOf } from './errors'

// Returns the key, so the test checks which message was chosen.
const t = ((key: string) => key) as unknown as TFunction

const apiError = (status?: number, info?: unknown) => Object.assign(new Error('request failed'), { status, info })

describe('errorMessage', () => {
  it.each([
    { name: 'a network failure', error: new TypeError('Failed to fetch'), want: 'errors.unreachable' },
    { name: 'a network failure in Safari', error: new TypeError('Load failed'), want: 'errors.unreachable' },
    { name: 'a bug, which is no network failure', error: new TypeError("Cannot read properties of undefined (reading 'id')"), want: 'errors.unknown' },
    { name: 'an unreadable answer', error: new SyntaxError('Unexpected token <'), want: 'errors.unknown' },
    { name: 'an answer that breaks the contract', error: new Error('Invalid input'), want: 'errors.unknown' },
  ])('chooses $want for $name', ({ error, want }) => {
    expect(errorMessage(t, error)).toBe(want)
  })

  it.each([
    { status: 400, want: 'errors.badRequest' },
    { status: 401, want: 'errors.unauthorized' },
    { status: 403, want: 'errors.forbidden' },
    { status: 409, want: 'errors.unknown' },
    { status: 429, want: 'errors.tooMany' },
    { status: 500, want: 'errors.server' },
    { status: 502, want: 'errors.server' },
  ])('chooses $want for status $status', ({ status, want }) => {
    expect(errorMessage(t, apiError(status))).toBe(want)
  })

  it('never shows the server-written detail', () => {
    const error = apiError(400, { type: 'about:blank', title: 'Bad Request', status: 400, detail: 'Internal detail' })
    expect(errorMessage(t, error)).toBe('errors.badRequest')
  })

  it('logs the problem details once per error, however often a page asks for its message', () => {
    const debug = vi.spyOn(console, 'debug').mockImplementation(() => {})
    const first = apiError(400, { type: 'about:blank', title: 'Bad Request', status: 400 })
    const second = apiError(400, { type: 'about:blank', title: 'Bad Request', status: 400 })

    errorMessage(t, first)
    errorMessage(t, first)
    errorMessage(t, second)

    expect(debug).toHaveBeenCalledTimes(2)
    debug.mockRestore()
  })
})

describe('statusOf', () => {
  it('reads the status of an API error and nothing else', () => {
    expect(statusOf(apiError(404))).toBe(404)
    expect(statusOf(new TypeError('Failed to fetch'))).toBeUndefined()
    expect(statusOf(null)).toBeUndefined()
  })
})

describe('an error page from a proxy', () => {
  afterEach(() => {
    vi.unstubAllGlobals()
  })

  it('keeps its status, so it reads as a server error and not as an unreachable server', async () => {
    vi.stubGlobal(
      'fetch',
      vi.fn<typeof fetch>(async () => new Response('<html><body>502 Bad Gateway</body></html>', { status: 502, headers: { 'Content-Type': 'text/html' } })),
    )

    const error = await getMe().catch((thrown: unknown) => thrown)

    expect(statusOf(error)).toBe(502)
    expect(errorMessage(t, error)).toBe('errors.server')
  })
})

describe('statusOf', () => {
  it('reads the status of an error that wraps the API error as its cause', () => {
    const wrapped = new Error('adding a passkey failed', { cause: apiError(401) })
    expect(statusOf(wrapped)).toBe(401)
    expect(statusOf(new Error('no cause'))).toBeUndefined()
  })
})

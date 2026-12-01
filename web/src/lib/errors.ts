import type { TFunction } from 'i18next'
import { Problem } from '@/api/gen/model'

// The generated client throws an Error with the HTTP status and the parsed body.
type ApiError = Error & { info?: unknown; status?: number }

// The HTTP status an error carries, also when it wraps the API's error as its cause, as a failed passkey
// request does, so a 401 there still reaches the session-ended handler.
export function statusOf(error: unknown): number | undefined {
  const status = (error as ApiError | null)?.status
  if (status !== undefined) {
    return status
  }

  return error instanceof Error && error.cause !== undefined ? statusOf(error.cause) : undefined
}

// The messages browsers give the TypeError that fetch rejects with when the request got no answer; the
// is-network-error package (https://github.com/sindresorhus/is-network-error) keeps the same list. Any other
// TypeError is a bug or an answer the client could not read, and must not read as "unreachable" or be retried.
const networkErrorMessages = new Set([
  'Failed to fetch', // Chrome and Edge
  'network error', // Chrome
  'NetworkError when attempting to fetch resource.', // Firefox
  'Load failed', // Safari 17 and later
  'The Internet connection appears to be offline.', // older Safari
])

export const isNetworkError = (error: unknown) =>
  error instanceof TypeError && statusOf(error) === undefined && networkErrorMessages.has(error.message)

// The errors whose problem details went to the debug log already: a page asks for an error's message each
// time it renders.
const logged = new WeakSet<object>()

// A message for the person, chosen by HTTP status. Problem details from the server are for developers, so
// they go to the browser's debug log, once per error, and are never shown: RFC 9457 says clients should not
// parse "detail".
export function errorMessage(t: TFunction, error: unknown): string {
  const problem = Problem.safeParse((error as ApiError | null)?.info)
  if (problem.success && typeof error === 'object' && error !== null && !logged.has(error)) {
    logged.add(error)
    console.debug('API problem', problem.data)
  }

  if (isNetworkError(error)) return t('errors.unreachable')
  const status = statusOf(error)
  if (status === undefined) return t('errors.unknown')
  if (status >= 500) return t('errors.server')
  switch (status) {
    case 400:
      return t('errors.badRequest')
    case 401:
      return t('errors.unauthorized')
    case 403:
      return t('errors.forbidden')
    case 429:
      return t('errors.tooMany')
    default:
      return t('errors.unknown')
  }
}

// Whether the server refused a change to how the person signs in until they sign in again (the problem's code
// sign-in-again), also when the error wraps the API's error as its cause, as a failed passkey request does.
export function needsSignInAgain(error: unknown): boolean {
  const problem = Problem.safeParse((error as ApiError | null)?.info)
  if (problem.success) {
    return problem.data.code === 'sign-in-again'
  }

  return error instanceof Error && error.cause !== undefined ? needsSignInAgain(error.cause) : false
}

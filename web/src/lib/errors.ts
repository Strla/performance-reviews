import type { TFunction } from 'i18next'
import { Problem } from '@/api/gen/model'

// The generated client throws an Error with the HTTP status and the parsed body.
type ApiError = Error & { info?: unknown; status?: number }

export const statusOf = (error: unknown) => (error as ApiError | null)?.status

// fetch rejects with a TypeError when the request never got an answer. Other errors without a status come
// from the answer itself, such as a body that is not the JSON the contract describes.
export const isNetworkError = (error: unknown) => error instanceof TypeError && statusOf(error) === undefined

// A message for the person, chosen by HTTP status. Problem details from the server are for developers, so
// they go to the browser's debug log and are never shown: RFC 9457 says clients should not parse "detail".
export function errorMessage(t: TFunction, error: unknown): string {
  const problem = Problem.safeParse((error as ApiError | null)?.info)
  if (problem.success) console.debug('API problem', problem.data)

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
    default:
      return t('errors.unknown')
  }
}

import type { TFunction } from 'i18next'
import { z } from 'zod'
import { errorMessage, statusOf } from '@/lib/errors'

// Why a sign-in with the identity provider signed no one in: the server sends the browser back to the sign-in
// page with one of these in its sso parameter.
export const SingleSignOnReason = z.enum([
  'cancelled',
  'expired',
  'failed',
  'unavailable',
  'outside',
  'unverified',
  'no-account',
  'deactivated',
])
export type SingleSignOnReason = z.infer<typeof SingleSignOnReason>

// What to tell the person the server sent back with reason, about the provider called name.
export function singleSignOnReasonMessage(t: TFunction, reason: SingleSignOnReason, name: string): string {
  switch (reason) {
    case 'cancelled':
      return t('signIn.sso.reasons.cancelled', { name })
    case 'expired':
      return t('signIn.sso.reasons.expired')
    case 'unavailable':
      return t('signIn.sso.reasons.unavailable', { name })
    case 'outside':
      return t('signIn.sso.reasons.outside', { name })
    case 'unverified':
      return t('signIn.sso.reasons.unverified', { name })
    case 'no-account':
      return t('signIn.sso.reasons.noAccount', { name })
    case 'deactivated':
      return t('signIn.sso.reasons.deactivated')
    case 'failed':
      return t('signIn.sso.reasons.failed', { name })
  }
}

// What to tell the person when the server could not start a sign-in with the provider called name.
export function singleSignOnStartMessage(t: TFunction, error: unknown, name: string): string {
  switch (statusOf(error)) {
    case 503:
      return t('signIn.sso.startUnavailable', { name })
    case 429:
      return t('signIn.sso.startTooMany')
    default:
      return errorMessage(t, error)
  }
}

// Leaves the app for the identity provider's page, which the server named. Only a web address is followed: a
// javascript: or data: URL would run in this page. An object, so that tests can stand in for the browser,
// which cannot follow a page to another site.
export const page = {
  leave(url: string) {
    const target = new URL(url, window.location.href)
    if (target.protocol !== 'https:' && target.protocol !== 'http:') {
      throw new Error(`The identity provider's address is not a web address: ${target.protocol}`)
    }
    window.location.assign(target)
  },
}

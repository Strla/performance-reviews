import type { HistoryState } from '@tanstack/react-router'
import type { TFunction } from 'i18next'
import { z } from 'zod'
import { emailCodeRequestEmailMax } from '@/api/gen/model'
import i18n from '@/i18n'
import { errorMessage, statusOf } from '@/lib/errors'

// How many digits a sign-in code has, and how long to wait before offering to send a new one: the server
// sends an address one code a minute, in minutes by the clock, so a minute later is always allowed.
export const codeLength = 6
export const resendDelayMs = 60_000

// The digits of a code as typed or pasted, without the spaces and dashes that come along with a copy, or null
// when anything else is in it or the count is wrong.
export function normalizeCode(typed: string): string | null {
  const digits = typed.replace(/[\s\-‐-―]/g, '')
  return /^\d+$/.test(digits) && digits.length === codeLength ? digits : null
}

// The address a code went to travels from the sign-in page to the code step in the history entry's state, so
// it survives a reload but never shows in the address bar, the server's logs or the browser's history list.
export function emailFromState(state: unknown): string | undefined {
  const email = (state as { email?: unknown } | null | undefined)?.email
  return typeof email === 'string' && email !== '' ? email : undefined
}

// The history state that carries email; the router's own state type has no field for it.
export function stateWithEmail(email: string): HistoryState {
  return { email } as HistoryState
}

// What to tell the person when asking for a code or signing in with one failed.
export function emailCodeErrorMessage(t: TFunction, error: unknown, step: 'request' | 'resend' | 'signIn'): string {
  switch (statusOf(error)) {
    case 400:
      return step === 'signIn' ? t('signIn.code.format') : t('signIn.email.invalid')
    case 403:
      return t('signIn.code.wrong')
    case 410:
      return t('signIn.code.gone')
    case 429:
      if (step === 'signIn') return t('signIn.code.tooMany')
      return step === 'resend' ? t('signIn.code.resendTooMany') : t('signIn.email.tooMany')
    case 503:
      return t('signIn.email.off')
    default:
      return errorMessage(t, error)
  }
}

// The sign-in page's email field, with the contract's rules after trimming spaces as the server does. Like
// setup, it accepts addresses such as željko@example.hr or ana@localhost.
export const EmailCodeForm = z.object({
  email: z.string().trim().pipe(z.email({ pattern: z.regexes.unicodeEmail }).max(emailCodeRequestEmailMax)),
})

// The code step's field: six digits, give or take the spaces and dashes a copy brings along.
export const CodeForm = z.object({
  code: z.string().refine((value) => normalizeCode(value) !== null, { error: () => i18n.t('signIn.code.format') }),
})

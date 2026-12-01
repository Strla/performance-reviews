import type { TFunction } from 'i18next'
import { describe, expect, it } from 'vitest'
import i18n from '@/i18n'
import { actionText, excelDelimiter, issueMessage } from './people-import'

const t = i18n.t.bind(i18n) as TFunction

describe('the separator Excel uses', () => {
  it.each([
    ['hr-HR', 'semicolon'],
    ['de-DE', 'semicolon'],
    ['en-US', 'comma'],
    ['en-GB', 'comma'],
  ])('in %s is a %s', (locale, want) => {
    expect(excelDelimiter(locale)).toBe(want)
  })
})

describe('import messages', () => {
  it('fills in the issue', () => {
    expect(issueMessage(t, { code: 'too-long', field: 'job_title', count: 200 })).toBe('The job title can have at most 200 characters.')
    expect(issueMessage(t, { code: 'email-duplicate', value: 'x@example.com', lines: [4, 7] })).toBe('x@example.com is also on line 4, 7. Each person can appear only once.')
  })

  it('names what an update changes', () => {
    const row = { line: 2, email: 'x@example.com', name: 'X', action: 'update' as const, problems: [], warnings: [] }
    expect(actionText(t, { ...row, changes: [{ field: 'job_title', from: 'A', to: 'B' }, { field: 'manager_email', from: '', to: 'Ana' }] })).toBe('Updates job title, manager')
    expect(actionText(t, { ...row, action: 'create', changes: [] })).toBe('Adds them')
  })
})

import { describe, expect, it } from 'vitest'
import { safeRedirect } from './redirect'

const origin = 'https://reviews.example.com'

describe('safeRedirect', () => {
  it.each([
    { value: '/', want: '/' },
    { value: '/reviews/42?tab=2#notes', want: '/reviews/42?tab=2#notes' },
    { value: '/a/../reviews', want: '/reviews' },
  ])('keeps the path $value', ({ value, want }) => {
    expect(safeRedirect(value, origin)).toBe(want)
  })

  it.each([
    'https://evil.example/',
    '//evil.example/',
    '/\\evil.example/',
    '/.//evil.example',
    '/%2e//evil.example/x',
    '/x/..//evil.example',
    'javascript:alert(1)',
    'reviews/42',
    '',
    '/sign-in',
    '/sign-in?redirect=/',
    '/sign-in/code',
    '/create-passkey',
    '/setup',
    undefined,
    42,
  ])('drops %s', (value) => {
    expect(safeRedirect(value, origin)).toBeUndefined()
  })
})

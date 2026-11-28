import { describe, expect, it } from 'vitest'
import { tokenFromHash } from './link-token'

describe('tokenFromHash', () => {
  it.each([
    { hash: '#token=abc_-123', want: 'abc_-123' },
    { hash: 'token=abc', want: 'abc' },
    { hash: '#other=1&token=abc', want: 'abc' },
    { hash: '#token=', want: null },
    { hash: '#tokens=abc', want: null },
    { hash: '', want: null },
  ])('reads $hash as $want', ({ hash, want }) => {
    expect(tokenFromHash(hash)).toBe(want)
  })
})

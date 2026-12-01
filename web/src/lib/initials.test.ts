import { expect, it } from 'vitest'
import { firstLetter, initials } from './initials'

it.each([
  { name: 'Ana Kovač', want: 'AK' },
  { name: 'ana', want: 'A' },
  { name: '  Ana   Maria  Kovač ', want: 'AM' },
  { name: 'Željko Šimić', want: 'ŽŠ' },
  { name: '', want: '' },
  { name: 'E\u0301mile Zola', want: 'E\u0301Z' },
  { name: '🦊 Fox', want: '🦊F' },
])('initials of "$name" are "$want"', ({ name, want }) => {
  expect(initials(name)).toBe(want)
})

it('takes a whole letter, not half of one', () => {
  expect(firstLetter('  e\u0301tude ')).toBe('E\u0301')
  expect(firstLetter('👩‍💻 Team')).toBe('👩‍💻')
})

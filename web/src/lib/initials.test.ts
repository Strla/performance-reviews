import { expect, it } from 'vitest'
import { initials } from './initials'

it.each([
  { name: 'Ana Kovač', want: 'AK' },
  { name: 'ana', want: 'A' },
  { name: '  Ana   Maria  Kovač ', want: 'AM' },
  { name: 'Željko Šimić', want: 'ŽŠ' },
  { name: '', want: '' },
])('initials of "$name" are "$want"', ({ name, want }) => {
  expect(initials(name)).toBe(want)
})

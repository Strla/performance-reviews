import { describe, expect, it } from 'vitest'
import { SetupForm } from './setup-form'

const valid = { organizationName: 'Example Ltd', name: 'Ana Kovač', email: 'ana@example.com' }

function messages(values: Record<string, string>) {
  const result = SetupForm.safeParse(values)
  return result.success ? {} : Object.fromEntries(result.error.issues.map((issue) => [issue.path.join('.'), issue.message]))
}

describe('SetupForm', () => {
  it('trims spaces around each value, as the server does', () => {
    expect(SetupForm.parse({ organizationName: '  Example Ltd ', name: '\tAna Kovač\n', email: ' ana@example.com ' })).toEqual(valid)
  })

  it('reports empty and blank fields as required, in English', () => {
    expect(messages({ organizationName: '   ', name: '', email: '' })).toEqual({
      organizationName: 'This field is required.',
      name: 'This field is required.',
      email: 'Enter an email address such as name@example.com.',
    })
  })

  it('applies the contract limits', () => {
    expect(messages({ ...valid, name: 'a'.repeat(201) })).toEqual({ name: 'Must be at most 200 characters.' })
    expect(messages({ ...valid, email: `${'a'.repeat(243)}@example.com` })).toEqual({ email: 'Must be at most 254 characters.' })
    expect(messages({ ...valid, email: 'ana@' })).toEqual({ email: 'Enter an email address such as name@example.com.' })
  })

  it.each(['željko@example.hr', 'ana@čokolada.hr', 'ana@localhost'])('accepts %s, as the server does', (email) => {
    expect(messages({ ...valid, email })).toEqual({})
  })
})

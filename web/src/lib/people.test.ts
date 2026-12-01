import type { TFunction } from 'i18next'
import { describe, expect, it } from 'vitest'
import type { PersonOutput } from '@/api/gen/model'
import { directReports, foldForSearch, managerChain, matchesSearch, peopleBelow, PersonForm, personProblem, toPersonChange } from './people'

const t = ((key: string) => key) as unknown as TFunction

function person(id: string, name: string, managerId?: string, extra: Partial<PersonOutput> = {}): PersonOutput {
  return { id, name, email: `${id}@example.com`, role: 'member', status: 'active', ...(managerId && { managerId }), ...extra }
}

// Ana leads Bo and Ema; Bo leads Cy, who leads Di.
const people = [person('ana', 'Ana Kovač'), person('bo', 'Bo Horvat', 'ana'), person('ema', 'Ema Šarić', 'ana'), person('cy', 'Cy Babić', 'bo'), person('di', 'Di Novak', 'cy')]
const byId = new Map(people.map((p) => [p.id, p]))

describe('searching people', () => {
  it('ignores letter case and diacritics', () => {
    expect(foldForSearch('Starčević ĐURĐA')).toBe('starcevic đurđa')
    expect(matchesSearch(person('x', 'Ivan Starčević'), 'starcevic')).toBe(true)
  })

  it('needs every word, in the name, the address or the job title', () => {
    const ivan = person('ivan', 'Ivan Starčević', undefined, { title: 'Staff engineer' })
    expect(matchesSearch(ivan, 'ivan engineer')).toBe(true)
    expect(matchesSearch(ivan, 'ivan@example')).toBe(true)
    expect(matchesSearch(ivan, 'ivan designer')).toBe(false)
    expect(matchesSearch(ivan, '  ')).toBe(true)
  })
})

describe('reporting lines', () => {
  it('lists direct reports by name', () => {
    expect(directReports(people, 'ana').map(({ id }) => id)).toEqual(['bo', 'ema'])
    expect(directReports(people, 'di')).toEqual([])
  })

  it('walks up the managers, nearest first', () => {
    expect(managerChain(byId, byId.get('di')!).map(({ id }) => id)).toEqual(['cy', 'bo', 'ana'])
    expect(managerChain(byId, byId.get('ana')!)).toEqual([])
  })

  it('stops at a loop rather than walk for ever', () => {
    const looped = new Map([
      ['a', person('a', 'A', 'b')],
      ['b', person('b', 'B', 'a')],
    ])
    expect(managerChain(looped, looped.get('a')!).map(({ id }) => id)).toEqual(['b'])
  })

  it('finds everyone below a person', () => {
    expect([...peopleBelow(people, 'bo')].sort()).toEqual(['cy', 'di'])
    expect([...peopleBelow(people, 'ana')].sort()).toEqual(['bo', 'cy', 'di', 'ema'])
    expect(peopleBelow(people, 'di').size).toBe(0)
  })
})

describe('the person form', () => {
  it('trims the values and leaves empty ones out of the request', () => {
    const values = PersonForm.parse({ name: ' Ana ', email: ' ana@bücher.de ', title: '  ', departmentId: '', managerId: '', role: 'member' })
    expect(toPersonChange(values)).toEqual({ name: 'Ana', email: 'ana@bücher.de', role: 'member' })
  })

  it('sends the title, department and manager when there are some', () => {
    const values = PersonForm.parse({ name: 'Bo', email: 'bo@example.com', title: 'Engineer', departmentId: 'd1', managerId: 'ana', role: 'admin' })
    expect(toPersonChange(values)).toEqual({ name: 'Bo', email: 'bo@example.com', title: 'Engineer', departmentId: 'd1', managerId: 'ana', role: 'admin' })
  })

  it.each([
    { code: 'email-taken', want: { field: 'email', message: 'people.errors.emailTaken' } },
    { code: 'manager-cycle', want: { field: 'managerId', message: 'people.errors.managerCycle' } },
    { code: 'manager-inactive', want: { field: 'managerId', message: 'people.errors.managerInactive' } },
    { code: 'last-admin', want: { field: 'role', message: 'people.errors.lastAdmin' } },
    { code: 'own-account', want: { message: 'people.errors.ownAccount' } },
  ])('puts a refused change ($code) on its field', ({ code, want }) => {
    const error = Object.assign(new Error('Conflict'), { status: 409, info: { type: 'about:blank', title: 'Conflict', status: 409, code } })
    expect(personProblem(t, error)).toEqual(want)
  })

  it('says something general about any other error', () => {
    expect(personProblem(t, Object.assign(new Error('Server'), { status: 500 }))).toEqual({ message: 'errors.server' })
  })
})

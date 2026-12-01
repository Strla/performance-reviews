import type { TFunction } from 'i18next'
import { z } from 'zod'
import { getListDepartmentsQueryOptions } from '@/api/gen/departments/departments.ts'
import { PersonChange, Problem, type PersonOutput } from '@/api/gen/model'
import { getListPeopleQueryOptions } from '@/api/gen/people/people.ts'
import i18n from '@/i18n'
import { errorMessage } from '@/lib/errors'

// The organization's people and departments: every page that shows people reads the same two lists, which the
// server keeps small (one organization, at most a few thousand people).
export const peopleQueryOptions = getListPeopleQueryOptions()
export const departmentsQueryOptions = getListDepartmentsQueryOptions()

// Sorts names as people expect in the app's language, so Čavlović comes after Cavić and before Dabić.
export const nameCollator = new Intl.Collator(i18n.language, { sensitivity: 'base', numeric: true })

// Text as search compares it: without diacritics and letter case, so "starcevic" finds "Starčević".
export function foldForSearch(text: string): string {
  return text.normalize('NFD').replace(/\p{Diacritic}/gu, '').toLocaleLowerCase()
}

// Whether a person's name, email address or job title contains every word of query.
export function matchesSearch(person: PersonOutput, query: string): boolean {
  const haystack = foldForSearch([person.name, person.email, person.title ?? ''].join(' '))
  return foldForSearch(query)
    .split(/\s+/)
    .filter(Boolean)
    .every((word) => haystack.includes(word))
}

// The people who report to id directly, by name.
export function directReports(people: PersonOutput[], id: string): PersonOutput[] {
  return people.filter(({ managerId }) => managerId === id).sort((a, b) => nameCollator.compare(a.name, b.name))
}

// The managers above a person, nearest first. The server never stores a loop, but a list fetched while managers
// changed could hold one for a moment, so the walk stops at a person it has seen.
export function managerChain(people: Map<string, PersonOutput>, person: PersonOutput): PersonOutput[] {
  const chain: PersonOutput[] = []
  const seen = new Set([person.id])
  for (let manager = person.managerId && people.get(person.managerId); manager && !seen.has(manager.id); ) {
    chain.push(manager)
    seen.add(manager.id)
    manager = manager.managerId ? people.get(manager.managerId) : undefined
  }
  return chain
}

// The IDs of everyone below a person, directly or further down: none of them can become the person's manager.
export function peopleBelow(people: PersonOutput[], id: string): Set<string> {
  const below = new Set<string>()
  const queue = [id]
  for (let current = queue.shift(); current !== undefined; current = queue.shift()) {
    for (const report of people) {
      if (report.managerId === current && !below.has(report.id) && report.id !== id) {
        below.add(report.id)
        queue.push(report.id)
      }
    }
  }
  return below
}

// The add and edit form: the contract's rules after trimming spaces as the server does. An empty title,
// department or manager means none. The email accepts addresses such as željko@example.hr, as setup does.
export const PersonForm = z.object({
  name: z.string().trim().pipe(PersonChange.shape.name),
  email: z.string().trim().pipe(z.email({ pattern: z.regexes.unicodeEmail }).max(254)),
  title: z.string().trim().max(200),
  departmentId: z.string(),
  managerId: z.string(),
  role: z.enum(['admin', 'member']),
})
export type PersonFormValues = z.input<typeof PersonForm>

export function personFormValues(person?: PersonOutput): PersonFormValues {
  return {
    name: person?.name ?? '',
    email: person?.email ?? '',
    title: person?.title ?? '',
    departmentId: person?.departmentId ?? '',
    managerId: person?.managerId ?? '',
    role: person?.role ?? 'member',
  }
}

// The request body for the form's values, leaving out what is empty.
export function toPersonChange(values: z.output<typeof PersonForm>): PersonChange {
  return {
    name: values.name,
    email: values.email,
    role: values.role,
    ...(values.title && { title: values.title }),
    ...(values.departmentId && { departmentId: values.departmentId }),
    ...(values.managerId && { managerId: values.managerId }),
  }
}

// The code of an API problem, such as email-taken, also when the error wraps the API's error as its cause.
export function problemCode(error: unknown): string | undefined {
  const problem = Problem.safeParse((error as { info?: unknown } | null)?.info)
  if (problem.success) return problem.data.code
  return error instanceof Error && error.cause !== undefined ? problemCode(error.cause) : undefined
}

// Which field of the person form a refused change is about, if any, and what to tell the person.
export function personProblem(t: TFunction, error: unknown): { field?: 'email' | 'managerId' | 'role'; message: string } {
  switch (problemCode(error)) {
    case 'email-taken':
      return { field: 'email', message: t('people.errors.emailTaken') }
    case 'manager-cycle':
      return { field: 'managerId', message: t('people.errors.managerCycle') }
    case 'manager-inactive':
      return { field: 'managerId', message: t('people.errors.managerInactive') }
    case 'last-admin':
      return { field: 'role', message: t('people.errors.lastAdmin') }
    case 'own-account':
      return { message: t('people.errors.ownAccount') }
    case 'status-unchanged':
      return { message: t('people.errors.statusUnchanged') }
    default:
      return { message: errorMessage(t, error) }
  }
}

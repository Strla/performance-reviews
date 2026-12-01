import type { TFunction } from 'i18next'
import type { PeopleImportField, PeopleImportIssueOutput, PeopleImportRowOutput } from '@/api/gen/model'

// The separator Excel uses for CSV files where the app is open: a semicolon where the decimal separator is a comma,
// as in Croatia and Germany (Excel takes the Windows list separator, which follows it), a comma elsewhere.
export function excelDelimiter(locale = navigator.language): 'comma' | 'semicolon' {
  const decimal = new Intl.NumberFormat(locale).formatToParts(1.5).find(({ type }) => type === 'decimal')?.value
  return decimal === ',' ? 'semicolon' : 'comma'
}

// The template's columns, as the server names them; the first two are required.
export const importColumns: PeopleImportField[] = ['email', 'name', 'job_title', 'department', 'manager_email', 'role']

// The most bytes of text a file may have; the server refuses larger requests.
export const maxFileLength = 1_000_000

// What an issue with a file or a row says to the person.
export function issueMessage(t: TFunction, issue: PeopleImportIssueOutput): string {
  return t(`peopleImport.issues.${issue.code}`, {
    value: issue.value ?? '',
    count: issue.count ?? 0,
    lines: (issue.lines ?? []).join(', '),
    field: issue.field ? t(`peopleImport.fields.${issue.field}`) : '',
  })
}

// What importing a row does, in a few words: "Adds them", "Updates job title, manager".
export function actionText(t: TFunction, row: PeopleImportRowOutput): string {
  if (row.action !== 'update') return t(`peopleImport.actions.${row.action}`)
  return t('peopleImport.actions.update', { fields: row.changes.map(({ field }) => t(`peopleImport.fields.${field}`)).join(', ') })
}

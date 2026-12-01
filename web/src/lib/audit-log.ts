import { infiniteQueryOptions } from '@tanstack/react-query'
import type { TFunction } from 'i18next'
import { getGetStatusQueryOptions, getListAuditEventsQueryKey, listAuditEvents } from '@/api/gen/admin/admin.ts'
import type { AuditEventOutput, ListAuditEventsParams, StatusOutput } from '@/api/gen/model'

// The actions the audit log records, in the order the filter lists them.
export const auditActions = [
  'person.created',
  'person.updated',
  'person.role_changed',
  'person.deactivated',
  'person.reactivated',
  'department.created',
  'department.renamed',
  'department.deleted',
  'people_import.applied',
  'people.exported',
  'sign_in_link.created',
  'person.sign_ins_revoked',
  'audit_log.purged',
] as const
export type AuditAction = (typeof auditActions)[number]

export type AuditLogFilters = { action?: AuditAction; person?: string }

// The log's pages for these filters, newest first. Each page's next is where the following page starts.
export function auditLogQueryOptions({ action, person }: AuditLogFilters) {
  const params: ListAuditEventsParams = { ...(action && { action }), ...(person && { person }) }
  return infiniteQueryOptions({
    queryKey: [...getListAuditEventsQueryKey(params), 'pages'] as const,
    queryFn: ({ pageParam, signal }) => listAuditEvents({ ...params, ...(pageParam && { before: pageParam }) }, { signal }),
    initialPageParam: '',
    getNextPageParam: (page) => page.next,
  })
}

export const statusQueryOptions = getGetStatusQueryOptions()

// The filter's name for an action.
export function actionLabel(t: TFunction, action: AuditAction): string {
  switch (action) {
    case 'person.created':
      return t('auditLog.actions.person.created')
    case 'person.updated':
      return t('auditLog.actions.person.updated')
    case 'person.role_changed':
      return t('auditLog.actions.person.role_changed')
    case 'person.deactivated':
      return t('auditLog.actions.person.deactivated')
    case 'person.reactivated':
      return t('auditLog.actions.person.reactivated')
    case 'department.created':
      return t('auditLog.actions.department.created')
    case 'department.renamed':
      return t('auditLog.actions.department.renamed')
    case 'department.deleted':
      return t('auditLog.actions.department.deleted')
    case 'people_import.applied':
      return t('auditLog.actions.people_import.applied')
    case 'people.exported':
      return t('auditLog.actions.people.exported')
    case 'sign_in_link.created':
      return t('auditLog.actions.sign_in_link.created')
    case 'person.sign_ins_revoked':
      return t('auditLog.actions.person.sign_ins_revoked')
    case 'audit_log.purged':
      return t('auditLog.actions.audit_log.purged')
  }
}

// How an event reads: a sentence whose <subject/> is the person or department it is about, and <from/> a
// department's earlier name. Names go in as elements, never as values, so no name is read as markup.
export type EventSentence = {
  key: `auditLog.events.${string}`
  values?: Record<string, unknown>
  // A renamed department's earlier name, from the event's details.
  from?: string
  // The department's name when the event happened, shown once the department is gone.
  recordedName?: string
}

const number = (value: unknown) => (typeof value === 'number' ? value : 0)
const text = (value: unknown) => (typeof value === 'string' ? value : undefined)

function fieldLabel(t: TFunction, field: unknown): string {
  switch (field) {
    case 'name':
      return t('auditLog.fields.name')
    case 'email':
      return t('auditLog.fields.email')
    case 'title':
      return t('auditLog.fields.title')
    case 'department_id':
      return t('auditLog.fields.department_id')
    case 'manager_id':
      return t('auditLog.fields.manager_id')
    default:
      return String(field)
  }
}

function roleLabel(t: TFunction, role: unknown): string {
  switch (role) {
    case 'admin':
      return t('auditLog.roles.admin')
    case 'member':
      return t('auditLog.roles.member')
    default:
      return String(role)
  }
}

export function eventSentence(t: TFunction, event: AuditEventOutput): EventSentence {
  const details = event.details
  switch (event.action) {
    case 'person.created':
      return { key: details.role === 'admin' ? 'auditLog.events.personCreatedAdmin' : 'auditLog.events.personCreated' }
    case 'person.updated': {
      const fields = Array.isArray(details.fields) ? details.fields : []
      return { key: 'auditLog.events.personUpdated', values: { fields: fields.map((field) => fieldLabel(t, field)) } }
    }
    case 'person.role_changed':
      return { key: 'auditLog.events.personRoleChanged', values: { from: roleLabel(t, details.from), to: roleLabel(t, details.to) } }
    case 'person.deactivated': {
      const moved = Array.isArray(details.reports_moved) ? details.reports_moved.length : 0
      return moved > 0 ? { key: 'auditLog.events.personDeactivatedMoved', values: { count: moved } } : { key: 'auditLog.events.personDeactivated' }
    }
    case 'person.reactivated':
      return { key: 'auditLog.events.personReactivated' }
    case 'department.created':
      return { key: 'auditLog.events.departmentCreated', recordedName: text(details.name) }
    case 'department.renamed':
      return { key: 'auditLog.events.departmentRenamed', from: text(details.from), recordedName: text(details.to) }
    case 'department.deleted':
      return { key: 'auditLog.events.departmentDeleted', recordedName: text(details.name) }
    case 'people_import.applied':
      return {
        key: 'auditLog.events.peopleImported',
        values: { created: number(details.created), updated: number(details.updated), unchanged: number(details.unchanged) },
      }
    case 'people.exported':
      return { key: 'auditLog.events.peopleExported', values: { count: number(details.people) } }
    case 'sign_in_link.created':
      return { key: 'auditLog.events.signInLinkCreated' }
    case 'person.sign_ins_revoked':
      return { key: 'auditLog.events.signInsRevoked' }
    case 'audit_log.purged':
      return { key: 'auditLog.events.auditLogPurged', values: { count: number(details.events) } }
    default:
      return { key: 'auditLog.events.unknown', values: { action: event.action } }
  }
}

// What the status page points out, worst first. An empty list means everything is working.
export type Finding = { level: 'danger' | 'warning'; text: string }

// Background jobs waiting longer than this mean the worker is not running or cannot keep up.
const jobsWaitingTooLong = 5 * 60

export function statusFindings(t: TFunction, status: StatusOutput): Finding[] {
  const findings: Finding[] = []
  const { database, email, jobs, people } = status
  if (jobs.oldestWaitingSeconds !== undefined && jobs.oldestWaitingSeconds > jobsWaitingTooLong) {
    findings.push({ level: 'danger', text: t('status.findings.jobsWaiting', { minutes: Math.floor(jobs.oldestWaitingSeconds / 60) }) })
  }
  if (jobs.discarded > 0) {
    findings.push({ level: 'danger', text: t('status.findings.jobsDiscarded', { count: jobs.discarded }) })
  }
  if (database.schemaVersion > database.expectedSchemaVersion) {
    findings.push({
      level: 'warning',
      text: t('status.findings.schemaNewer', { database: database.schemaVersion, app: database.expectedSchemaVersion }),
    })
  }
  if (jobs.retryable > 0) {
    findings.push({ level: 'warning', text: t('status.findings.jobsRetrying', { count: jobs.retryable }) })
  }
  if (!email.configured) {
    findings.push({ level: 'warning', text: t('status.findings.emailOff') })
  }
  if (people.admins === 1) {
    findings.push({ level: 'warning', text: t('status.findings.oneAdmin') })
  }
  return findings
}

// A background job's kind as people read it.
export function jobKindLabel(t: TFunction, kind: string): string {
  switch (kind) {
    case 'send_sign_in_code':
      return t('status.kinds.send_sign_in_code')
    case 'send_security_notice':
      return t('status.kinds.send_security_notice')
    case 'purge_expired_sign_ins':
      return t('status.kinds.purge_expired_sign_ins')
    case 'purge_old_audit_events':
      return t('status.kinds.purge_old_audit_events')
    default:
      return kind
  }
}

import { useInfiniteQuery, useQuery } from '@tanstack/react-query'
import { createFileRoute, Link } from '@tanstack/react-router'
import { ScrollTextIcon, XIcon } from 'lucide-react'
import { useId, useState, type ReactNode } from 'react'
import { Trans, useTranslation } from 'react-i18next'
import { z } from 'zod'
import type { AuditEventOutput } from '@/api/gen/model'
import { FormField, FormLabel } from '@/components/form-field'
import { PersonPicker } from '@/components/person-picker'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { Empty, EmptyDescription, EmptyHeader, EmptyMedia, EmptyTitle } from '@/components/ui/empty'
import { NativeSelect, NativeSelectOption } from '@/components/ui/native-select'
import { Table, TableBody, TableCaption, TableCell, TableHead, TableHeader, TableRow } from '@/components/ui/table'
import { actionLabel, auditActions, auditLogQueryOptions, eventSentence } from '@/lib/audit-log'
import { peopleQueryOptions } from '@/lib/people'
import { meQueryOptions } from '@/lib/session'
import { pageTitle } from '@/lib/title'

// The filters live in the address, so a link from a person's page, a reload or Back shows the same events.
const AuditLogSearch = z.object({
  action: z.enum(auditActions).optional().catch(undefined),
  person: z.uuid().optional().catch(undefined),
})
type AuditLogSearch = z.infer<typeof AuditLogSearch>

export const Route = createFileRoute('/_authenticated/_shell/admin/audit-log')({
  validateSearch: AuditLogSearch,
  head: pageTitle('auditLog.title'),
  loaderDeps: ({ search }) => ({ action: search.action, person: search.person }),
  // Someone who is not an admin sees why from the admin layout; the server would refuse the log.
  loader: async ({ context, deps }) => {
    const me = await context.queryClient.query(meQueryOptions)
    if (me?.role !== 'admin') return
    await Promise.all([context.queryClient.infiniteQuery(auditLogQueryOptions(deps)), context.queryClient.query(peopleQueryOptions)])
  },
  component: AuditLogPage,
})

const linkClass = 'text-link underline-offset-4 hover:underline'
// A link inside a sentence is underlined, so it differs from the text around it by more than its colour.
const inlineLinkClass = 'text-link underline underline-offset-4'

// The organization's audit log for admins: who changed people and departments, and when, newest first, with
// filters by action and person and older events a page at a time.
function AuditLogPage() {
  const { t } = useTranslation()
  const search = Route.useSearch()
  const navigate = Route.useNavigate()
  const { data: people = [] } = useQuery(peopleQueryOptions)
  const log = useInfiniteQuery(auditLogQueryOptions(search))
  const [announcement, setAnnouncement] = useState<{ text: string; id: number } | null>(null)
  const actionId = useId()

  const events = log.data?.pages.flatMap((page) => page.events) ?? []
  const filtered = search.action !== undefined || search.person !== undefined
  const setFilter = (change: Partial<AuditLogSearch>) =>
    void navigate({ search: (previous: AuditLogSearch) => ({ ...previous, ...change }), replace: true })

  const showOlder = async () => {
    const result = await log.fetchNextPage()
    const shown = result.data?.pages.reduce((count, page) => count + page.events.length, 0) ?? 0
    setAnnouncement({ text: t('auditLog.shown', { count: shown }), id: Date.now() })
  }

  return (
    <div className="flex max-w-5xl flex-col gap-6">
      <div className="flex flex-col gap-1">
        <h1 className="text-lg font-semibold">{t('auditLog.title')}</h1>
        <p className="text-sm text-muted-foreground">
          <Trans t={t} i18nKey="auditLog.description" components={{ status: <Link to="/admin/status" className={inlineLinkClass} /> }} />
        </p>
      </div>

      <search aria-label={t('auditLog.filters')} className="flex flex-wrap items-end gap-3">
        <div className="flex w-full flex-col gap-2 sm:w-56">
          <label htmlFor={actionId} className="text-sm leading-snug font-medium">
            {t('auditLog.action')}
          </label>
          <NativeSelect
            id={actionId}
            className="w-full"
            value={search.action ?? ''}
            onChange={(event) => setFilter({ action: (event.target.value || undefined) as AuditLogSearch['action'] })}
          >
            <NativeSelectOption value="">{t('auditLog.allActions')}</NativeSelectOption>
            {auditActions.map((action) => (
              <NativeSelectOption key={action} value={action}>
                {actionLabel(t, action)}
              </NativeSelectOption>
            ))}
          </NativeSelect>
        </div>
        <FormField name="person" className="w-full sm:w-64">
          <FormLabel>{t('auditLog.person')}</FormLabel>
          <PersonPicker
            people={people}
            value={search.person ?? ''}
            onChange={(id) => setFilter({ person: id || undefined })}
            placeholder={t('auditLog.personPlaceholder')}
            nobodyFound={t('auditLog.nobodyFound')}
          />
        </FormField>
        {filtered && (
          <Button variant="ghost" onClick={() => setFilter({ action: undefined, person: undefined })}>
            <XIcon aria-hidden />
            {t('auditLog.clearFilters')}
          </Button>
        )}
      </search>

      {log.isSuccess && events.length === 0 ? (
        <Empty className="border">
          <EmptyHeader>
            <EmptyMedia variant="icon">
              <ScrollTextIcon aria-hidden />
            </EmptyMedia>
            <EmptyTitle>{filtered ? t('auditLog.noneMatchTitle') : t('auditLog.emptyTitle')}</EmptyTitle>
            <EmptyDescription>{filtered ? t('auditLog.noneMatchBody') : t('auditLog.emptyBody')}</EmptyDescription>
          </EmptyHeader>
        </Empty>
      ) : (
        <div className="rounded-lg border">
          <Table>
            <TableCaption className="sr-only">{t('auditLog.caption')}</TableCaption>
            <TableHeader>
              <TableRow>
                {/* On a phone the time goes under who acted, so what happened keeps the width it needs. */}
                <TableHead scope="col" className="w-44 pl-4 max-sm:hidden">
                  {t('auditLog.columns.when')}
                </TableHead>
                <TableHead scope="col" className="w-56 max-sm:w-2/5 max-sm:pl-4">
                  {t('auditLog.columns.who')}
                </TableHead>
                <TableHead scope="col" className="pr-4">
                  {t('auditLog.columns.what')}
                </TableHead>
              </TableRow>
            </TableHeader>
            <TableBody>
              {events.map((event) => (
                <EventRow key={event.id} event={event} />
              ))}
            </TableBody>
          </Table>
        </div>
      )}

      {log.hasNextPage ? (
        <Button variant="outline" className="self-start" onClick={() => void showOlder()} disabled={log.isFetchingNextPage} focusableWhenDisabled>
          {log.isFetchingNextPage ? t('auditLog.loading') : t('auditLog.showOlder')}
        </Button>
      ) : (
        events.length > 0 && <p className="text-sm text-muted-foreground">{t('auditLog.end')}</p>
      )}

      <p role="status" className="sr-only">
        {announcement && <span key={announcement.id}>{announcement.text}</span>}
      </p>
    </div>
  )
}

function EventRow({ event }: { event: AuditEventOutput }) {
  const { t } = useTranslation()
  const sentence = eventSentence(t, event)

  return (
    <TableRow className="[&>td]:align-top">
      <TableCell className="pl-4 whitespace-nowrap text-muted-foreground max-sm:hidden">
        <time dateTime={event.at}>{t('auditLog.at', { at: new Date(event.at) })}</time>
      </TableCell>
      <TableCell className="whitespace-normal max-sm:pl-4">
        <div className="wrap-anywhere">
          <Actor event={event} />
        </div>
        {event.clientIp && <div className="text-xs wrap-anywhere text-muted-foreground">{t('auditLog.fromAddress', { address: event.clientIp })}</div>}
        <div className="text-xs text-muted-foreground sm:hidden">{t('auditLog.at', { at: new Date(event.at) })}</div>
      </TableCell>
      <TableCell className="pr-4 whitespace-normal">
        <span className="wrap-anywhere">
          <Trans
            t={t}
            // The key is one of the sentences above; its values are numbers and translated words.
            i18nKey={sentence.key as 'auditLog.events.unknown'}
            values={sentence.values}
            components={{ subject: <Subject event={event} recordedName={sentence.recordedName} />, from: <>{sentence.from}</> }}
          />
        </span>
        {event.details.source === 'import' && (
          <Badge variant="secondary" className="ml-2 align-middle">
            {t('auditLog.fromImport')}
          </Badge>
        )}
      </TableCell>
    </TableRow>
  )
}

function PersonLink({ id, inline, children }: { id: string; inline?: boolean; children: ReactNode }) {
  return (
    <Link to="/people/$personId" params={{ personId: id }} className={inline ? inlineLinkClass : linkClass}>
      {children}
    </Link>
  )
}

function Actor({ event }: { event: AuditEventOutput }) {
  const { t } = useTranslation()
  switch (event.actorType) {
    case 'cli':
      return t('auditLog.actors.cli')
    case 'system':
      return t('auditLog.actors.system')
    default:
      return event.actorId && event.actorName ? <PersonLink id={event.actorId}>{event.actorName}</PersonLink> : t('auditLog.actors.gone')
  }
}

// The person or department an event is about, by their current name, or by the name the event recorded once a
// department is gone.
function Subject({ event, recordedName }: { event: AuditEventOutput; recordedName?: string }) {
  const { t } = useTranslation()
  const { subjectId, subjectName } = event
  if (event.subjectType === 'person') {
    return subjectId && subjectName ? (
      <PersonLink id={subjectId} inline>
        {subjectName}
      </PersonLink>
    ) : (
      <>{t('auditLog.gone')}</>
    )
  }
  if (subjectId && subjectName) {
    return (
      <Link to="/people" search={{ department: subjectId }} className={inlineLinkClass}>
        {subjectName}
      </Link>
    )
  }
  return <>{recordedName ?? t('auditLog.goneDepartment')}</>
}

import { useQuery } from '@tanstack/react-query'
import { createFileRoute, Link } from '@tanstack/react-router'
import { CircleCheckIcon, CircleXIcon, RefreshCwIcon, TriangleAlertIcon } from 'lucide-react'
import type { ReactNode } from 'react'
import { useTranslation } from 'react-i18next'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { Card, CardContent, CardHeader, CardTitle } from '@/components/ui/card'
import { Table, TableBody, TableCaption, TableCell, TableHead, TableHeader, TableRow } from '@/components/ui/table'
import { jobKindLabel, statusFindings, statusQueryOptions, type Finding } from '@/lib/audit-log'
import { meQueryOptions } from '@/lib/session'
import { pageTitle } from '@/lib/title'

export const Route = createFileRoute('/_authenticated/_shell/admin/status')({
  head: pageTitle('status.title'),
  // Someone who is not an admin sees why from the admin layout; the server would refuse the status.
  loader: async ({ context }) => {
    const me = await context.queryClient.query(meQueryOptions)
    if (me?.role === 'admin') await context.queryClient.query(statusQueryOptions)
  },
  component: StatusPage,
})

// How the server is doing, for admins: what needs attention first, then the app, its database, email, single
// sign-on, people, the audit log's retention and the background jobs with their latest failures.
function StatusPage() {
  const { t } = useTranslation()
  const { data: status, dataUpdatedAt, refetch, isFetching } = useQuery(statusQueryOptions)
  if (!status) return null

  const findings = statusFindings(t, status)
  const { database, email, singleSignOn, people, jobs } = status
  const schemaNewer = database.schemaVersion > database.expectedSchemaVersion

  return (
    <div className="flex max-w-4xl flex-col gap-6">
      <div className="flex flex-wrap items-start justify-between gap-4">
        <div className="flex flex-col gap-1">
          <h1 className="text-lg font-semibold">{t('status.title')}</h1>
          <p className="text-sm text-muted-foreground">{t('status.description')}</p>
        </div>
        <div className="flex items-center gap-3">
          <p role="status" className="text-sm text-muted-foreground">
            {t('status.checked', { at: new Date(dataUpdatedAt) })}
          </p>
          <Button variant="outline" onClick={() => void refetch()} disabled={isFetching} focusableWhenDisabled>
            <RefreshCwIcon aria-hidden />
            {t('status.refresh')}
          </Button>
        </div>
      </div>

      <section aria-labelledby="findings-heading" className="flex flex-col gap-3">
        <h2 id="findings-heading" className="text-base font-medium">
          {t('status.findingsTitle')}
        </h2>
        <ul className="divide-y rounded-lg border">
          {findings.length === 0 ? (
            <FindingRow level="success" text={t('status.findings.allGood')} />
          ) : (
            findings.map((finding) => <FindingRow key={finding.text} {...finding} />)
          )}
        </ul>
      </section>

      <div className="grid gap-4 sm:grid-cols-2">
        <Section title={t('status.app')}>
          <Detail term={t('status.version')}>{status.version}</Detail>
          <Detail term={t('status.startedAt')}>
            <time dateTime={status.startedAt}>{t('status.date', { at: new Date(status.startedAt) })}</time>
          </Detail>
        </Section>
        <Section title={t('status.database')}>
          <Detail term={t('status.serverVersion')}>{database.serverVersion}</Detail>
          <Detail term={t('status.schemaVersion')}>
            {schemaNewer
              ? t('status.schemaNewer', { version: database.schemaVersion, app: database.expectedSchemaVersion })
              : t('status.schemaCurrent', { version: database.schemaVersion })}
          </Detail>
        </Section>
        <Section title={t('status.email')} notSetUp={!email.configured}>
          <Detail term={t('status.emailServer')}>
            {email.host}:{email.port}
          </Detail>
          <Detail term={t('status.emailFrom')}>{email.from}</Detail>
        </Section>
        <Section title={t('status.singleSignOn')} notSetUp={!singleSignOn.configured}>
          <Detail term={t('status.provider')}>{singleSignOn.name}</Detail>
          <Detail term={t('status.issuer')}>{singleSignOn.issuer}</Detail>
        </Section>
        <Section title={t('status.people')}>
          <Detail term={t('status.active')}>{people.active}</Detail>
          <Detail term={t('status.deactivated')}>{people.deactivated}</Detail>
          <Detail term={t('status.admins')}>{people.admins}</Detail>
        </Section>
        <Section
          title={t('status.auditLog')}
          footer={
            <Link to="/admin/audit-log" className="text-sm text-link underline-offset-4 hover:underline">
              {t('status.openAuditLog')}
            </Link>
          }
        >
          <Detail term={t('status.retention')}>{t('status.retentionDays', { count: status.auditRetentionDays })}</Detail>
        </Section>
      </div>

      <section aria-labelledby="jobs-heading" className="flex flex-col gap-3">
        <h2 id="jobs-heading" className="text-base font-medium">
          {t('status.jobs')}
        </h2>
        <dl className="grid grid-cols-2 gap-3 sm:grid-cols-6">
          <Count term={t('status.available')} value={jobs.available} />
          <Count term={t('status.running')} value={jobs.running} />
          <Count term={t('status.scheduled')} value={jobs.scheduled} />
          <Count term={t('status.retryable')} value={jobs.retryable} />
          <Count term={t('status.discarded')} value={jobs.discarded} />
          <Count
            term={t('status.oldestWaiting')}
            value={jobs.oldestWaitingSeconds === undefined ? '—' : t('status.seconds', { count: jobs.oldestWaitingSeconds })}
          />
        </dl>
        <h3 className="text-sm font-medium">{t('status.failuresTitle')}</h3>
        {jobs.recentFailures.length === 0 ? (
          <p className="text-sm text-muted-foreground">{t('status.noFailures')}</p>
        ) : (
          <div className="rounded-lg border">
            <Table>
              <TableCaption className="sr-only">{t('status.failuresCaption')}</TableCaption>
              <TableHeader>
                <TableRow>
                  <TableHead scope="col" className="pl-4">
                    {t('status.failureColumns.job')}
                  </TableHead>
                  {/* On a phone the attempt and time go under the job, so the error keeps the width it needs. */}
                  <TableHead scope="col" className="max-sm:hidden">
                    {t('status.failureColumns.attempt')}
                  </TableHead>
                  <TableHead scope="col" className="max-sm:hidden">
                    {t('status.failureColumns.when')}
                  </TableHead>
                  <TableHead scope="col" className="pr-4">
                    {t('status.failureColumns.error')}
                  </TableHead>
                </TableRow>
              </TableHeader>
              <TableBody>
                {jobs.recentFailures.map((failure, index) => (
                  // Failures have no ID of their own; the list is replaced as a whole.
                  <TableRow key={index} className="[&>td]:align-top">
                    <TableCell className="pl-4 whitespace-normal max-sm:w-2/5">
                      <div>{jobKindLabel(t, failure.kind)}</div>
                      <Badge variant={failure.discarded ? 'danger' : 'inactive'} className="mt-1">
                        {failure.discarded ? t('status.gaveUp') : t('status.willRetry')}
                      </Badge>
                      <div className="mt-1 text-xs text-muted-foreground sm:hidden">
                        {t('status.attempts', { attempt: failure.attempt, max: failure.maxAttempts })}
                        <br />
                        {t('status.date', { at: new Date(failure.at) })}
                      </div>
                    </TableCell>
                    <TableCell className="max-sm:hidden">{t('status.attempts', { attempt: failure.attempt, max: failure.maxAttempts })}</TableCell>
                    <TableCell className="whitespace-nowrap text-muted-foreground max-sm:hidden">
                      <time dateTime={failure.at}>{t('status.date', { at: new Date(failure.at) })}</time>
                    </TableCell>
                    <TableCell className="pr-4 font-mono text-xs whitespace-normal wrap-anywhere">{failure.error}</TableCell>
                  </TableRow>
                ))}
              </TableBody>
            </Table>
          </div>
        )}
      </section>
    </div>
  )
}

const findingIcons = {
  danger: <CircleXIcon aria-hidden className="size-4 shrink-0 text-danger" />,
  warning: <TriangleAlertIcon aria-hidden className="size-4 shrink-0 text-warning" />,
  success: <CircleCheckIcon aria-hidden className="size-4 shrink-0 text-success" />,
}

// One finding, with an icon and, for screen readers, its level in words, so colour is not the only sign.
function FindingRow({ level, text }: { level: Finding['level'] | 'success'; text: string }) {
  const { t } = useTranslation()
  return (
    <li className="flex items-start gap-3 px-4 py-3 text-sm">
      <span className="mt-0.5">{findingIcons[level]}</span>
      <span>
        <span className="sr-only">{t(`status.level.${level}`)}: </span>
        {text}
      </span>
    </li>
  )
}

// A card of details, or "Not set up" for a feature that is off.
function Section({ title, notSetUp, footer, children }: { title: string; notSetUp?: boolean; footer?: ReactNode; children: ReactNode }) {
  const { t } = useTranslation()
  return (
    <Card size="sm">
      <CardHeader>
        <CardTitle>
          <h2 className="text-sm font-medium">{title}</h2>
        </CardTitle>
      </CardHeader>
      <CardContent className="flex flex-col gap-3">
        {notSetUp ? (
          <p className="text-sm text-muted-foreground">{t('status.notSetUp')}</p>
        ) : (
          <dl className="grid grid-cols-[8rem_1fr] gap-x-4 gap-y-2 text-sm">{children}</dl>
        )}
        {footer}
      </CardContent>
    </Card>
  )
}

function Detail({ term, children }: { term: string; children: ReactNode }) {
  return (
    <>
      <dt className="text-muted-foreground">{term}</dt>
      <dd className="min-w-0 wrap-anywhere">{children}</dd>
    </>
  )
}

function Count({ term, value }: { term: string; value: ReactNode }) {
  return (
    <div className="flex flex-col gap-1 rounded-lg border px-3 py-2">
      <dt className="text-xs text-muted-foreground">{term}</dt>
      <dd className="text-lg font-semibold tabular-nums">{value}</dd>
    </div>
  )
}

import { useQuery } from '@tanstack/react-query'
import { createFileRoute, Link } from '@tanstack/react-router'
import { ChevronLeftIcon, EllipsisIcon, HistoryIcon, PencilIcon, UserCheckIcon, UserXIcon } from 'lucide-react'
import { Fragment, useMemo, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'
import type { PersonOutput } from '@/api/gen/model'
import { PersonFormDialog } from '@/components/person-form-dialog'
import { DeactivateDialog, ReactivateDialog } from '@/components/person-status-dialogs'
import { Avatar, AvatarFallback } from '@/components/ui/avatar'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuLinkItem,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
} from '@/components/ui/dropdown-menu'
import { Item, ItemContent, ItemDescription, ItemMedia, ItemTitle } from '@/components/ui/item'
import i18n from '@/i18n'
import { initials } from '@/lib/initials'
import { departmentsQueryOptions, directReports, managerChain, peopleQueryOptions } from '@/lib/people'
import { meQueryOptions } from '@/lib/session'

export const Route = createFileRoute('/_authenticated/_shell/people/$personId')({
  // The person's name is the page's title, from the list every people page reads.
  loader: async ({ context, params }) => {
    const [people] = await Promise.all([context.queryClient.query(peopleQueryOptions), context.queryClient.query(departmentsQueryOptions)])
    return people.find(({ id }) => id === params.personId)?.name
  },
  head: ({ loaderData }) => ({ meta: [{ title: i18n.t('app.pageTitle', { page: loaderData ?? i18n.t('people.title') }) }] }),
  component: PersonPage,
})

type Dialog = 'edit' | 'deactivate' | 'reactivate'

// The person page, the app's central object: who someone is, whom they report to and who reports to them. Admins
// edit, deactivate and reactivate them here.
function PersonPage() {
  const { t } = useTranslation()
  const { personId } = Route.useParams()
  const { data: people = [] } = useQuery(peopleQueryOptions)
  const { data: departments = [] } = useQuery(departmentsQueryOptions)
  const { data: me } = useQuery(meQueryOptions)
  const [dialog, setDialog] = useState<Dialog | null>(null)
  const [announcement, setAnnouncement] = useState<{ text: string; id: number } | null>(null)
  const announcements = useRef(0)
  const actions = useRef<HTMLButtonElement>(null)

  const peopleById = useMemo(() => new Map(people.map((person) => [person.id, person])), [people])
  const person = peopleById.get(personId)

  if (!person) {
    return (
      <div className="flex max-w-2xl flex-col items-start gap-3">
        <h1 className="text-lg font-semibold">{t('people.title')}</h1>
        <p className="text-sm text-muted-foreground">{t('people.profile.notFound')}</p>
        <BackToPeople />
      </div>
    )
  }

  const admin = me?.role === 'admin'
  const department = person.departmentId ? departments.find(({ id }) => id === person.departmentId) : undefined
  const chain = managerChain(peopleById, person)
  const reports = directReports(people, person.id)
  const announce = (text: string) => setAnnouncement({ text, id: ++announcements.current })

  return (
    <div className="flex max-w-3xl flex-col gap-6">
      <BackToPeople />

      <div className="flex flex-wrap items-start justify-between gap-4">
        <div className="flex min-w-0 items-center gap-4">
          <Avatar aria-hidden className="size-12 rounded-lg">
            <AvatarFallback className="rounded-lg">{initials(person.name)}</AvatarFallback>
          </Avatar>
          <div className="flex min-w-0 flex-col gap-1">
            <h1 className="text-lg font-semibold wrap-anywhere">{person.name}</h1>
            <p className="text-sm text-muted-foreground">{[person.title, department?.name].filter(Boolean).join(' · ') || person.email}</p>
            {(person.role === 'admin' || person.status === 'deactivated') && (
              <div className="flex gap-1">
                {person.role === 'admin' && <Badge variant="secondary">{t('people.admin')}</Badge>}
                {person.status === 'deactivated' && <Badge variant="inactive">{t('people.deactivated')}</Badge>}
              </div>
            )}
          </div>
        </div>
        {admin && (
          <div className="flex items-center gap-2">
            <Button variant="outline" onClick={() => setDialog('edit')}>
              <PencilIcon aria-hidden />
              {t('people.profile.edit')}
            </Button>
            <DropdownMenu>
              <DropdownMenuTrigger
                render={<Button ref={actions} variant="outline" size="icon" aria-label={t('people.profile.actions', { name: person.name })} />}
              >
                <EllipsisIcon aria-hidden />
              </DropdownMenuTrigger>
              <DropdownMenuContent align="end">
                <DropdownMenuLinkItem render={<Link to="/admin/audit-log" search={{ person: person.id }} />}>
                  <HistoryIcon aria-hidden />
                  {t('people.profile.history')}
                </DropdownMenuLinkItem>
                <DropdownMenuSeparator />
                {person.status === 'active' ? (
                  <DropdownMenuItem variant="destructive" onClick={() => setDialog('deactivate')} disabled={person.id === me?.id}>
                    <UserXIcon aria-hidden />
                    {t('people.profile.deactivate')}
                  </DropdownMenuItem>
                ) : (
                  <DropdownMenuItem onClick={() => setDialog('reactivate')}>
                    <UserCheckIcon aria-hidden />
                    {t('people.profile.reactivate')}
                  </DropdownMenuItem>
                )}
              </DropdownMenuContent>
            </DropdownMenu>
          </div>
        )}
      </div>

      <section aria-labelledby="details-heading" className="flex flex-col gap-3">
        <h2 id="details-heading" className="text-base font-medium">
          {t('people.profile.details')}
        </h2>
        <dl className="grid grid-cols-1 gap-x-6 gap-y-3 text-sm sm:grid-cols-[10rem_1fr]">
          <Detail term={t('people.profile.email')}>
            <span className="wrap-anywhere">{person.email}</span>
          </Detail>
          <Detail term={t('people.profile.manager')}>
            {chain[0] ? <PersonLink person={chain[0]} /> : <span className="text-muted-foreground">{t('people.profile.noManager')}</span>}
          </Detail>
          {chain.length > 1 && (
            <Detail term={t('people.profile.reportsTo')}>
              <span className="flex flex-wrap items-center gap-x-1.5">
                {[...chain].reverse().map((manager, index) => (
                  <Fragment key={manager.id}>
                    {index > 0 && <span aria-hidden className="text-muted-foreground">›</span>}
                    <PersonLink person={manager} />
                  </Fragment>
                ))}
              </span>
            </Detail>
          )}
          <Detail term={t('people.profile.department')}>
            {department ? (
              <Link to="/people" search={{ department: department.id }} className="text-link underline-offset-4 hover:underline">
                {department.name}
              </Link>
            ) : (
              <span className="text-muted-foreground">{t('people.profile.noDepartment')}</span>
            )}
          </Detail>
          <Detail term={t('people.profile.role')}>{t(`account.role.${person.role}`)}</Detail>
          {person.deactivatedAt && (
            <Detail term={t('people.profile.deactivatedOn')}>{t('people.profile.deactivatedDate', { date: new Date(person.deactivatedAt) })}</Detail>
          )}
        </dl>
      </section>

      <section aria-labelledby="reports-heading" className="flex flex-col gap-3">
        <div className="flex items-baseline gap-2">
          <h2 id="reports-heading" className="text-base font-medium">
            {t('people.profile.reports')}
          </h2>
          {reports.length > 0 && <span className="text-sm text-muted-foreground">{t('people.profile.reportsCount', { count: reports.length })}</span>}
        </div>
        {reports.length === 0 ? (
          <p className="text-sm text-muted-foreground">{t('people.profile.noReports')}</p>
        ) : (
          <ul aria-labelledby="reports-heading" className="divide-y rounded-lg border">
            {reports.map((report) => (
              <li key={report.id}>
                <Item size="sm">
                  <ItemMedia>
                    <Avatar aria-hidden className="size-7 rounded-md">
                      <AvatarFallback className="rounded-md text-xs">{initials(report.name)}</AvatarFallback>
                    </Avatar>
                  </ItemMedia>
                  <ItemContent>
                    <ItemTitle>
                      <PersonLink person={report} />
                      {report.status === 'deactivated' && <Badge variant="inactive">{t('people.deactivated')}</Badge>}
                    </ItemTitle>
                    {report.title && <ItemDescription>{report.title}</ItemDescription>}
                  </ItemContent>
                </Item>
              </li>
            ))}
          </ul>
        )}
      </section>

      <p role="status" className="sr-only">
        {announcement && <span key={announcement.id}>{announcement.text}</span>}
      </p>

      {dialog === 'edit' && (
        <PersonFormDialog
          person={person}
          open
          onClose={(saved) => {
            setDialog(null)
            if (saved) announce(t('people.profile.saved', { name: saved.name }))
          }}
        />
      )}
      {dialog === 'deactivate' && (
        <DeactivateDialog
          person={person}
          open
          onClose={(done) => {
            setDialog(null)
            if (done) announce(t('people.profile.deactivatedStatus', { name: person.name }))
          }}
        />
      )}
      {dialog === 'reactivate' && (
        <ReactivateDialog
          person={person}
          open
          onClose={(done) => {
            setDialog(null)
            if (done) announce(t('people.profile.reactivatedStatus', { name: person.name }))
          }}
        />
      )}
    </div>
  )
}

function Detail({ term, children }: { term: string; children: React.ReactNode }) {
  return (
    <>
      <dt className="text-muted-foreground">{term}</dt>
      <dd className="min-w-0">{children}</dd>
    </>
  )
}

function PersonLink({ person }: { person: PersonOutput }) {
  return (
    <Link to="/people/$personId" params={{ personId: person.id }} className="text-link underline-offset-4 hover:underline">
      {person.name}
    </Link>
  )
}

function BackToPeople() {
  const { t } = useTranslation()
  return (
    <Link to="/people" className="inline-flex w-fit items-center gap-1 text-sm text-muted-foreground underline-offset-4 hover:underline">
      <ChevronLeftIcon aria-hidden className="size-4" />
      {t('people.profile.back')}
    </Link>
  )
}

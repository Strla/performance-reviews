import { useQuery } from '@tanstack/react-query'
import { createFileRoute, Link } from '@tanstack/react-router'
import {
  createPaginatedRowModel,
  createSortedRowModel,
  rowPaginationFeature,
  rowSortingFeature,
  tableFeatures,
  useTable,
  type ColumnDef,
  type Header,
  type PaginationState,
  type SortingState,
  type Updater,
} from '@tanstack/react-table'
import { ArrowDownIcon, ArrowUpIcon, ChevronsUpDownIcon, DownloadIcon, PlusIcon, SearchIcon } from 'lucide-react'
import { useEffect, useId, useMemo, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { z } from 'zod'
import type { PersonOutput } from '@/api/gen/model'
import { PersonFormDialog } from '@/components/person-form-dialog'
import { Avatar, AvatarFallback } from '@/components/ui/avatar'
import { Badge } from '@/components/ui/badge'
import { Button, buttonVariants } from '@/components/ui/button'
import { InputGroup, InputGroupAddon, InputGroupInput } from '@/components/ui/input-group'
import { NativeSelect, NativeSelectOption } from '@/components/ui/native-select'
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from '@/components/ui/table'
import { initials } from '@/lib/initials'
import { departmentsQueryOptions, matchesSearch, nameCollator, peopleQueryOptions } from '@/lib/people'
import { meQueryOptions } from '@/lib/session'
import { excelDelimiter } from '@/lib/people-import'
import { pageTitle } from '@/lib/title'

const pageSize = 50
const sortable = ['name', 'title', 'department', 'manager'] as const
type SortColumn = (typeof sortable)[number]

// The list's search, filters, sort and page live in the address, so a link, a reload or Back shows the same list.
// Every key is optional: a default is left out of the address. A sort starting with "-" is descending.
const PeopleSearch = z.object({
  q: z.string().max(200).optional().catch(undefined),
  department: z.string().max(40).optional().catch(undefined),
  status: z.enum(['deactivated', 'all']).optional().catch(undefined),
  sort: z.enum(sortable.flatMap((column) => [column, `-${column}`] as const) as [string, ...string[]]).optional().catch(undefined),
  page: z.number().int().min(2).optional().catch(undefined),
})
type PeopleSearch = z.infer<typeof PeopleSearch>

export const Route = createFileRoute('/_authenticated/_shell/people/')({
  validateSearch: PeopleSearch,
  head: pageTitle('people.title'),
  loader: ({ context }) => Promise.all([context.queryClient.query(peopleQueryOptions), context.queryClient.query(departmentsQueryOptions)]),
  component: PeoplePage,
})

// The table sorts and pages; filtering happens before, on the list itself.
const features = tableFeatures({
  rowSortingFeature,
  rowPaginationFeature,
  sortedRowModel: createSortedRowModel(),
  paginatedRowModel: createPaginatedRowModel(),
})

// Sorts text as people expect in the app's language; people without a value come last either way.
const byName = (a: unknown, b: unknown) => nameCollator.compare(String(a), String(b))

function PeoplePage() {
  const { t } = useTranslation()
  const search = Route.useSearch()
  const navigate = Route.useNavigate()
  const { data: people = [] } = useQuery(peopleQueryOptions)
  const { data: departments = [] } = useQuery(departmentsQueryOptions)
  const { data: me } = useQuery(meQueryOptions)
  const admin = me?.role === 'admin'
  const [adding, setAdding] = useState(false)
  const searchId = useId()
  const departmentId = useId()
  const statusId = useId()

  // The search box updates the address a moment after typing stops, without filling the history.
  const [query, setQuery] = useState(search.q ?? '')
  useEffect(() => {
    if (query === (search.q ?? '')) return
    const timer = setTimeout(() => {
      void navigate({ search: (previous: PeopleSearch) => ({ ...previous, q: query || undefined, page: undefined }), replace: true })
    }, 250)
    return () => clearTimeout(timer)
  }, [query, search.q, navigate])

  const peopleById = useMemo(() => new Map(people.map((person) => [person.id, person])), [people])
  const departmentNames = useMemo(() => new Map(departments.map(({ id, name }) => [id, name])), [departments])
  const status = search.status ?? 'active'
  const rows = useMemo(
    () =>
      people.filter(
        (person) =>
          (status === 'all' || person.status === status) &&
          (!search.department || (search.department === 'none' ? !person.departmentId : person.departmentId === search.department)) &&
          matchesSearch(person, search.q ?? ''),
      ),
    [people, status, search.department, search.q],
  )

  const columns = useMemo<ColumnDef<typeof features, PersonOutput>[]>(
    () => [
      { id: 'name', accessorFn: (person) => person.name, sortFn: (a, b, id) => byName(a.getValue(id), b.getValue(id)) },
      { id: 'title', accessorFn: (person) => person.title, sortFn: (a, b, id) => byName(a.getValue(id), b.getValue(id)), sortUndefined: 'last' },
      {
        id: 'department',
        accessorFn: (person) => (person.departmentId ? departmentNames.get(person.departmentId) : undefined),
        sortFn: (a, b, id) => byName(a.getValue(id), b.getValue(id)),
        sortUndefined: 'last',
      },
      {
        id: 'manager',
        accessorFn: (person) => (person.managerId ? peopleById.get(person.managerId)?.name : undefined),
        sortFn: (a, b, id) => byName(a.getValue(id), b.getValue(id)),
        sortUndefined: 'last',
      },
    ],
    [departmentNames, peopleById],
  )

  const sort = search.sort ?? 'name'
  const sorting: SortingState = [{ id: sort.replace(/^-/, ''), desc: sort.startsWith('-') }]
  const pageCount = Math.max(1, Math.ceil(rows.length / pageSize))
  // A page past the end, as after a filter narrowed the list in another tab, shows the last one.
  const pagination: PaginationState = { pageIndex: Math.min((search.page ?? 1) - 1, pageCount - 1), pageSize }

  const table = useTable({
    features,
    columns,
    data: rows,
    getRowId: (person) => person.id,
    state: { sorting, pagination },
    onSortingChange: (updater: Updater<SortingState>) => {
      const [next] = typeof updater === 'function' ? updater(sorting) : updater
      const value = next ? `${next.desc ? '-' : ''}${next.id}` : undefined
      void navigate({ search: (previous: PeopleSearch) => ({ ...previous, sort: value === 'name' ? undefined : value, page: undefined }), replace: true })
    },
    onPaginationChange: (updater: Updater<PaginationState>) => {
      const next = typeof updater === 'function' ? updater(pagination) : updater
      void navigate({ search: (previous: PeopleSearch) => ({ ...previous, page: next.pageIndex > 0 ? next.pageIndex + 1 : undefined }) })
    },
    enableMultiSort: false,
    enableSortingRemoval: false,
    autoResetPageIndex: false,
  })

  const filter = (change: Partial<PeopleSearch>) =>
    void navigate({ search: (previous: PeopleSearch) => ({ ...previous, ...change, page: undefined }), replace: true })
  const filtered = Boolean(search.q || search.department || search.status)
  const from = rows.length === 0 ? 0 : pagination.pageIndex * pageSize + 1
  const to = Math.min(rows.length, (pagination.pageIndex + 1) * pageSize)
  const sortedColumn = sorting[0]
  const columnLabel = (id: string) => t(`people.columns.${id as SortColumn}`)

  return (
    <div className="flex flex-col gap-4">
      <div className="flex flex-wrap items-start justify-between gap-3">
        <div className="flex flex-col gap-1">
          <h1 className="text-lg font-semibold">{t('people.title')}</h1>
          {me && <p className="text-sm text-muted-foreground">{t('people.description', { organization: me.organizationName })}</p>}
        </div>
        {admin && (
          <div className="flex flex-wrap gap-2">
            {/* A plain link: the browser downloads the file with the session cookie. */}
            <a href={`/api/people/export?delimiter=${excelDelimiter()}`} download className={buttonVariants({ variant: 'outline' })}>
              <DownloadIcon aria-hidden />
              {t('people.export')}
            </a>
            <Button onClick={() => setAdding(true)}>
              <PlusIcon aria-hidden />
              {t('people.add')}
            </Button>
          </div>
        )}
      </div>

      <div className="flex flex-wrap items-end gap-3">
        <div className="flex min-w-56 flex-1 flex-col gap-1.5">
          <label htmlFor={searchId} className="text-sm font-medium">
            {t('people.search')}
          </label>
          <InputGroup>
            <InputGroupAddon>
              <SearchIcon aria-hidden />
            </InputGroupAddon>
            <InputGroupInput
              id={searchId}
              type="search"
              value={query}
              onChange={(event) => setQuery(event.target.value)}
              placeholder={t('people.searchPlaceholder')}
              autoComplete="off"
              spellCheck={false}
            />
          </InputGroup>
        </div>
        <div className="flex flex-col gap-1.5">
          <label htmlFor={departmentId} className="text-sm font-medium">
            {t('people.filters.department')}
          </label>
          <NativeSelect id={departmentId} value={search.department ?? ''} onChange={(event) => filter({ department: event.target.value || undefined })}>
            <NativeSelectOption value="">{t('people.filters.allDepartments')}</NativeSelectOption>
            {[...departments]
              .sort((a, b) => nameCollator.compare(a.name, b.name))
              .map((department) => (
                <NativeSelectOption key={department.id} value={department.id}>
                  {department.name}
                </NativeSelectOption>
              ))}
            <NativeSelectOption value="none">{t('people.filters.noDepartment')}</NativeSelectOption>
          </NativeSelect>
        </div>
        {admin && (
          <div className="flex flex-col gap-1.5">
            <label htmlFor={statusId} className="text-sm font-medium">
              {t('people.filters.status')}
            </label>
            <NativeSelect
              id={statusId}
              value={status}
              onChange={(event) => filter({ status: event.target.value === 'active' ? undefined : (event.target.value as PeopleSearch['status']) })}
            >
              <NativeSelectOption value="active">{t('people.filters.active')}</NativeSelectOption>
              <NativeSelectOption value="deactivated">{t('people.filters.deactivated')}</NativeSelectOption>
              <NativeSelectOption value="all">{t('people.filters.everyone')}</NativeSelectOption>
            </NativeSelect>
          </div>
        )}
        {filtered && (
          <Button
            variant="ghost"
            onClick={() => {
              setQuery('')
              filter({ q: undefined, department: undefined, status: undefined })
            }}
          >
            {t('people.filters.clear')}
          </Button>
        )}
      </div>

      {/* Always in the page, so screen readers hear the count change as the filters change (WCAG 4.1.3). */}
      <p role="status" className="text-sm text-muted-foreground">
        {rows.length === 0 ? t('people.noneMatch') : t('people.count', { count: rows.length })}
      </p>

      {rows.length > 0 && (
        <Table>
          <caption className="sr-only">
            {t('people.caption', {
              column: columnLabel(sortedColumn?.id ?? 'name'),
              direction: sortedColumn?.desc ? t('people.descending') : t('people.ascending'),
            })}
          </caption>
          <TableHeader>
            {table.getHeaderGroups().map((headerGroup) => (
              <TableRow key={headerGroup.id}>
                {headerGroup.headers.map((header) => (
                  <SortableHead key={header.id} header={header} label={columnLabel(header.column.id)} />
                ))}
                <TableHead scope="col">{t('people.columns.role')}</TableHead>
              </TableRow>
            ))}
          </TableHeader>
          <TableBody>
            {table.getRowModel().rows.map((row) => {
              const person = row.original
              const manager = person.managerId ? peopleById.get(person.managerId) : undefined
              return (
                <TableRow key={row.id}>
                  {/* The row's header is the person, named by the link inside it. */}
                  {/* oxlint-disable-next-line jsx-a11y/control-has-associated-label */}
                  <th scope="row" className="p-2 text-left font-normal">
                    <div className="flex items-center gap-2.5">
                      <Avatar aria-hidden className="size-7 rounded-md">
                        <AvatarFallback className="rounded-md text-xs">{initials(person.name)}</AvatarFallback>
                      </Avatar>
                      <div className="flex min-w-0 flex-col">
                        <Link
                          to="/people/$personId"
                          params={{ personId: person.id }}
                          className="truncate font-medium underline-offset-4 hover:underline"
                        >
                          {person.name}
                        </Link>
                        <span className="truncate text-xs text-muted-foreground">{person.email}</span>
                      </div>
                    </div>
                  </th>
                  <TableCell className="text-muted-foreground">{person.title ?? t('people.none')}</TableCell>
                  <TableCell className="text-muted-foreground">
                    {(person.departmentId && departmentNames.get(person.departmentId)) || t('people.none')}
                  </TableCell>
                  <TableCell>
                    {manager ? (
                      <Link to="/people/$personId" params={{ personId: manager.id }} className="underline-offset-4 hover:underline">
                        {manager.name}
                      </Link>
                    ) : (
                      <span className="text-muted-foreground">{t('people.none')}</span>
                    )}
                  </TableCell>
                  <TableCell>
                    <div className="flex flex-wrap gap-1">
                      {person.role === 'admin' && <Badge variant="secondary">{t('people.admin')}</Badge>}
                      {person.status === 'deactivated' && <Badge variant="inactive">{t('people.deactivated')}</Badge>}
                    </div>
                  </TableCell>
                </TableRow>
              )
            })}
          </TableBody>
        </Table>
      )}

      {rows.length > pageSize && (
        <div className="flex items-center justify-end gap-3 text-sm">
          <span className="text-muted-foreground">{t('people.range', { from, to, count: rows.length })}</span>
          <Button variant="outline" size="sm" onClick={() => table.previousPage()} disabled={!table.getCanPreviousPage()} focusableWhenDisabled>
            {t('people.previous')}
          </Button>
          <Button variant="outline" size="sm" onClick={() => table.nextPage()} disabled={!table.getCanNextPage()} focusableWhenDisabled>
            {t('people.next')}
          </Button>
        </div>
      )}

      {adding && <PersonFormDialog open={adding} onClose={() => setAdding(false)} />}
    </div>
  )
}

// A column header whose button sorts by the column. aria-sort sits on the sorted column only, as the WAI-ARIA
// sortable table example does, and the icon's shape, not only its colour, shows the direction.
function SortableHead({ header, label }: { header: Header<typeof features, PersonOutput, unknown>; label: string }) {
  const sorted = header.column.getIsSorted()
  return (
    <TableHead scope="col" aria-sort={sorted === 'asc' ? 'ascending' : sorted === 'desc' ? 'descending' : undefined}>
      <button
        type="button"
        onClick={() => header.column.toggleSorting(sorted === 'asc', false)}
        className="-mx-2 inline-flex h-8 items-center gap-1 rounded-md px-2 font-medium hover:bg-muted focus-visible:ring-2 focus-visible:ring-ring focus-visible:outline-none"
      >
        {label}
        <span aria-hidden className="text-muted-foreground">
          {sorted === 'asc' ? <ArrowUpIcon className="size-3.5" /> : sorted === 'desc' ? <ArrowDownIcon className="size-3.5" /> : <ChevronsUpDownIcon className="size-3.5" />}
        </span>
      </button>
    </TableHead>
  )
}

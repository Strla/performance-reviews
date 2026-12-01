import { zodResolver } from '@hookform/resolvers/zod'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { createFileRoute, Link } from '@tanstack/react-router'
import { Building2Icon, EllipsisIcon, PencilIcon, PlusIcon, Trash2Icon } from 'lucide-react'
import { useRef, useState } from 'react'
import { Controller, useForm } from 'react-hook-form'
import { useTranslation } from 'react-i18next'
import { z } from 'zod'
import { addDepartment, deleteDepartment, getListDepartmentsQueryKey, renameDepartment } from '@/api/gen/departments/departments.ts'
import { DepartmentChange, type DepartmentOutput } from '@/api/gen/model'
import { getListPeopleQueryKey } from '@/api/gen/people/people.ts'
import { FormError, FormField, FormLabel } from '@/components/form-field'
import {
  AlertDialog,
  AlertDialogAction,
  AlertDialogCancel,
  AlertDialogContent,
  AlertDialogDescription,
  AlertDialogFooter,
  AlertDialogHeader,
  AlertDialogTitle,
} from '@/components/ui/alert-dialog'
import { Button } from '@/components/ui/button'
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from '@/components/ui/dialog'
import { DropdownMenu, DropdownMenuContent, DropdownMenuItem, DropdownMenuTrigger } from '@/components/ui/dropdown-menu'
import { Empty, EmptyDescription, EmptyHeader, EmptyMedia, EmptyTitle } from '@/components/ui/empty'
import { Input } from '@/components/ui/input'
import { Item, ItemActions, ItemContent, ItemDescription, ItemMedia, ItemTitle } from '@/components/ui/item'
import { errorMessage } from '@/lib/errors'
import { departmentsQueryOptions, nameCollator, problemCode } from '@/lib/people'
import { pageTitle } from '@/lib/title'

export const Route = createFileRoute('/_authenticated/_shell/admin/departments')({
  head: pageTitle('departments.title'),
  loader: ({ context }) => context.queryClient.query(departmentsQueryOptions),
  component: DepartmentsPage,
})

// The contract's rules for a name, after trimming spaces as the server does.
const DepartmentForm = z.object({ name: z.string().trim().pipe(DepartmentChange.shape.name) })

// What a refused department change tells the person, on the name field.
function departmentProblem(t: (key: 'departments.taken') => string, error: unknown, fallback: string) {
  return problemCode(error) === 'department-taken' ? t('departments.taken') : fallback
}

type DialogState = { department: DepartmentOutput; kind: 'rename' | 'delete'; id: number }

function DepartmentsPage() {
  const { t } = useTranslation()
  const queryClient = useQueryClient()
  const { data: departments = [] } = useQuery(departmentsQueryOptions)
  const [dialog, setDialog] = useState<DialogState | null>(null)
  const [announcement, setAnnouncement] = useState<{ text: string; id: number } | null>(null)
  const counter = useRef(0)
  const nameInput = useRef<HTMLInputElement>(null)
  const announce = (text: string) => setAnnouncement({ text, id: ++counter.current })

  const form = useForm({ resolver: zodResolver(DepartmentForm), defaultValues: { name: '' } })
  const add = useMutation({
    mutationFn: ({ name }: z.output<typeof DepartmentForm>) => addDepartment({ name }),
    onSuccess: async (added) => {
      await queryClient.invalidateQueries({ queryKey: getListDepartmentsQueryKey() })
      form.reset()
      announce(t('departments.added', { name: added.name }))
    },
    onError: (error) => form.setError('name', { message: departmentProblem(t, error, errorMessage(t, error)) }, { shouldFocus: true }),
  })

  const sorted = [...departments].sort((a, b) => nameCollator.compare(a.name, b.name))

  return (
    <div className="flex max-w-2xl flex-col gap-6">
      <div className="flex flex-col gap-1">
        <h1 className="text-lg font-semibold">{t('departments.title')}</h1>
        <p className="text-sm text-muted-foreground">{t('departments.description')}</p>
      </div>

      <form
        noValidate
        onSubmit={form.handleSubmit((values) => !add.isPending && add.mutate(values))}
        className="flex flex-wrap items-start gap-3"
      >
        <Controller
          name="name"
          control={form.control}
          render={({ field, fieldState }) => (
            <FormField name="name" invalid={fieldState.invalid} touched={fieldState.isTouched} dirty={fieldState.isDirty} className="min-w-56 flex-1">
              <FormLabel>{t('departments.name')}</FormLabel>
              <Input {...field} ref={nameInput} autoComplete="off" />
              <FormError match={fieldState.invalid}>{fieldState.error?.message}</FormError>
            </FormField>
          )}
        />
        <Button type="submit" className="mt-7" disabled={add.isPending} focusableWhenDisabled>
          <PlusIcon aria-hidden />
          {t('departments.add')}
        </Button>
      </form>

      {sorted.length === 0 ? (
        <Empty className="border">
          <EmptyHeader>
            <EmptyMedia variant="icon">
              <Building2Icon aria-hidden />
            </EmptyMedia>
            <EmptyTitle>{t('departments.emptyTitle')}</EmptyTitle>
            <EmptyDescription>{t('departments.emptyBody')}</EmptyDescription>
          </EmptyHeader>
        </Empty>
      ) : (
        <ul aria-label={t('departments.list')} className="divide-y rounded-lg border">
          {sorted.map((department) => (
            <li key={department.id}>
              <Item>
                <ItemMedia variant="icon">
                  <Building2Icon aria-hidden />
                </ItemMedia>
                <ItemContent>
                  <ItemTitle className="min-w-0 wrap-anywhere">{department.name}</ItemTitle>
                  <ItemDescription>
                    <Link to="/people" search={{ department: department.id }} className="text-link underline-offset-4 hover:underline">
                      {t('departments.people', { count: department.peopleCount })}
                    </Link>
                  </ItemDescription>
                </ItemContent>
                <ItemActions>
                  <DropdownMenu>
                    <DropdownMenuTrigger render={<Button variant="ghost" size="icon-sm" aria-label={t('departments.actions', { name: department.name })} />}>
                      <EllipsisIcon aria-hidden />
                    </DropdownMenuTrigger>
                    <DropdownMenuContent align="end">
                      <DropdownMenuItem onClick={() => setDialog({ department, kind: 'rename', id: ++counter.current })}>
                        <PencilIcon aria-hidden />
                        {t('departments.rename')}
                      </DropdownMenuItem>
                      <DropdownMenuItem variant="destructive" onClick={() => setDialog({ department, kind: 'delete', id: ++counter.current })}>
                        <Trash2Icon aria-hidden />
                        {t('departments.delete')}
                      </DropdownMenuItem>
                    </DropdownMenuContent>
                  </DropdownMenu>
                </ItemActions>
              </Item>
            </li>
          ))}
        </ul>
      )}

      <p role="status" className="sr-only">
        {announcement && <span key={announcement.id}>{announcement.text}</span>}
      </p>

      {dialog?.kind === 'rename' && (
        <RenameDialog
          key={dialog.id}
          department={dialog.department}
          onClose={(renamed) => {
            setDialog(null)
            if (renamed) announce(t('departments.renamed', { name: renamed.name }))
          }}
        />
      )}
      {dialog?.kind === 'delete' && (
        <DeleteDialog
          key={dialog.id}
          department={dialog.department}
          // The deleted department's row and menu are gone; the name field is where to go on from.
          focusAfterDelete={() => nameInput.current}
          onClose={(deleted) => {
            setDialog(null)
            if (deleted) announce(t('departments.deleted', { name: dialog.department.name }))
          }}
        />
      )}
    </div>
  )
}

function RenameDialog({ department, onClose }: { department: DepartmentOutput; onClose: (renamed?: DepartmentOutput) => void }) {
  const { t } = useTranslation()
  const queryClient = useQueryClient()
  const form = useForm({ resolver: zodResolver(DepartmentForm), defaultValues: { name: department.name } })
  const mutation = useMutation({
    mutationFn: ({ name }: z.output<typeof DepartmentForm>) => renameDepartment(department.id, { name }),
    onSuccess: async (renamed) => {
      await queryClient.invalidateQueries({ queryKey: getListDepartmentsQueryKey() })
      onClose(renamed)
    },
    onError: (error) => form.setError('name', { message: departmentProblem(t, error, errorMessage(t, error)) }, { shouldFocus: true }),
  })

  return (
    <Dialog open onOpenChange={(next) => !next && !mutation.isPending && onClose()}>
      <DialogContent>
        <form noValidate onSubmit={form.handleSubmit((values) => !mutation.isPending && mutation.mutate(values))} className="flex flex-col gap-4">
          <DialogHeader>
            <DialogTitle>{t('departments.renameTitle')}</DialogTitle>
            <DialogDescription>{t('departments.renameDescription')}</DialogDescription>
          </DialogHeader>
          <Controller
            name="name"
            control={form.control}
            render={({ field, fieldState }) => (
              <FormField name="name" invalid={fieldState.invalid} touched={fieldState.isTouched} dirty={fieldState.isDirty}>
                <FormLabel>{t('departments.name')}</FormLabel>
                <Input {...field} autoComplete="off" />
                <FormError match={fieldState.invalid}>{fieldState.error?.message}</FormError>
              </FormField>
            )}
          />
          <DialogFooter>
            <Button type="button" variant="outline" onClick={() => onClose()} disabled={mutation.isPending}>
              {t('departments.cancel')}
            </Button>
            <Button type="submit" disabled={mutation.isPending} focusableWhenDisabled>
              {t('departments.save')}
            </Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  )
}

function DeleteDialog({
  department,
  focusAfterDelete,
  onClose,
}: {
  department: DepartmentOutput
  focusAfterDelete: () => HTMLElement | null
  onClose: (deleted?: boolean) => void
}) {
  const { t } = useTranslation()
  const queryClient = useQueryClient()
  const deleted = useRef(false)
  const mutation = useMutation({
    mutationFn: () => deleteDepartment(department.id),
    onSuccess: async () => {
      deleted.current = true
      await Promise.all([
        queryClient.invalidateQueries({ queryKey: getListDepartmentsQueryKey() }),
        queryClient.invalidateQueries({ queryKey: getListPeopleQueryKey() }),
      ])
      onClose(true)
    },
  })

  return (
    <AlertDialog open onOpenChange={(next) => !next && !mutation.isPending && onClose()}>
      <AlertDialogContent finalFocus={() => (deleted.current ? focusAfterDelete() : null)}>
        <AlertDialogHeader>
          <AlertDialogTitle className="wrap-anywhere">{t('departments.deleteTitle', { name: department.name })}</AlertDialogTitle>
          <AlertDialogDescription>{t('departments.deleteBody', { count: department.peopleCount })}</AlertDialogDescription>
        </AlertDialogHeader>
        {mutation.isError && (
          <p role="alert" className="text-sm text-destructive">
            {errorMessage(t, mutation.error)}
          </p>
        )}
        <AlertDialogFooter>
          <AlertDialogCancel disabled={mutation.isPending}>{t('departments.cancel')}</AlertDialogCancel>
          <AlertDialogAction variant="destructive" onClick={() => mutation.mutate()} disabled={mutation.isPending} focusableWhenDisabled>
            {t('departments.deleteConfirm')}
          </AlertDialogAction>
        </AlertDialogFooter>
      </AlertDialogContent>
    </AlertDialog>
  )
}

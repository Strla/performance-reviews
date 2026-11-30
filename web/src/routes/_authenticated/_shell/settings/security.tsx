import { zodResolver } from '@hookform/resolvers/zod'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { createFileRoute } from '@tanstack/react-router'
import { EllipsisIcon, KeyRoundIcon, PencilIcon, PlusIcon, Trash2Icon } from 'lucide-react'
import type { TFunction } from 'i18next'
import { useRef, useState, type RefObject } from 'react'
import { Controller, useForm } from 'react-hook-form'
import { useTranslation } from 'react-i18next'
import { z } from 'zod'
import { deletePasskey, getListPasskeysQueryKey, getListPasskeysQueryOptions, renamePasskey } from '@/api/gen/passkeys/passkeys.ts'
import type { PasskeyOutput } from '@/api/gen/model'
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
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from '@/components/ui/dialog'
import { DropdownMenu, DropdownMenuContent, DropdownMenuItem, DropdownMenuTrigger } from '@/components/ui/dropdown-menu'
import { Empty, EmptyDescription, EmptyHeader, EmptyMedia, EmptyTitle } from '@/components/ui/empty'
import { Input } from '@/components/ui/input'
import { Item, ItemActions, ItemContent, ItemDescription, ItemMedia, ItemTitle } from '@/components/ui/item'
import { errorMessage } from '@/lib/errors'
import { daysFromToday, maxPasskeys, passkeysSupported } from '@/lib/passkeys'
import { pageTitle } from '@/lib/title'
import { useAddPasskey } from '@/lib/use-add-passkey'

const passkeysQuery = getListPasskeysQueryOptions()

export const Route = createFileRoute('/_authenticated/_shell/settings/security')({
  head: pageTitle('passkeys.security.title'),
  loader: ({ context }) => context.queryClient.ensureQueryData(passkeysQuery),
  component: SecurityPage,
})

// What the screen reader hears after a change that moves nothing on screen into focus.
type Announcement = { key: 'added' | 'renamed' | 'deleted'; name: string }

// A dialog's passkey, and whether it is open: the passkey stays while the dialog animates closed. Each opening
// gets a new `id`, so the dialog starts afresh, without the last opening's input or error.
type DialogState = { passkey: PasskeyOutput; open: boolean; id: number }

function SecurityPage() {
  const { t } = useTranslation()
  const { data: passkeys = [] } = useQuery(passkeysQuery)
  const add = useAddPasskey()
  const addButton = useRef<HTMLButtonElement>(null)
  const openings = useRef(0)
  const [renaming, setRenaming] = useState<DialogState | null>(null)
  const [deleting, setDeleting] = useState<DialogState | null>(null)
  const [announcement, setAnnouncement] = useState<Announcement | null>(null)

  const full = passkeys.length >= maxPasskeys
  const addPasskey = () => add.mutate(undefined, { onSuccess: ({ name }) => setAnnouncement({ key: 'added', name }) })

  return (
    <div className="flex max-w-2xl flex-col gap-6">
      <h1 className="text-lg font-semibold">{t('passkeys.security.title')}</h1>

      <section aria-labelledby="passkeys-heading" className="flex flex-col gap-4">
        <div className="flex flex-wrap items-start justify-between gap-3">
          <div className="flex flex-col gap-1">
            <h2 id="passkeys-heading" className="text-base font-medium">
              {t('passkeys.security.passkeysTitle')}
            </h2>
            <p className="text-sm text-muted-foreground">{t('passkeys.security.passkeysBody')}</p>
          </div>
          {passkeysSupported() && (
            <Button ref={addButton} variant="outline" onClick={addPasskey} disabled={add.isPending || full} focusableWhenDisabled>
              <PlusIcon aria-hidden />
              {t('passkeys.security.add')}
            </Button>
          )}
        </div>

        {!passkeysSupported() && <p className="text-sm text-muted-foreground">{t('passkeys.security.unsupported')}</p>}
        {full && <p className="text-sm text-muted-foreground">{t('passkeys.errors.tooMany', { count: maxPasskeys })}</p>}
        {add.problem && (
          <p role="alert" className="text-sm text-destructive">
            {add.problem}
          </p>
        )}

        {passkeys.length === 0 ? (
          <Empty className="border">
            <EmptyHeader>
              <EmptyMedia variant="icon">
                <KeyRoundIcon aria-hidden />
              </EmptyMedia>
              <EmptyTitle>{t('passkeys.security.emptyTitle')}</EmptyTitle>
              <EmptyDescription>{t('passkeys.security.emptyBody')}</EmptyDescription>
            </EmptyHeader>
          </Empty>
        ) : (
          <ul aria-labelledby="passkeys-heading" className="divide-y rounded-lg border">
            {passkeys.map((passkey) => (
              <li key={passkey.id}>
                <PasskeyRow
                  passkey={passkey}
                  onRename={() => setRenaming({ passkey, open: true, id: ++openings.current })}
                  onDelete={() => setDeleting({ passkey, open: true, id: ++openings.current })}
                />
              </li>
            ))}
          </ul>
        )}

        <p role="status" className="sr-only">
          {announcement && t(`passkeys.security.${announcement.key}`, { name: announcement.name })}
        </p>
      </section>

      {renaming && (
        <RenameDialog
          key={renaming.id}
          passkey={renaming.passkey}
          open={renaming.open}
          onClose={(renamed) => {
            setRenaming({ ...renaming, open: false })
            if (renamed) setAnnouncement({ key: 'renamed', name: renamed.name })
          }}
        />
      )}
      {deleting && (
        <DeleteDialog
          key={deleting.id}
          passkey={deleting.passkey}
          last={passkeys.length === 1}
          open={deleting.open}
          // A deleted passkey's row and menu are gone; the Add button is the nearest thing to go back to.
          focusAfterDelete={addButton}
          onClose={(deleted) => {
            setDeleting({ ...deleting, open: false })
            if (deleted) setAnnouncement({ key: 'deleted', name: deleting.passkey.name })
          }}
        />
      )}
    </div>
  )
}

function PasskeyRow({ passkey, onRename, onDelete }: { passkey: PasskeyOutput; onRename: () => void; onDelete: () => void }) {
  const { t } = useTranslation()

  return (
    <Item>
      <ItemMedia variant="icon">
        <KeyRoundIcon aria-hidden />
      </ItemMedia>
      <ItemContent>
        <ItemTitle>{passkey.name}</ItemTitle>
        {/* The dates wrap rather than end in "…" on a phone. */}
        <ItemDescription className="line-clamp-none">
          {t('passkeys.security.created', { date: new Date(passkey.createdAt) })} · {lastUsed(t, passkey.lastUsedAt)}
        </ItemDescription>
      </ItemContent>
      <ItemActions>
        <Badge variant="inactive">{passkey.synced ? t('passkeys.security.synced') : t('passkeys.security.deviceOnly')}</Badge>
        <DropdownMenu>
          <DropdownMenuTrigger render={<Button variant="ghost" size="icon-sm" aria-label={t('passkeys.security.actions', { name: passkey.name })} />}>
            <EllipsisIcon aria-hidden />
          </DropdownMenuTrigger>
          <DropdownMenuContent align="end">
            <DropdownMenuItem onClick={onRename}>
              <PencilIcon aria-hidden />
              {t('passkeys.security.rename')}
            </DropdownMenuItem>
            <DropdownMenuItem variant="destructive" onClick={onDelete}>
              <Trash2Icon aria-hidden />
              {t('passkeys.security.delete')}
            </DropdownMenuItem>
          </DropdownMenuContent>
        </DropdownMenu>
      </ItemActions>
    </Item>
  )
}

// "Last used today", "Last used 3 days ago", or the date once it is a week or more ago.
function lastUsed(t: TFunction, lastUsedAt: string | undefined) {
  if (!lastUsedAt) {
    return t('passkeys.security.neverUsed')
  }

  const date = new Date(lastUsedAt)
  const days = daysFromToday(date)
  return days > -7 ? t('passkeys.security.lastUsedRecently', { days: Math.min(days, 0) }) : t('passkeys.security.lastUsedOn', { date })
}

const RenameForm = z.object({ name: z.string().trim().min(1).max(100) })

function RenameDialog({ passkey, open, onClose }: { passkey: PasskeyOutput; open: boolean; onClose: (renamed?: PasskeyOutput) => void }) {
  const { t } = useTranslation()
  const queryClient = useQueryClient()
  const form = useForm({ resolver: zodResolver(RenameForm), defaultValues: { name: passkey.name } })
  const mutation = useMutation({
    mutationFn: ({ name }: z.output<typeof RenameForm>) => renamePasskey(passkey.id, { name }),
    onSuccess: async (renamed) => {
      await queryClient.invalidateQueries({ queryKey: getListPasskeysQueryKey() })
      onClose(renamed)
    },
  })

  return (
    <Dialog open={open} onOpenChange={(next) => !next && !mutation.isPending && onClose()}>
      <DialogContent>
        <form
          noValidate
          onSubmit={form.handleSubmit((values) => !mutation.isPending && mutation.mutate(values))}
          className="flex flex-col gap-4"
        >
          <DialogHeader>
            <DialogTitle>{t('passkeys.rename.title')}</DialogTitle>
            <DialogDescription>{t('passkeys.rename.description')}</DialogDescription>
          </DialogHeader>
          <Controller
            name="name"
            control={form.control}
            render={({ field, fieldState }) => (
              <FormField name="name" invalid={fieldState.invalid} touched={fieldState.isTouched} dirty={fieldState.isDirty}>
                <FormLabel>{t('passkeys.rename.label')}</FormLabel>
                <Input {...field} autoComplete="off" />
                <FormError match={fieldState.invalid}>{fieldState.error?.message}</FormError>
              </FormField>
            )}
          />
          {mutation.isError && (
            <p role="alert" className="text-sm text-destructive">
              {errorMessage(t, mutation.error)}
            </p>
          )}
          <DialogFooter>
            <Button type="button" variant="outline" onClick={() => onClose()}>
              {t('passkeys.rename.cancel')}
            </Button>
            <Button type="submit" disabled={mutation.isPending} focusableWhenDisabled>
              {t('passkeys.rename.save')}
            </Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  )
}

function DeleteDialog({
  passkey,
  last,
  open,
  focusAfterDelete,
  onClose,
}: {
  passkey: PasskeyOutput
  last: boolean
  open: boolean
  focusAfterDelete: RefObject<HTMLElement | null>
  onClose: (deleted?: boolean) => void
}) {
  const { t } = useTranslation()
  const queryClient = useQueryClient()
  const mutation = useMutation({
    mutationFn: () => deletePasskey(passkey.id),
    onSuccess: async () => {
      queryClient.setQueryData<PasskeyOutput[]>(getListPasskeysQueryKey(), (list) => list?.filter(({ id }) => id !== passkey.id))
      onClose(true)
      await queryClient.invalidateQueries({ queryKey: getListPasskeysQueryKey() })
    },
  })

  return (
    // While the delete runs, Escape and Cancel do nothing: the dialog closes once the answer is in.
    <AlertDialog open={open} onOpenChange={(next) => !next && !mutation.isPending && onClose()}>
      <AlertDialogContent finalFocus={() => (mutation.isSuccess ? focusAfterDelete.current : null)}>
        <AlertDialogHeader>
          <AlertDialogTitle>{t('passkeys.delete.title', { name: passkey.name })}</AlertDialogTitle>
          <AlertDialogDescription>{t('passkeys.delete.body')}</AlertDialogDescription>
          {last && <p className="text-sm font-medium text-warning-subtle-foreground">{t('passkeys.delete.lastWarning')}</p>}
        </AlertDialogHeader>
        {mutation.isError && (
          <p role="alert" className="text-sm text-destructive">
            {errorMessage(t, mutation.error)}
          </p>
        )}
        <AlertDialogFooter>
          <AlertDialogCancel disabled={mutation.isPending}>{t('passkeys.delete.cancel')}</AlertDialogCancel>
          <AlertDialogAction variant="destructive" onClick={() => mutation.mutate()} disabled={mutation.isPending} focusableWhenDisabled>
            {t('passkeys.delete.confirm')}
          </AlertDialogAction>
        </AlertDialogFooter>
      </AlertDialogContent>
    </AlertDialog>
  )
}

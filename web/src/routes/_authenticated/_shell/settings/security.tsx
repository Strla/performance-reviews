import { zodResolver } from '@hookform/resolvers/zod'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { createFileRoute, Link } from '@tanstack/react-router'
import { EllipsisIcon, KeyRoundIcon, LogOutIcon, PencilIcon, PlusIcon, Trash2Icon } from 'lucide-react'
import type { TFunction } from 'i18next'
import { useRef, useState } from 'react'
import { Controller, useForm } from 'react-hook-form'
import { useTranslation } from 'react-i18next'
import { z } from 'zod'
import { signOutOtherSessions } from '@/api/gen/me/me.ts'
import { deletePasskey, getListPasskeysQueryKey, getListPasskeysQueryOptions, renamePasskey } from '@/api/gen/passkeys/passkeys.ts'
import { PasskeyChange, type PasskeyOutput } from '@/api/gen/model'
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
import { Button, buttonVariants } from '@/components/ui/button'
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from '@/components/ui/dialog'
import { DropdownMenu, DropdownMenuContent, DropdownMenuItem, DropdownMenuTrigger } from '@/components/ui/dropdown-menu'
import { Empty, EmptyDescription, EmptyHeader, EmptyMedia, EmptyTitle } from '@/components/ui/empty'
import { Input } from '@/components/ui/input'
import { Item, ItemActions, ItemContent, ItemDescription, ItemMedia, ItemTitle } from '@/components/ui/item'
import { errorMessage, needsSignInAgain } from '@/lib/errors'
import { daysFromToday, maxPasskeys, passkeysSupported } from '@/lib/passkeys'
import { pageTitle } from '@/lib/title'
import { useAddPasskey } from '@/lib/use-add-passkey'

const passkeysQuery = getListPasskeysQueryOptions()

export const Route = createFileRoute('/_authenticated/_shell/settings/security')({
  head: pageTitle('passkeys.security.title'),
  loader: ({ context }) => context.queryClient.query({ ...passkeysQuery, staleTime: 'static' }),
  component: SecurityPage,
})

// What the screen reader hears after a change that moves nothing on screen into focus. Each announcement gets a
// new `id`, so the same words, as after renaming twice to the same name, are read again.
type Announcement = { text: string; id: number }

// A dialog's passkey, and whether it is open: the passkey stays while the dialog animates closed. Each opening
// gets a new `id`, so the dialog starts afresh, without the last opening's input or error.
type DialogState = { passkey: PasskeyOutput; open: boolean; id: number }

function SecurityPage() {
  const { t } = useTranslation()
  const { data: passkeys = [] } = useQuery(passkeysQuery)
  const add = useAddPasskey()
  const addButton = useRef<HTMLButtonElement>(null)
  const passkeysHeading = useRef<HTMLHeadingElement>(null)
  const openings = useRef(0)
  const [renaming, setRenaming] = useState<DialogState | null>(null)
  const [deleting, setDeleting] = useState<DialogState | null>(null)
  const [announcement, setAnnouncement] = useState<Announcement | null>(null)
  const announce = (text: string) => setAnnouncement({ text, id: ++openings.current })

  const full = passkeys.length >= maxPasskeys
  const addPasskey = () => add.mutate(undefined, { onSuccess: ({ name }) => announce(t('passkeys.security.added', { name })) })
  // A dialog closes only the opening it belongs to, also when its answer arrives after another one opened.
  const closeIn = (id: number) => (current: DialogState | null) => (current?.id === id ? { ...current, open: false } : current)

  return (
    <div className="flex max-w-2xl flex-col gap-6">
      <h1 className="text-lg font-semibold">{t('passkeys.security.title')}</h1>

      <section aria-labelledby="passkeys-heading" className="flex flex-col gap-4">
        <div className="flex flex-wrap items-start justify-between gap-3">
          <div className="flex flex-col gap-1">
            <h2 id="passkeys-heading" ref={passkeysHeading} tabIndex={-1} className="text-base font-medium outline-none">
              {t('passkeys.security.passkeysTitle')}
            </h2>
            <p className="text-sm text-muted-foreground">{t('passkeys.security.passkeysBody')}</p>
          </div>
          {passkeysSupported() && (
            <Button
              ref={addButton}
              variant="outline"
              onClick={addPasskey}
              disabled={add.isPending || full}
              focusableWhenDisabled
              aria-describedby={full ? 'passkeys-limit' : undefined}
            >
              <PlusIcon aria-hidden />
              {t('passkeys.security.add')}
            </Button>
          )}
        </div>

        {!passkeysSupported() && <p className="text-sm text-muted-foreground">{t('passkeys.security.unsupported')}</p>}
        {full && (
          <p id="passkeys-limit" className="text-sm text-muted-foreground">
            {t('passkeys.errors.tooMany', { count: maxPasskeys })}
          </p>
        )}
        {add.problem && (
          <p role="alert" className="text-sm text-destructive">
            {add.problem}
          </p>
        )}
        {add.signInAgain && <SignInAgain />}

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
          {announcement && <span key={announcement.id}>{announcement.text}</span>}
        </p>
      </section>

      <OtherDevices />

      {renaming && (
        <RenameDialog
          key={renaming.id}
          passkey={renaming.passkey}
          open={renaming.open}
          onClose={(renamed) => {
            setRenaming(closeIn(renaming.id))
            if (renamed) announce(t('passkeys.security.renamed', { name: renamed.name }))
          }}
        />
      )}
      {deleting && (
        <DeleteDialog
          key={deleting.id}
          passkey={deleting.passkey}
          last={passkeys.length === 1}
          open={deleting.open}
          // A deleted passkey's row and menu are gone; the Add button is the nearest thing to go back to, or the
          // section's heading in a browser without passkeys, which has no Add button.
          focusAfterDelete={() => addButton.current ?? passkeysHeading.current}
          onClose={(deleted) => {
            setDeleting(closeIn(deleting.id))
            if (deleted) announce(t('passkeys.security.deleted', { name: deleting.passkey.name }))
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
        {/* A name without spaces wraps anywhere rather than widen the page. */}
        <ItemTitle className="min-w-0 wrap-anywhere">{passkey.name}</ItemTitle>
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

// The contract's rules for a name, after trimming spaces as the server does.
const RenameForm = z.object({ name: z.string().trim().pipe(PasskeyChange.shape.name) })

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
            <Button type="button" variant="outline" onClick={() => onClose()} disabled={mutation.isPending}>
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
  focusAfterDelete: () => HTMLElement | null
  onClose: (deleted?: boolean) => void
}) {
  const { t } = useTranslation()
  const queryClient = useQueryClient()
  // Set before the dialog closes: where focus goes is decided when it has finished closing, and the mutation's
  // own state may not say it succeeded until the list has been fetched again.
  const deleted = useRef(false)
  const mutation = useMutation({
    mutationFn: () => deletePasskey(passkey.id),
    onSuccess: async () => {
      deleted.current = true
      queryClient.setQueryData<PasskeyOutput[]>(getListPasskeysQueryKey(), (list) => list?.filter(({ id }) => id !== passkey.id))
      onClose(true)
      await queryClient.invalidateQueries({ queryKey: getListPasskeysQueryKey() })
    },
  })

  return (
    // While the delete runs, Escape and Cancel do nothing: the dialog closes once the answer is in.
    <AlertDialog open={open} onOpenChange={(next) => !next && !mutation.isPending && onClose()}>
      <AlertDialogContent finalFocus={() => (deleted.current ? focusAfterDelete() : null)}>
        <AlertDialogHeader>
          <AlertDialogTitle className="wrap-anywhere">{t('passkeys.delete.title', { name: passkey.name })}</AlertDialogTitle>
          <AlertDialogDescription>{t('passkeys.delete.body')}</AlertDialogDescription>
          {last && <p className="text-sm font-medium text-warning-subtle-foreground">{t('passkeys.delete.lastWarning')}</p>}
        </AlertDialogHeader>
        {mutation.isError &&
          (needsSignInAgain(mutation.error) ? (
            <SignInAgain />
          ) : (
            <p role="alert" className="text-sm text-destructive">
              {errorMessage(t, mutation.error)}
            </p>
          ))}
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

// Signing out everywhere but here, as after losing a device whose passkey cannot be deleted from it.
function OtherDevices() {
  const { t } = useTranslation()
  const mutation = useMutation({ mutationFn: () => signOutOtherSessions() })

  return (
    <section aria-labelledby="devices-heading" className="flex flex-col gap-3">
      <div className="flex flex-wrap items-start justify-between gap-3">
        <div className="flex flex-col gap-1">
          <h2 id="devices-heading" className="text-base font-medium">
            {t('passkeys.security.devicesTitle')}
          </h2>
          <p className="text-sm text-muted-foreground">{t('passkeys.security.devicesBody')}</p>
        </div>
        <Button variant="outline" onClick={() => mutation.mutate()} disabled={mutation.isPending} focusableWhenDisabled>
          <LogOutIcon aria-hidden />
          {t('passkeys.security.signOutOthers')}
        </Button>
      </div>
      {/* Always there, empty until it has something to say, so screen readers hear what is put in it; when
          empty, its negative margin takes back the section's gap above it. */}
      <p role="status" className="text-sm text-muted-foreground empty:-mt-3">
        {mutation.isSuccess &&
          (mutation.data.ended === 0
            ? t('passkeys.security.noOtherDevices')
            : t('passkeys.security.signedOutOthers', { count: mutation.data.ended }))}
      </p>
      {mutation.isError && (
        <p role="alert" className="text-sm text-destructive">
          {errorMessage(t, mutation.error)}
        </p>
      )}
    </section>
  )
}

// Says that changing passkeys needs a recent sign-in, with a link that signs in again and comes back here.
function SignInAgain() {
  const { t } = useTranslation()

  return (
    <div role="alert" className="flex flex-col items-start gap-2 text-sm">
      <p className="text-destructive">{t('passkeys.security.signInAgain')}</p>
      <Link to="/sign-in" search={{ again: true, redirect: '/settings/security' }} className={buttonVariants({ variant: 'outline', size: 'sm' })}>
        {t('passkeys.security.signInAgainButton')}
      </Link>
    </div>
  )
}

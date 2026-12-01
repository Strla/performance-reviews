import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { useState } from 'react'
import { useTranslation } from 'react-i18next'
import { getListDepartmentsQueryKey } from '@/api/gen/departments/departments.ts'
import type { PersonOutput } from '@/api/gen/model'
import { deactivatePerson, getListPeopleQueryKey, reactivatePerson } from '@/api/gen/people/people.ts'
import { FormDescription, FormError, FormField, FormLabel } from '@/components/form-field'
import { PersonPicker } from '@/components/person-picker'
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
import { directReports, peopleBelow, peopleQueryOptions, personProblem } from '@/lib/people'

// Asks before deactivating a person. Their active direct reports need a new manager: the person's own by default,
// or one of the reports, who then takes over the team. Someone further down cannot, as that would make a loop.
export function DeactivateDialog({ person, open, onClose }: { person: PersonOutput; open: boolean; onClose: (done?: boolean) => void }) {
  const { t } = useTranslation()
  const queryClient = useQueryClient()
  const { data: people = [] } = useQuery(peopleQueryOptions)
  const [successor, setSuccessor] = useState(person.managerId ?? '')
  const [missing, setMissing] = useState(false)
  const mutation = useMutation({
    mutationFn: () => deactivatePerson(person.id, successor ? { reportsMoveTo: successor } : {}),
    onSuccess: async () => {
      await Promise.all([
        queryClient.invalidateQueries({ queryKey: getListPeopleQueryKey() }),
        queryClient.invalidateQueries({ queryKey: getListDepartmentsQueryKey() }),
      ])
      onClose(true)
    },
  })

  const reports = directReports(people, person.id).filter(({ status }) => status === 'active')
  const reportIds = new Set(reports.map(({ id }) => id))
  const below = peopleBelow(people, person.id)
  const candidates = people.filter(({ id, status }) => status === 'active' && id !== person.id && (!below.has(id) || reportIds.has(id)))
  // Leaving the field empty sends no successor, which the server reads as the person's own manager; so it means "no
  // one" only for someone who has no manager.
  const successorRequired = reports.length > 0 && person.managerId !== undefined

  const confirm = () => {
    if (successorRequired && !successor) {
      setMissing(true)
      return
    }
    mutation.mutate()
  }

  return (
    <AlertDialog open={open} onOpenChange={(next) => !next && !mutation.isPending && onClose()}>
      <AlertDialogContent>
        <AlertDialogHeader>
          <AlertDialogTitle className="wrap-anywhere">{t('people.deactivate.title', { name: person.name })}</AlertDialogTitle>
          <AlertDialogDescription>
            {t('people.deactivate.description')} {person.role === 'admin' && t('people.deactivate.admin')}
          </AlertDialogDescription>
        </AlertDialogHeader>
        {reports.length > 0 && (
          <FormField name="successor" invalid={missing}>
            <FormLabel>{t('people.deactivate.moveReports', { count: reports.length })}</FormLabel>
            <PersonPicker
              people={candidates}
              value={successor}
              onChange={(id) => {
                setSuccessor(id)
                setMissing(false)
              }}
              placeholder={t('people.form.managerPlaceholder')}
              nobodyFound={t('people.form.nobodyFound')}
            />
            {!successorRequired && <FormDescription>{t('people.deactivate.moveReportsHint')}</FormDescription>}
            <FormError match={missing}>{t('people.deactivate.successorRequired')}</FormError>
          </FormField>
        )}
        {mutation.isError && (
          <p role="alert" className="text-sm text-destructive">
            {personProblem(t, mutation.error).message}
          </p>
        )}
        <AlertDialogFooter>
          <AlertDialogCancel disabled={mutation.isPending}>{t('people.deactivate.cancel')}</AlertDialogCancel>
          <AlertDialogAction variant="destructive" onClick={confirm} disabled={mutation.isPending} focusableWhenDisabled>
            {t('people.deactivate.confirm')}
          </AlertDialogAction>
        </AlertDialogFooter>
      </AlertDialogContent>
    </AlertDialog>
  )
}

// Asks before reactivating a person, who comes back as a member.
export function ReactivateDialog({ person, open, onClose }: { person: PersonOutput; open: boolean; onClose: (done?: boolean) => void }) {
  const { t } = useTranslation()
  const queryClient = useQueryClient()
  const mutation = useMutation({
    mutationFn: () => reactivatePerson(person.id),
    onSuccess: async () => {
      await Promise.all([
        queryClient.invalidateQueries({ queryKey: getListPeopleQueryKey() }),
        queryClient.invalidateQueries({ queryKey: getListDepartmentsQueryKey() }),
      ])
      onClose(true)
    },
  })

  return (
    <AlertDialog open={open} onOpenChange={(next) => !next && !mutation.isPending && onClose()}>
      <AlertDialogContent>
        <AlertDialogHeader>
          <AlertDialogTitle className="wrap-anywhere">{t('people.reactivate.title', { name: person.name })}</AlertDialogTitle>
          <AlertDialogDescription>{t('people.reactivate.description')}</AlertDialogDescription>
        </AlertDialogHeader>
        {mutation.isError && (
          <p role="alert" className="text-sm text-destructive">
            {personProblem(t, mutation.error).message}
          </p>
        )}
        <AlertDialogFooter>
          <AlertDialogCancel disabled={mutation.isPending}>{t('people.reactivate.cancel')}</AlertDialogCancel>
          <AlertDialogAction onClick={() => mutation.mutate()} disabled={mutation.isPending} focusableWhenDisabled>
            {t('people.reactivate.confirm')}
          </AlertDialogAction>
        </AlertDialogFooter>
      </AlertDialogContent>
    </AlertDialog>
  )
}

import { zodResolver } from '@hookform/resolvers/zod'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { useId, useState } from 'react'
import { Controller, useForm } from 'react-hook-form'
import { useTranslation } from 'react-i18next'
import type { z } from 'zod'
import { getListDepartmentsQueryKey } from '@/api/gen/departments/departments.ts'
import type { PersonOutput } from '@/api/gen/model'
import { addPerson, getListPeopleQueryKey, updatePerson } from '@/api/gen/people/people.ts'
import { FormDescription, FormError, FormField, FormLabel } from '@/components/form-field'
import { PersonPicker } from '@/components/person-picker'
import { Button } from '@/components/ui/button'
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from '@/components/ui/dialog'
import { Input } from '@/components/ui/input'
import { NativeSelect, NativeSelectOption } from '@/components/ui/native-select'
import { RadioGroup, RadioGroupItem } from '@/components/ui/radio-group'
import { departmentsQueryOptions, nameCollator, peopleBelow, peopleQueryOptions, PersonForm, personFormValues, personProblem, toPersonChange } from '@/lib/people'
import { meQueryKey } from '@/lib/session'

// Adds a person, or edits one when person is given. The manager can be any active person except the person and
// everyone below them; the server refuses a loop of managers again. onClose gets the saved person.
export function PersonFormDialog({ person, open, onClose }: { person?: PersonOutput; open: boolean; onClose: (saved?: PersonOutput) => void }) {
  const { t } = useTranslation()
  const queryClient = useQueryClient()
  const { data: people = [] } = useQuery(peopleQueryOptions)
  const { data: departments = [] } = useQuery(departmentsQueryOptions)
  const departmentId = useId()
  const roleId = useId()
  const [problem, setProblem] = useState<string | null>(null)
  const form = useForm({ resolver: zodResolver(PersonForm), defaultValues: personFormValues(person) })
  const mutation = useMutation({
    mutationFn: (values: z.output<typeof PersonForm>) => (person ? updatePerson(person.id, toPersonChange(values)) : addPerson(toPersonChange(values))),
    onSuccess: async (saved) => {
      await Promise.all([
        queryClient.invalidateQueries({ queryKey: getListPeopleQueryKey() }),
        queryClient.invalidateQueries({ queryKey: getListDepartmentsQueryKey() }),
        // Admins can edit themselves, and the account menu shows their name and address.
        queryClient.invalidateQueries({ queryKey: meQueryKey }),
      ])
      onClose(saved)
    },
    onError: (error) => {
      const { field, message } = personProblem(t, error)
      if (field) {
        form.setError(field, { message }, { shouldFocus: true })
      } else {
        setProblem(message)
      }
    },
  })

  const below = person ? peopleBelow(people, person.id) : new Set<string>()
  const managers = people.filter(({ id, status }) => status === 'active' && id !== person?.id && !below.has(id))
  const sortedDepartments = [...departments].sort((a, b) => nameCollator.compare(a.name, b.name))

  return (
    <Dialog open={open} onOpenChange={(next) => !next && !mutation.isPending && onClose()}>
      <DialogContent className="sm:max-w-lg">
        <form
          noValidate
          onSubmit={form.handleSubmit((values) => {
            if (mutation.isPending) return
            setProblem(null)
            mutation.mutate(values)
          })}
          className="flex flex-col gap-4"
        >
          <DialogHeader>
            <DialogTitle>{person ? t('people.form.editTitle', { name: person.name }) : t('people.form.addTitle')}</DialogTitle>
            <DialogDescription>{person ? t('people.form.editDescription') : t('people.form.addDescription')}</DialogDescription>
          </DialogHeader>

          <Controller
            name="name"
            control={form.control}
            render={({ field, fieldState }) => (
              <FormField name="name" invalid={fieldState.invalid} touched={fieldState.isTouched} dirty={fieldState.isDirty}>
                <FormLabel>{t('people.form.name')}</FormLabel>
                <Input {...field} autoComplete="off" />
                <FormError match={fieldState.invalid}>{fieldState.error?.message}</FormError>
              </FormField>
            )}
          />
          <Controller
            name="email"
            control={form.control}
            render={({ field, fieldState }) => (
              <FormField name="email" invalid={fieldState.invalid} touched={fieldState.isTouched} dirty={fieldState.isDirty}>
                <FormLabel>{t('people.form.email')}</FormLabel>
                {/* A text field with the email keyboard: Chromium would turn an international domain typed in an
                    <input type="email"> into its ASCII form. */}
                <Input {...field} type="text" inputMode="email" autoCapitalize="none" autoCorrect="off" autoComplete="off" spellCheck={false} />
                {person && <FormDescription>{t('people.form.emailChange')}</FormDescription>}
                <FormError match={fieldState.invalid}>{fieldState.error?.message}</FormError>
              </FormField>
            )}
          />
          <Controller
            name="title"
            control={form.control}
            render={({ field, fieldState }) => (
              <FormField name="title" invalid={fieldState.invalid} touched={fieldState.isTouched} dirty={fieldState.isDirty}>
                <FormLabel>{t('people.form.title')}</FormLabel>
                <Input {...field} autoComplete="off" />
                <FormError match={fieldState.invalid}>{fieldState.error?.message}</FormError>
              </FormField>
            )}
          />
          <Controller
            name="departmentId"
            control={form.control}
            render={({ field }) => (
              <div className="flex flex-col gap-2">
                <label htmlFor={departmentId} className="w-fit text-sm leading-snug font-medium">
                  {t('people.form.department')}
                </label>
                <NativeSelect id={departmentId} className="w-full" {...field}>
                  <NativeSelectOption value="">{t('people.form.noDepartment')}</NativeSelectOption>
                  {sortedDepartments.map((department) => (
                    <NativeSelectOption key={department.id} value={department.id}>
                      {department.name}
                    </NativeSelectOption>
                  ))}
                </NativeSelect>
              </div>
            )}
          />
          <Controller
            name="managerId"
            control={form.control}
            render={({ field, fieldState }) => (
              <FormField name="managerId" invalid={fieldState.invalid}>
                <FormLabel>{t('people.form.manager')}</FormLabel>
                <PersonPicker
                  people={managers}
                  value={field.value}
                  onChange={field.onChange}
                  placeholder={t('people.form.managerPlaceholder')}
                  nobodyFound={t('people.form.nobodyFound')}
                />
                <FormDescription>{t('people.form.managerHint')}</FormDescription>
                <FormError match={fieldState.invalid}>{fieldState.error?.message}</FormError>
              </FormField>
            )}
          />
          <Controller
            name="role"
            control={form.control}
            render={({ field, fieldState }) => (
              <div className="flex flex-col gap-2">
                <span id={roleId} className="text-sm leading-snug font-medium">
                  {t('people.form.role')}
                </span>
                <RadioGroup
                  aria-labelledby={roleId}
                  aria-describedby={fieldState.error ? `${roleId}-error` : undefined}
                  value={field.value}
                  onValueChange={(value) => field.onChange(value)}
                >
                  {(['member', 'admin'] as const).map((role) => (
                    // A label around Base UI's radio names it, as Base UI's docs show; the lint cannot see the
                    // radio inside the component.
                    // oxlint-disable-next-line jsx-a11y/label-has-associated-control
                    <label key={role} className="flex items-start gap-2 text-sm">
                      <RadioGroupItem value={role} className="mt-0.5" />
                      <span className="flex flex-col">
                        <span className="font-medium">{t(`people.form.${role}`)}</span>
                        <span className="text-muted-foreground">{t(`people.form.${role}Hint`)}</span>
                      </span>
                    </label>
                  ))}
                </RadioGroup>
                {fieldState.error && (
                  <p id={`${roleId}-error`} role="alert" className="text-sm text-destructive">
                    {fieldState.error.message}
                  </p>
                )}
              </div>
            )}
          />

          {problem && (
            <p role="alert" className="text-sm text-destructive">
              {problem}
            </p>
          )}
          <DialogFooter>
            <Button type="button" variant="outline" onClick={() => onClose()} disabled={mutation.isPending}>
              {t('people.form.cancel')}
            </Button>
            <Button type="submit" disabled={mutation.isPending} focusableWhenDisabled>
              {person ? t('people.form.save') : t('people.form.add')}
            </Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  )
}

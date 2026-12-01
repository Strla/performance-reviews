import { zodResolver } from '@hookform/resolvers/zod'
import { useMutation, useQueryClient } from '@tanstack/react-query'
import { createFileRoute, redirect, useRouter } from '@tanstack/react-router'
import { useState } from 'react'
import { Controller, useForm } from 'react-hook-form'
import { useTranslation } from 'react-i18next'
import type { z } from 'zod'
import { completeSetup } from '@/api/gen/auth/auth.ts'
import { AuthLayout } from '@/components/auth-layout'
import { FormDescription, FormError, FormField, FormLabel } from '@/components/form-field'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { afterLinkSignIn } from '@/lib/after-sign-in'
import { errorMessage, statusOf } from '@/lib/errors'
import { useLinkToken } from '@/lib/link-token'
import { meQueryOptions, refreshSession } from '@/lib/session'
import { SetupForm } from '@/lib/setup-form'
import { pageTitle } from '@/lib/title'

// The email field is a text field with the email keyboard: Chromium turns an international domain typed in
// an <input type="email"> into its ASCII form (ana@xn--bcher-kva.de), which the person never typed.
const fields = [
  { name: 'organizationName', inputMode: 'text', autoComplete: 'organization' },
  { name: 'name', inputMode: 'text', autoComplete: 'name' },
  { name: 'email', inputMode: 'email', autoComplete: 'email' },
] as const

export const Route = createFileRoute('/setup')({
  head: pageTitle('setup.pageTitle'),
  beforeLoad: async ({ context }) => {
    const me = await context.queryClient.query({ ...meQueryOptions, staleTime: 'static' })
    if (me) {
      throw redirect({ to: '/', replace: true })
    }
  },
  component: function SetupRoute() {
    const token = useLinkToken()
    // A new link opened in the same tab starts over, without the previous link's error.
    return <SetupPage key={token} token={token} />
  },
})

function SetupPage({ token }: { token: string | null }) {
  const { t } = useTranslation()
  const queryClient = useQueryClient()
  const router = useRouter()
  const [sessionNotKept, setSessionNotKept] = useState(false)
  const form = useForm({
    resolver: zodResolver(SetupForm),
    defaultValues: { organizationName: '', name: '', email: '' },
  })
  const mutation = useMutation({
    mutationFn: (values: z.output<typeof SetupForm>) => completeSetup({ ...values, token: token ?? '' }),
    onSuccess: async () => {
      // The answer only sets the session cookie; ask the server who is signed in now.
      const me = await refreshSession(queryClient)
      if (me) {
        void router.navigate({ href: await afterLinkSignIn(queryClient, '/'), replace: true })
      } else {
        setSessionNotKept(true)
      }
    },
  })

  if (!token) {
    return <AuthLayout title={t('setup.missingTitle')} description={t('setup.missingBody')} />
  }

  if (statusOf(mutation.error) === 403) {
    return <AuthLayout announce title={t('setup.invalidTitle')} description={t('setup.invalidBody')} />
  }

  return (
    <AuthLayout title={t('setup.title')} description={t('setup.description')}>
      <form
        noValidate
        // Enter in a field submits the form even while the button only looks disabled; send once.
        onSubmit={form.handleSubmit((values) => !mutation.isPending && mutation.mutate(values))}
        className="flex flex-col gap-5"
      >
        {fields.map(({ name, inputMode, autoComplete }) => (
          <Controller
            key={name}
            name={name}
            control={form.control}
            render={({ field, fieldState }) => (
              <FormField name={name} invalid={fieldState.invalid} touched={fieldState.isTouched} dirty={fieldState.isDirty}>
                <FormLabel>{t(`setup.${name}`)}</FormLabel>
                <Input
                  {...field}
                  type="text"
                  inputMode={inputMode}
                  autoComplete={autoComplete}
                  {...(inputMode === 'email' && { autoCapitalize: 'none', autoCorrect: 'off', spellCheck: false })}
                />
                {name === 'email' && <FormDescription>{t('setup.emailHint')}</FormDescription>}
                <FormError match={fieldState.invalid}>{fieldState.error?.message}</FormError>
              </FormField>
            )}
          />
        ))}
        {sessionNotKept && (
          <p role="alert" className="text-sm text-destructive">
            {t('signIn.sessionNotKept')}
          </p>
        )}
        {mutation.isError && (
          <p role="alert" className="text-sm text-destructive">
            {errorMessage(t, mutation.error)}
          </p>
        )}
        <Button type="submit" disabled={mutation.isPending} focusableWhenDisabled>
          {t('setup.submit')}
        </Button>
      </form>
    </AuthLayout>
  )
}

import { zodResolver } from '@hookform/resolvers/zod'
import { useMutation, useQueryClient } from '@tanstack/react-query'
import { createFileRoute, Link, redirect, useRouter } from '@tanstack/react-router'
import { useEffect, useState } from 'react'
import { Controller, useForm } from 'react-hook-form'
import { useTranslation } from 'react-i18next'
import { z } from 'zod'
import { requestEmailCode, signInWithEmailCode } from '@/api/gen/auth/auth.ts'
import { AuthLayout } from '@/components/auth-layout'
import { FormDescription, FormError, FormField, FormLabel } from '@/components/form-field'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { afterLinkSignIn } from '@/lib/after-sign-in'
import { CodeForm, emailCodeErrorMessage, emailFromState, normalizeCode, resendDelayMs, stateWithEmail } from '@/lib/email-code'
import { safeRedirect } from '@/lib/redirect'
import { refreshSession } from '@/lib/session'
import { pageTitle } from '@/lib/title'

const CodeSearch = z.object({
  redirect: z.string().optional().transform((value) => safeRedirect(value)).catch(undefined),
})

// The step after the sign-in page sent a code: the address it went to comes along in the history entry's
// state, so a reload keeps it; opened any other way, the page goes back to sign-in.
export const Route = createFileRoute('/sign-in_/code')({
  validateSearch: CodeSearch,
  head: pageTitle('signIn.code.title'),
  beforeLoad: ({ location, search }) => {
    if (!emailFromState(location.state)) {
      throw redirect({ to: '/sign-in', search, replace: true })
    }
  },
  component: CodeStep,
})

function CodeStep() {
  const { t } = useTranslation()
  const { redirect: target } = Route.useSearch()
  const router = useRouter()
  const queryClient = useQueryClient()
  const email = emailFromState(router.state.location.state) ?? ''
  const [sessionNotKept, setSessionNotKept] = useState(false)
  const [resendFrom, setResendFrom] = useState(() => Date.now() + resendDelayMs)
  const [canResend, setCanResend] = useState(false)

  const form = useForm({ resolver: zodResolver(CodeForm), defaultValues: { code: '' } })
  const signIn = useMutation({
    mutationFn: (code: string) => signInWithEmailCode({ code }),
    onSuccess: async () => {
      // The answer only sets the session cookie; ask the server who is signed in now.
      const signedIn = await refreshSession(queryClient)
      if (signedIn) {
        void router.navigate({ href: await afterLinkSignIn(queryClient, target ?? '/'), replace: true })
      } else {
        setSessionNotKept(true)
      }
    },
    // The field holds the message; focus brings a screen reader to it.
    onError: () => form.setFocus('code'),
  })
  const resend = useMutation({
    mutationFn: () => requestEmailCode({ email }),
    onSuccess: () => {
      signIn.reset()
      form.reset()
      setCanResend(false)
      setResendFrom(Date.now() + resendDelayMs)
    },
  })

  // A new code may be asked for a minute after the last one, as the server allows.
  useEffect(() => {
    const timer = setTimeout(() => setCanResend(true), resendFrom - Date.now())
    return () => clearTimeout(timer)
  }, [resendFrom])

  return (
    <AuthLayout announce title={t('signIn.code.title')} description={t('signIn.code.body', { email })}>
      <div className="flex flex-col gap-4">
        {sessionNotKept && (
          <p role="alert" className="text-sm text-destructive">
            {t('signIn.sessionNotKept')}
          </p>
        )}
        <form
          noValidate
          // Enter in the field submits the form even while the button only looks disabled; send once.
          onSubmit={form.handleSubmit(({ code }) => !signIn.isPending && signIn.mutate(normalizeCode(code) ?? code))}
          className="flex flex-col gap-4"
        >
          <Controller
            name="code"
            control={form.control}
            render={({ field, fieldState }) => {
              const message = fieldState.error?.message ?? (signIn.isError ? emailCodeErrorMessage(t, signIn.error, 'signIn') : undefined)
              return (
                <FormField name="code" invalid={message !== undefined} touched={fieldState.isTouched} dirty={fieldState.isDirty}>
                  <FormLabel>{t('signIn.code.label')}</FormLabel>
                  {/* One field, not a box per digit: pasting and the browser's one-time-code autofill always
                      work, as WCAG 3.3.8 asks. No pattern or maxlength, which would cut a pasted "123 456". */}
                  <Input
                    {...field}
                    onChange={(event) => {
                      signIn.reset()
                      field.onChange(event)
                    }}
                    type="text"
                    inputMode="numeric"
                    autoComplete="one-time-code"
                    spellCheck={false}
                  />
                  <FormDescription>{t('signIn.code.description')}</FormDescription>
                  <FormError match={message !== undefined}>{message}</FormError>
                </FormField>
              )
            }}
          />
          <Button type="submit" disabled={signIn.isPending} focusableWhenDisabled>
            {t('signIn.code.submit')}
          </Button>
        </form>
        <div className="flex flex-col gap-2 text-sm">
          {/* Always there, empty until a code was sent again, so screen readers hear it; when empty, its negative
              margin takes back the gap below it. */}
          <p role="status" className="empty:-mb-2">
            {resend.isSuccess && t('signIn.code.resent')}
          </p>
          {resend.isError && (
            <p role="alert" className="text-destructive">
              {emailCodeErrorMessage(t, resend.error, 'resend')}
            </p>
          )}
          <p className="text-muted-foreground">{t('signIn.code.resendWait')}</p>
          <div className="flex flex-wrap items-center gap-x-6 gap-y-2">
            <Button
              variant="link"
              className="h-auto px-0"
              onClick={() => resend.mutate()}
              disabled={!canResend || resend.isPending}
              focusableWhenDisabled
            >
              {t('signIn.code.resend')}
            </Button>
            <Link
              to="/sign-in"
              search={{ redirect: target }}
              state={stateWithEmail(email)}
              className="font-medium text-link underline-offset-4 hover:underline"
            >
              {t('signIn.code.otherEmail')}
            </Link>
          </div>
        </div>
      </div>
    </AuthLayout>
  )
}

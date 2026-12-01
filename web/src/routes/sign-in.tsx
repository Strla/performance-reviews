import { zodResolver } from '@hookform/resolvers/zod'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { createFileRoute, useRouter } from '@tanstack/react-router'
import { KeyRoundIcon, LogInIcon } from 'lucide-react'
import { useEffect, useEffectEvent, useState } from 'react'
import { Controller, useForm } from 'react-hook-form'
import { useTranslation } from 'react-i18next'
import { z } from 'zod'
import { getGetSignInMethodsQueryOptions, requestEmailCode, signInWithLink, startSingleSignOn } from '@/api/gen/auth/auth.ts'
import { signInWithPasskey, startPasskeySignIn } from '@/api/gen/passkeys/passkeys.ts'
import { AuthLayout } from '@/components/auth-layout'
import { FormError, FormField, FormLabel } from '@/components/form-field'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { Separator } from '@/components/ui/separator'
import { afterLinkSignIn } from '@/lib/after-sign-in'
import { EmailCodeForm, emailCodeErrorMessage, emailFromState, stateWithEmail } from '@/lib/email-code'
import { errorMessage, statusOf } from '@/lib/errors'
import { useLinkToken } from '@/lib/link-token'
import { cancelPasskeyRequest, getPasskey, passkeyAutofillAvailable, passkeyErrorMessage, passkeysSupported } from '@/lib/passkeys'
import { safeRedirect } from '@/lib/redirect'
import { meQueryOptions, refreshSession } from '@/lib/session'
import { page, SingleSignOnReason, singleSignOnReasonMessage, singleSignOnStartMessage } from '@/lib/single-sign-on'
import { pageTitle } from '@/lib/title'

// `redirect` is the page to return to after signing in; anything but a path on this site is dropped.
// `sso` is why a sign-in with the identity provider signed no one in, when the server sent the browser back.
// `again` lets a signed-in person sign in again, as changing how they sign in requires.
const SignInSearch = z.object({
  redirect: z.string().optional().transform((value) => safeRedirect(value)).catch(undefined),
  again: z.boolean().optional().catch(undefined),
  sso: SingleSignOnReason.optional().catch(undefined),
})

// Which ways to sign in the server offers; asked once per page load. Without an answer, the page offers what
// always works.
const methodsQueryOptions = { ...getGetSignInMethodsQueryOptions(), staleTime: 'static' as const, retry: false }

export const Route = createFileRoute('/sign-in')({
  validateSearch: SignInSearch,
  head: pageTitle('signIn.title'),
  // Knows who is signed in, and how they can sign in, before the page shows, so nothing flashes.
  loader: ({ context }) =>
    Promise.all([
      context.queryClient.query({ ...meQueryOptions, staleTime: 'static' }),
      context.queryClient.query(methodsQueryOptions).catch(() => null),
    ]),
  component: function SignInRoute() {
    const token = useLinkToken()
    const { redirect: target, again } = Route.useSearch()
    const { data: me } = useQuery(meQueryOptions)

    // Someone already signed in goes on, unless they opened a link, which may be for someone else, or came to
    // sign in again. This is
    // decided here and not in beforeLoad: the token leaves the address bar as soon as the page opens, and a
    // guard would then see no link and send them away.
    if (me && !token && !again) {
      return <GoTo href={target ?? '/'} />
    }

    // A new link opened in the same tab starts over, without the previous link's error.
    return <SignInPage key={token} token={token} />
  },
})

// Replaces this page with href, a path checked by safeRedirect.
function GoTo({ href }: { href: string }) {
  const router = useRouter()

  useEffect(() => {
    void router.navigate({ href, replace: true })
  }, [router, href])

  return null
}

function SignInPage({ token }: { token: string | null }) {
  const { t } = useTranslation()
  const { redirect: target } = Route.useSearch()
  const queryClient = useQueryClient()
  const router = useRouter()
  const { data: me } = useQuery(meQueryOptions)
  const [sessionNotKept, setSessionNotKept] = useState(false)
  const mutation = useMutation({
    mutationFn: (linkToken: string) => signInWithLink({ token: linkToken }),
    onSuccess: async () => {
      // The answer only sets the session cookie; ask the server who is signed in now.
      const signedIn = await refreshSession(queryClient)
      if (signedIn) {
        void router.navigate({ href: await afterLinkSignIn(queryClient, target ?? '/'), replace: true })
      } else {
        setSessionNotKept(true)
      }
    },
  })

  if (!token) {
    return <SignInChoices />
  }

  if (statusOf(mutation.error) === 403) {
    return <AuthLayout announce title={t('signIn.invalidTitle')} description={t('signIn.invalidBody')} />
  }

  return (
    <AuthLayout title={t('signIn.title')} description={t('signIn.linkBody')}>
      <div className="flex flex-col gap-4">
        {me && <p className="text-sm text-muted-foreground">{t('signIn.linkWhileSignedIn', { name: me.name })}</p>}
        {sessionNotKept && <Alert>{t('signIn.sessionNotKept')}</Alert>}
        {mutation.isError && <Alert>{errorMessage(t, mutation.error)}</Alert>}
        {/* Only a click signs in: mail systems' link scanners open links but never click. */}
        <Button onClick={() => mutation.mutate(token)} disabled={mutation.isPending} focusableWhenDisabled>
          {t('signIn.continue')}
        </Button>
      </div>
    </AuthLayout>
  )
}

// The ways in without a link: single sign-on when the server is set up with an identity provider, a code by
// email when it sends email, and passkeys where the browser can.
function SignInChoices() {
  const { t } = useTranslation()
  const { again } = Route.useSearch()
  const { data: methods } = useQuery(methodsQueryOptions)
  const singleSignOn = methods?.singleSignOn?.name

  if (methods?.emailCode) {
    return <EmailSignIn singleSignOn={singleSignOn} />
  }
  if (passkeysSupported()) {
    return <PasskeySignIn singleSignOn={singleSignOn} />
  }
  if (singleSignOn) {
    return (
      <AuthLayout title={t('signIn.title')} description={again ? t('signIn.againBody') : t('signIn.sso.onlyBody', { name: singleSignOn })}>
        <div className="flex flex-col gap-4">
          <SingleSignOnChoice name={singleSignOn} more={false} />
        </div>
      </AuthLayout>
    )
  }

  return <AuthLayout title={t('signIn.title')} description={t('signIn.noLinkBody')} />
}

// The button that signs in with the identity provider, called name, first on the page: a company that set it up
// signs in with it every day. Above it shows why the last sign-in with the provider failed, once: the reason
// leaves the address, so reloading the page starts afresh. With more ways in below, an "or" follows.
function SingleSignOnChoice({ name, more }: { name: string; more: boolean }) {
  const { t } = useTranslation()
  const { redirect: target, sso } = Route.useSearch()
  const router = useRouter()
  const [reason] = useState(sso)
  const [leaving, setLeaving] = useState(false)
  const start = useMutation({
    mutationFn: () => startSingleSignOn({ redirect: target ?? '/' }),
    onSuccess: ({ url }) => {
      page.leave(url)
      setLeaving(true)
    },
  })

  useEffect(() => {
    if (sso) {
      void router.navigate({ to: '/sign-in', search: { redirect: target }, replace: true })
    }
  }, [router, sso, target])

  // Back from the provider's page, a browser may show this page as it was left, from its back/forward cache:
  // the button works again.
  useEffect(() => {
    const restored = (event: PageTransitionEvent) => {
      if (event.persisted) setLeaving(false)
    }
    window.addEventListener('pageshow', restored)
    return () => window.removeEventListener('pageshow', restored)
  }, [])

  const problem = start.isError
    ? singleSignOnStartMessage(t, start.error, name)
    : reason
      ? singleSignOnReasonMessage(t, reason, name)
      : null

  return (
    <>
      {problem && <Alert>{problem}</Alert>}
      <Button variant="outline" onClick={() => start.mutate()} disabled={start.isPending || leaving} focusableWhenDisabled>
        <LogInIcon aria-hidden />
        {t('signIn.sso.button', { name })}
      </Button>
      {more && <Or />}
    </>
  )
}

function Or() {
  const { t } = useTranslation()

  return (
    <div className="flex items-center gap-3 text-xs text-muted-foreground">
      <Separator className="flex-1" />
      {t('signIn.email.or')}
      <Separator className="flex-1" />
    </div>
  )
}

function Alert({ children }: { children: string }) {
  return (
    <p role="alert" className="text-sm text-destructive">
      {children}
    </p>
  )
}

// Signing in with a passkey from a button: the browser lets the person pick one of theirs for this app, on
// this device, a phone nearby or a security key, so no email address is needed. `finish` also ends the
// sign-in that the email field's passkey suggestions start.
function usePasskeySignIn() {
  const { redirect: target } = Route.useSearch()
  const queryClient = useQueryClient()
  const router = useRouter()
  const [sessionNotKept, setSessionNotKept] = useState(false)

  const finish = async () => {
    const signedIn = await refreshSession(queryClient)
    if (signedIn) {
      void router.navigate({ href: target ?? '/', replace: true })
    } else {
      setSessionNotKept(true)
    }
  }

  const mutation = useMutation({
    mutationFn: async () => {
      const options = await startPasskeySignIn()
      await signInWithPasskey(await getPasskey(options))
    },
    onSuccess: finish,
  })

  return { mutation, finish, sessionNotKept }
}

// How long a passkey suggestion may stay open: the server's sign-in lasts 5 minutes, and a suggestion waits
// for ever, so it is renewed before the server would refuse the passkey picked from it.
const autofillRenewMs = 4.5 * 60_000

// Offers the person's passkeys among the email field's suggestions while active, and signs in with the one
// they pick. Any other passkey request, such as the button's, cancels it; restart offers them again after.
// Everything before a passkey was picked stays quiet: the field works without suggestions. After the server
// refused a picked passkey, the suggestions stop until restart: a browser or a password manager that answers
// at once, as Chromium's virtual authenticator does, would otherwise send the same refused passkey for ever.
function usePasskeyAutofill(active: boolean, onSignedIn: () => Promise<void>, onError: (error: unknown) => void) {
  const [round, setRound] = useState(0)
  const signedIn = useEffectEvent(onSignedIn)
  const failed = useEffectEvent(onError)

  useEffect(() => {
    if (!active) {
      return
    }

    let stopped = false
    let renew: ReturnType<typeof setTimeout> | undefined

    const offer = async () => {
      if (stopped) return

      let options
      try {
        options = await startPasskeySignIn()
      } catch {
        // The server is busy or out of reach; try again in a while.
        renew = setTimeout(() => void offer(), autofillRenewMs)
        return
      }
      if (stopped) return

      // The next offer cancels this one, which then ends quietly with an AbortError.
      const next = setTimeout(() => void offer(), autofillRenewMs)
      renew = next
      let assertion
      try {
        assertion = await getPasskey(options, 'conditional')
      } catch {
        // Cancelled for a newer offer, which has its own renewal, or for the button, whose failure restarts the
        // offers; or the browser gave up offering passkeys, as some do at once when there are none. Nobody
        // picked anything, so there is nothing to say, and nothing to renew: a renewal now would cancel the
        // button's request in the browser's dialog.
        clearTimeout(next)
        return
      }
      clearTimeout(next)

      try {
        await signInWithPasskey(assertion)
      } catch (error) {
        if (!stopped) failed(error)
        return
      }
      await signedIn()
    }

    void passkeyAutofillAvailable().then((available) => {
      if (available) void offer()
    })

    return () => {
      stopped = true
      clearTimeout(renew)
      cancelPasskeyRequest()
    }
  }, [active, round])

  return () => setRound((current) => current + 1)
}

function PasskeySignIn({ singleSignOn }: { singleSignOn?: string }) {
  const { t } = useTranslation()
  const { again } = Route.useSearch()
  const { mutation, sessionNotKept } = usePasskeySignIn()

  // Leaving the page cancels a passkey request the browser is still showing.
  useEffect(() => cancelPasskeyRequest, [])

  const problem = mutation.isError ? passkeyErrorMessage(t, mutation.error, 'signIn') : null

  return (
    <AuthLayout
      title={t('signIn.title')}
      description={again ? t('signIn.againBody') : singleSignOn ? t('signIn.sso.passkeyBody', { name: singleSignOn }) : t('signIn.passkeyBody')}
    >
      <div className="flex flex-col gap-4">
        {sessionNotKept && <Alert>{t('signIn.sessionNotKept')}</Alert>}
        {problem && <Alert>{problem}</Alert>}
        {singleSignOn && <SingleSignOnChoice name={singleSignOn} more />}
        <Button onClick={() => mutation.mutate()} disabled={mutation.isPending} focusableWhenDisabled>
          <KeyRoundIcon aria-hidden />
          {t('signIn.passkey')}
        </Button>
        <p className="text-sm text-muted-foreground">{t('signIn.noPasskey')}</p>
      </div>
    </AuthLayout>
  )
}

// Signing in with a code sent by email, or with a passkey: the email field also offers the person's passkeys
// among its suggestions, where the browser can, and a button asks for one in the browser's own dialog. Single
// sign-on, when set up, comes first, and the passkey button then follows the email form without another "or".
function EmailSignIn({ singleSignOn }: { singleSignOn?: string }) {
  const { t } = useTranslation()
  const { redirect: target, again } = Route.useSearch()
  const router = useRouter()
  const passkeys = passkeysSupported()
  const passkey = usePasskeySignIn()
  const [autofillProblem, setAutofillProblem] = useState<string | null>(null)
  const restartAutofill = usePasskeyAutofill(passkeys, passkey.finish, (error) =>
    setAutofillProblem(passkeyErrorMessage(t, error, 'signIn')),
  )
  const form = useForm({
    resolver: zodResolver(EmailCodeForm),
    // Back from the code step, the address is still there.
    defaultValues: { email: emailFromState(router.state.location.state) ?? '' },
  })
  const request = useMutation({
    mutationFn: (email: string) => requestEmailCode({ email }),
    onSuccess: (_, email) => router.navigate({ to: '/sign-in/code', search: { redirect: target }, state: stateWithEmail(email) }),
  })

  const signInWithPasskeyButton = () => {
    setAutofillProblem(null)
    passkey.mutation.mutate(undefined, {
      onError: () => restartAutofill(),
    })
  }

  const problem =
    (passkey.mutation.isError ? passkeyErrorMessage(t, passkey.mutation.error, 'signIn') : null) ?? autofillProblem

  return (
    <AuthLayout
      title={t('signIn.title')}
      description={again ? t('signIn.againBody') : singleSignOn ? t('signIn.sso.emailBody', { name: singleSignOn }) : t('signIn.email.body')}
    >
      <div className="flex flex-col gap-4">
        {passkey.sessionNotKept && <Alert>{t('signIn.sessionNotKept')}</Alert>}
        {problem && <Alert>{problem}</Alert>}
        {singleSignOn && <SingleSignOnChoice name={singleSignOn} more />}
        <form
          noValidate
          // Enter in the field submits the form even while the button only looks disabled; send once.
          onSubmit={form.handleSubmit(({ email }) => !request.isPending && request.mutate(email))}
          className="flex flex-col gap-4"
        >
          <Controller
            name="email"
            control={form.control}
            render={({ field, fieldState }) => (
              <FormField name="email" invalid={fieldState.invalid} touched={fieldState.isTouched} dirty={fieldState.isDirty}>
                <FormLabel>{t('signIn.email.label')}</FormLabel>
                {/* "webauthn" lets the browser suggest passkeys here too; it must come last. The field is the
                    page's purpose, and focus on it opens the browser's suggestions at once (web.dev, "Sign in
                    with a passkey through form autofill"). */}
                <Input
                  {...field}
                  // Back in the field after a passkey from its suggestions failed, they are offered again.
                  onFocus={() => {
                    if (autofillProblem) {
                      setAutofillProblem(null)
                      restartAutofill()
                    }
                  }}
                  // A text field with the email keyboard: Chromium turns an international domain typed in an
                  // <input type="email"> into its ASCII form. Passkey suggestions work in text fields too.
                  type="text"
                  inputMode="email"
                  autoCapitalize="none"
                  autoCorrect="off"
                  autoComplete="username webauthn"
                  // oxlint-disable-next-line jsx-a11y/no-autofocus
                  autoFocus
                  spellCheck={false}
                />
                <FormError match={fieldState.invalid}>{fieldState.error?.message}</FormError>
              </FormField>
            )}
          />
          {request.isError && <Alert>{emailCodeErrorMessage(t, request.error, 'request')}</Alert>}
          <Button type="submit" disabled={request.isPending} focusableWhenDisabled>
            {t('signIn.email.submit')}
          </Button>
        </form>
        {passkeys && (
          <>
            {!singleSignOn && <Or />}
            <Button variant="outline" onClick={signInWithPasskeyButton} disabled={passkey.mutation.isPending} focusableWhenDisabled>
              <KeyRoundIcon aria-hidden />
              {t('signIn.passkey')}
            </Button>
          </>
        )}
        <p className="text-sm text-muted-foreground">{t('signIn.email.lostAccess')}</p>
      </div>
    </AuthLayout>
  )
}

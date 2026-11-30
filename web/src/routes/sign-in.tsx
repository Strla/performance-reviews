import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { createFileRoute, useRouter } from '@tanstack/react-router'
import { KeyRoundIcon } from 'lucide-react'
import { useEffect, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { z } from 'zod'
import { signInWithLink } from '@/api/gen/auth/auth.ts'
import { signInWithPasskey, startPasskeySignIn } from '@/api/gen/passkeys/passkeys.ts'
import { AuthLayout } from '@/components/auth-layout'
import { Button } from '@/components/ui/button'
import { afterLinkSignIn } from '@/lib/after-sign-in'
import { errorMessage, statusOf } from '@/lib/errors'
import { useLinkToken } from '@/lib/link-token'
import { cancelPasskeyRequest, getPasskey, passkeyErrorMessage, passkeysSupported } from '@/lib/passkeys'
import { safeRedirect } from '@/lib/redirect'
import { meQueryOptions, refreshSession } from '@/lib/session'
import { pageTitle } from '@/lib/title'

// `redirect` is the page to return to after signing in; anything but a path on this site is dropped.
const SignInSearch = z.object({
  redirect: z.string().optional().transform((value) => safeRedirect(value)).catch(undefined),
})

export const Route = createFileRoute('/sign-in')({
  validateSearch: SignInSearch,
  head: pageTitle('signIn.title'),
  // Knows who is signed in before the page shows, so nothing flashes.
  loader: ({ context }) => context.queryClient.query({ ...meQueryOptions, staleTime: 'static' }),
  component: function SignInRoute() {
    const token = useLinkToken()
    const { redirect: target } = Route.useSearch()
    const { data: me } = useQuery(meQueryOptions)

    // Someone already signed in goes on, unless they opened a link, which may be for someone else. This is
    // decided here and not in beforeLoad: the token leaves the address bar as soon as the page opens, and a
    // guard would then see no link and send them away.
    if (me && !token) {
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
    router.history.replace(href)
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
        router.history.replace(await afterLinkSignIn(queryClient, target ?? '/'))
      } else {
        setSessionNotKept(true)
      }
    },
  })

  if (!token) {
    return passkeysSupported() ? (
      <PasskeySignIn />
    ) : (
      <AuthLayout title={t('signIn.title')} description={t('signIn.noLinkBody')} />
    )
  }

  if (statusOf(mutation.error) === 403) {
    return <AuthLayout announce title={t('signIn.invalidTitle')} description={t('signIn.invalidBody')} />
  }

  return (
    <AuthLayout title={t('signIn.title')} description={t('signIn.linkBody')}>
      <div className="flex flex-col gap-4">
        {me && <p className="text-sm text-muted-foreground">{t('signIn.linkWhileSignedIn', { name: me.name })}</p>}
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
        {/* Only a click signs in: mail systems' link scanners open links but never click. */}
        <Button onClick={() => mutation.mutate(token)} disabled={mutation.isPending} focusableWhenDisabled>
          {t('signIn.continue')}
        </Button>
      </div>
    </AuthLayout>
  )
}

// Signing in with a passkey: the browser lets the person pick one of theirs for this app, on this device, a
// phone nearby or a security key, so no email address is needed.
function PasskeySignIn() {
  const { t } = useTranslation()
  const { redirect: target } = Route.useSearch()
  const queryClient = useQueryClient()
  const router = useRouter()
  const [sessionNotKept, setSessionNotKept] = useState(false)
  const mutation = useMutation({
    mutationFn: async () => {
      const options = await startPasskeySignIn()
      await signInWithPasskey(await getPasskey(options))
    },
    onSuccess: async () => {
      const signedIn = await refreshSession(queryClient)
      if (signedIn) {
        router.history.replace(target ?? '/')
      } else {
        setSessionNotKept(true)
      }
    },
  })

  // Leaving the page cancels a passkey request the browser is still showing.
  useEffect(() => cancelPasskeyRequest, [])

  const problem = mutation.isError ? passkeyErrorMessage(t, mutation.error, 'signIn') : null

  return (
    <AuthLayout title={t('signIn.title')} description={t('signIn.passkeyBody')}>
      <div className="flex flex-col gap-4">
        {sessionNotKept && (
          <p role="alert" className="text-sm text-destructive">
            {t('signIn.sessionNotKept')}
          </p>
        )}
        {problem && (
          <p role="alert" className="text-sm text-destructive">
            {problem}
          </p>
        )}
        <Button onClick={() => mutation.mutate()} disabled={mutation.isPending} focusableWhenDisabled>
          <KeyRoundIcon aria-hidden />
          {t('signIn.passkey')}
        </Button>
        <p className="text-sm text-muted-foreground">{t('signIn.noPasskey')}</p>
      </div>
    </AuthLayout>
  )
}

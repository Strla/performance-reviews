import { createFileRoute, useRouter } from '@tanstack/react-router'
import { KeyRoundIcon } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { z } from 'zod'
import { AuthLayout } from '@/components/auth-layout'
import { Button } from '@/components/ui/button'
import { Item, ItemContent, ItemMedia, ItemTitle } from '@/components/ui/item'
import { passkeysSupported } from '@/lib/passkeys'
import { safeRedirect } from '@/lib/redirect'
import { pageTitle } from '@/lib/title'
import { useAddPasskey } from '@/lib/use-add-passkey'

// `redirect` is where the person was going when they signed in.
const CreatePasskeySearch = z.object({
  redirect: z.string().optional().transform((value) => safeRedirect(value)).catch(undefined),
})

// The step after setup or a sign-in link that suggests creating a passkey, for people who have none yet. It
// finishes signing in, so it has no sidebar.
export const Route = createFileRoute('/_authenticated/create-passkey')({
  validateSearch: CreatePasskeySearch,
  head: pageTitle('passkeys.prompt.pageTitle'),
  component: CreatePasskeyStep,
})

function CreatePasskeyStep() {
  const { t } = useTranslation()
  const { redirect: target } = Route.useSearch()
  const router = useRouter()
  const add = useAddPasskey()
  const goOn = () => void router.navigate({ href: target ?? '/', replace: true })

  if (add.isSuccess) {
    return (
      <AuthLayout announce title={t('passkeys.prompt.readyTitle')} description={t('passkeys.prompt.readyBody')}>
        <div className="flex flex-col gap-4">
          <Item variant="outline" size="sm">
            <ItemMedia variant="icon">
              <KeyRoundIcon aria-hidden />
            </ItemMedia>
            <ItemContent>
              <ItemTitle className="min-w-0 wrap-anywhere">{add.data.name}</ItemTitle>
            </ItemContent>
          </Item>
          <Button onClick={goOn}>{t('passkeys.prompt.continue')}</Button>
        </div>
      </AuthLayout>
    )
  }

  return (
    <AuthLayout title={t('passkeys.prompt.title')} description={t('passkeys.prompt.body')}>
      <div className="flex flex-col gap-3">
        {!passkeysSupported() && (
          <p role="alert" className="text-sm text-destructive">
            {t('passkeys.security.unsupported')}
          </p>
        )}
        {add.problem && (
          <p role="alert" className="text-sm text-destructive">
            {add.problem}
          </p>
        )}
        {passkeysSupported() && (
          <Button onClick={() => add.mutate()} disabled={add.isPending} focusableWhenDisabled>
            <KeyRoundIcon aria-hidden />
            {t('passkeys.prompt.create')}
          </Button>
        )}
        <Button variant="ghost" onClick={goOn}>
          {t('passkeys.prompt.notNow')}
        </Button>
      </div>
    </AuthLayout>
  )
}

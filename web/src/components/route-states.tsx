import { useQueryErrorResetBoundary } from '@tanstack/react-query'
import { Link, useRouter, type ErrorComponentProps } from '@tanstack/react-router'
import { LoaderCircleIcon } from 'lucide-react'
import { useEffect } from 'react'
import { useTranslation } from 'react-i18next'
import { Button } from '@/components/ui/button'
import { errorMessage } from '@/lib/errors'

// Shown when a route's data fails to load, after the query client's retries.
export function RouteError({ error }: ErrorComponentProps) {
  const { t } = useTranslation()
  const router = useRouter()
  const queryErrorBoundary = useQueryErrorResetBoundary()

  useEffect(() => queryErrorBoundary.reset(), [queryErrorBoundary])

  return (
    <div role="alert" className="mx-auto flex max-w-sm flex-col items-start gap-3 px-6 py-16">
      <h1 className="text-base font-semibold">{t('error.title')}</h1>
      <p className="text-sm text-muted-foreground">{errorMessage(t, error)}</p>
      <Button variant="outline" size="sm" onClick={() => void router.invalidate()}>
        {t('common.tryAgain')}
      </Button>
    </div>
  )
}

// Shown when a route takes longer than a second to load.
export function RoutePending() {
  const { t } = useTranslation()

  return (
    <div role="status" className="flex justify-center py-16 text-muted-foreground">
      <LoaderCircleIcon className="size-5 animate-spin" aria-hidden />
      <span className="sr-only">{t('app.loading')}</span>
    </div>
  )
}

export function NotFound() {
  const { t } = useTranslation()

  return (
    <div className="mx-auto flex max-w-sm flex-col items-start gap-3 px-6 py-16">
      <h1 className="text-base font-semibold">{t('notFound.title')}</h1>
      <p className="text-sm text-muted-foreground">{t('notFound.body')}</p>
      <Link to="/" className="text-sm font-medium text-primary underline-offset-4 hover:underline">
        {t('notFound.home')}
      </Link>
    </div>
  )
}

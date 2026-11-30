import { useQuery } from '@tanstack/react-query'
import { createFileRoute } from '@tanstack/react-router'
import { useTranslation } from 'react-i18next'
import { meQueryOptions } from '@/lib/session'
import { pageTitle } from '@/lib/title'

export const Route = createFileRoute('/_authenticated/_shell/')({
  head: pageTitle('home.title'),
  component: Home,
})

function Home() {
  const { t } = useTranslation()
  const { data: me } = useQuery(meQueryOptions)

  if (!me) {
    return null
  }

  return (
    <div className="flex max-w-2xl flex-col gap-1">
      <h1 className="text-lg font-semibold">{t('home.greeting', { name: me.name })}</h1>
      <p className="text-sm text-muted-foreground">{t('home.body', { organization: me.organizationName })}</p>
    </div>
  )
}

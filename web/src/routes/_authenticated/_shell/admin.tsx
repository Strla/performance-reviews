import { useQuery } from '@tanstack/react-query'
import { createFileRoute, Outlet } from '@tanstack/react-router'
import { useTranslation } from 'react-i18next'
import { meQueryOptions } from '@/lib/session'

// The admin pages. Someone who is not an admin sees why inside the shell, not a page that does not exist; the
// server refuses their requests anyway.
export const Route = createFileRoute('/_authenticated/_shell/admin')({
  component: AdminLayout,
})

function AdminLayout() {
  const { t } = useTranslation()
  const { data: me } = useQuery(meQueryOptions)

  if (me?.role !== 'admin') {
    return (
      <div className="flex max-w-2xl flex-col gap-1">
        <h1 className="text-lg font-semibold">{t('admin.notAllowedTitle')}</h1>
        <p className="text-sm text-muted-foreground">{t('admin.notAllowedBody')}</p>
      </div>
    )
  }

  return <Outlet />
}

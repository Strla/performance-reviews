import type { QueryClient } from '@tanstack/react-query'
import { createRootRouteWithContext, HeadContent, Outlet } from '@tanstack/react-router'
import { RouteAnnouncer } from '@/components/route-announcer'
import { NotFound } from '@/components/route-states'
import i18n from '@/i18n'

export interface RouterContext {
  queryClient: QueryClient
}

export const Route = createRootRouteWithContext<RouterContext>()({
  head: () => ({ meta: [{ title: i18n.t('app.name') }] }),
  component: Root,
  notFoundComponent: NotFound,
})

function Root() {
  return (
    <>
      <HeadContent />
      <Outlet />
      <RouteAnnouncer />
    </>
  )
}

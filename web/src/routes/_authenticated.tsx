import { createFileRoute, redirect } from '@tanstack/react-router'
import { AppShell } from '@/components/app-shell'
import { meQueryOptions } from '@/lib/session'

// Every page under this layout needs a signed-in person; anyone else goes to sign-in, with a way back.
export const Route = createFileRoute('/_authenticated')({
  beforeLoad: async ({ context, location }) => {
    // 'static' uses the cached answer when there is one; a 401 anywhere sets it to null.
    const me = await context.queryClient.query({ ...meQueryOptions, staleTime: 'static' })
    if (!me) {
      throw redirect({ to: '/sign-in', search: { redirect: location.href } })
    }
  },
  component: AppShell,
})

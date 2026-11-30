import { createFileRoute, redirect } from '@tanstack/react-router'
import { meQueryOptions } from '@/lib/session'

// Every page under this layout needs a signed-in person; anyone else goes to sign-in, with a way back. Most of
// them are inside the app's shell (_shell); a step that finishes signing in, such as creating a passkey, is not.
export const Route = createFileRoute('/_authenticated')({
  beforeLoad: async ({ context, location }) => {
    // 'static' uses the cached answer when there is one; a 401 anywhere sets it to null.
    const me = await context.queryClient.query({ ...meQueryOptions, staleTime: 'static' })
    if (!me) {
      throw redirect({ to: '/sign-in', search: { redirect: location.href } })
    }
  },
})

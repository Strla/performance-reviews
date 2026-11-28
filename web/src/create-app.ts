import type { RouterHistory } from '@tanstack/react-router'
import { createQueryClient } from '@/lib/query-client'
import { forgetSession, meQueryKey } from '@/lib/session'
import { createAppRouter } from '@/router'

export type AppParts = ReturnType<typeof createApp>

// Creates the query client and the router. Tests pass a memory history.
export function createApp({ history }: { history?: RouterHistory } = {}) {
  // A 401 from any request means the session ended while the page was open (it expired, or the person was
  // signed out elsewhere or deactivated): forget what they could see and run the route guards again, which
  // send them to sign-in with a way back.
  const queryClient = createQueryClient(() => {
    if (queryClient.getQueryData(meQueryKey) === null) {
      return
    }

    forgetSession(queryClient)
    void router.invalidate()
  })
  const router = createAppRouter(queryClient, history)

  return { queryClient, router }
}

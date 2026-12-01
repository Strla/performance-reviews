import type { RouterHistory } from '@tanstack/react-router'
import { createQueryClient } from '@/lib/query-client'
import { forgetOtherQueries, forgetSession, listenForSessionChanges, meQueryKey, watchSession } from '@/lib/session'
import { createAppRouter } from '@/router'

export type AppParts = ReturnType<typeof createApp>

// Creates the query client and the router. Tests pass a memory history.
export function createApp({ history }: { history?: RouterHistory } = {}) {
  // The session ended while the page was open: forget what the person could see and run the route guards
  // again, which send them to sign-in with a way back, or show the new person's pages.
  const queryClient = createQueryClient(() => {
    // A 401 from any request other than `me` itself; nothing to do when nobody is signed in.
    if (queryClient.getQueryData(meQueryKey) === null) {
      return
    }

    forgetSession(queryClient)
    void router.invalidate()
  })
  const router = createAppRouter(queryClient, history)

  // `me` itself found that the session ended or changed hands.
  watchSession(queryClient, () => {
    forgetOtherQueries(queryClient)
    void router.invalidate()
  })

  // Another tab signed in or out, which changes who this one acts for too.
  listenForSessionChanges(queryClient)

  return { queryClient, router }
}

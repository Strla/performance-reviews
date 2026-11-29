import { queryOptions, type QueryClient } from '@tanstack/react-query'
import { getGetMeQueryKey, getMe } from '@/api/gen/me/me.ts'
import type { MeOutput } from '@/api/gen/model'
import { statusOf } from '@/lib/errors'

export const meQueryKey = getGetMeQueryKey()

const isMeQuery = (queryKey: readonly unknown[]) => queryKey[0] === meQueryKey[0]

// The signed-in person, or null when the server answers 401. Other failures stay errors.
export const meQueryOptions = queryOptions({
  queryKey: meQueryKey,
  queryFn: async ({ signal }) => {
    try {
      return await getMe({ signal })
    } catch (error) {
      if (statusOf(error) === 401) return null
      throw error
    }
  },
})

// Removes every query but `me`: what one person could see must never show for the next.
export function forgetOtherQueries(queryClient: QueryClient) {
  queryClient.removeQueries({ predicate: (query) => !isMeQuery(query.queryKey) })
}

// Forgets everything the person could see, keeping only "nobody is signed in".
export function forgetSession(queryClient: QueryClient) {
  forgetOtherQueries(queryClient)
  queryClient.setQueryData(meQueryKey, null)
}

// Asks the server who is signed in now, after a response that set the session cookie. The previous person's
// data is forgotten first.
export function refreshSession(queryClient: QueryClient) {
  forgetSession(queryClient)
  return queryClient.query({ ...meQueryOptions, staleTime: 0 })
}

// Calls onChange when fetching `me` finds that the person who was signed in no longer is: their session ended
// (it expired, or they were signed out elsewhere or deactivated), or another tab signed in as someone else.
// `me` answers 401 with null rather than an error, so the query client's 401 handler never sees this case.
// Changes the app writes itself, such as on sign-out, are not reported: those flows navigate on their own.
export function watchSession(queryClient: QueryClient, onChange: () => void) {
  let signedIn: string | null | undefined

  return queryClient.getQueryCache().subscribe((event) => {
    if (event.type !== 'updated' || event.action.type !== 'success' || !isMeQuery(event.query.queryKey)) {
      return
    }

    const previous = signedIn
    signedIn = (event.query.state.data as MeOutput | null | undefined)?.id ?? null
    if (!event.action.manual && previous && previous !== signedIn) {
      onChange()
    }
  })
}

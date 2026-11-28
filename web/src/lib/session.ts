import { queryOptions, type QueryClient } from '@tanstack/react-query'
import { getGetMeQueryKey, getMe } from '@/api/gen/me/me.ts'
import { statusOf } from '@/lib/errors'

export const meQueryKey = getGetMeQueryKey()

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

// Forgets everything the previous person could see, keeping only "nobody is signed in". Call it before
// signing someone in too: the guards read `me` with staleTime 'static', so a cached null would otherwise
// survive the sign-in.
export function forgetSession(queryClient: QueryClient) {
  queryClient.removeQueries({ predicate: (query) => query.queryKey[0] !== meQueryKey[0] })
  queryClient.setQueryData(meQueryKey, null)
}

// Asks the server who is signed in now, after a response that set or cleared the session cookie.
export function refreshSession(queryClient: QueryClient) {
  forgetSession(queryClient)
  return queryClient.query({ ...meQueryOptions, staleTime: 0 })
}

import { MutationCache, QueryCache, QueryClient } from '@tanstack/react-query'
import { isNetworkError, statusOf } from '@/lib/errors'

// onUnauthorized runs when any request answers 401: the session ended while the page was open.
export function createQueryClient(onUnauthorized: () => void) {
  const onError = (error: unknown) => {
    if (statusOf(error) === 401) onUnauthorized()
  }

  return new QueryClient({
    queryCache: new QueryCache({ onError }),
    mutationCache: new MutationCache({ onError }),
    defaultOptions: {
      queries: {
        // Data fetched in the last 30 seconds is fresh, so focusing the tab or opening a page again does not
        // fetch it again.
        staleTime: 30_000,
        // Network failures and 5xx are retried twice. Answers the server gave on purpose (4xx) are final, and so
        // is an answer the client could not read, which would not read any better the next time.
        retry: (failureCount, error) => {
          const status = statusOf(error)
          return (isNetworkError(error) || (status !== undefined && status >= 500)) && failureCount < 2
        },
      },
    },
  })
}

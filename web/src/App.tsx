import { CSPProvider } from '@base-ui/react/csp-provider'
import { QueryClientProvider } from '@tanstack/react-query'
import { RouterProvider } from '@tanstack/react-router'
import type { AppParts } from '@/create-app'

export function App({ app }: { app: AppParts }) {
  return (
    // Base UI must not add <style> elements, which the Content-Security-Policy blocks; index.css has their rules.
    <CSPProvider disableStyleElements>
      <QueryClientProvider client={app.queryClient}>
        <RouterProvider router={app.router} />
      </QueryClientProvider>
    </CSPProvider>
  )
}

import type { QueryClient } from '@tanstack/react-query'
import { getListPasskeysQueryOptions } from '@/api/gen/passkeys/passkeys.ts'
import { canCreatePasskeyHere } from '@/lib/passkeys'

// The step that suggests creating a passkey.
export const createPasskeyPath = '/create-passkey'

// How long finding out whether to suggest a passkey may delay going on after signing in.
const suggestionTimeout = 3_000

// Where to go after setting up or signing in with a link, which until passkeys was the only way in: the step
// that suggests a passkey when this device can make one and the person has none yet, otherwise target. When
// either is unclear, or takes longer than three seconds, target: a suggestion must never stand in the way of
// signing in.
export async function afterLinkSignIn(queryClient: QueryClient, target: string): Promise<string> {
  let timer: ReturnType<typeof setTimeout> | undefined
  const timeout = new Promise<false>((resolve) => {
    timer = setTimeout(resolve, suggestionTimeout, false)
  })

  try {
    const suggest = await Promise.race([shouldSuggestPasskey(queryClient), timeout])
    if (!suggest) {
      return target
    }
  } catch {
    return target
  } finally {
    clearTimeout(timer)
  }

  return target === '/' ? createPasskeyPath : `${createPasskeyPath}?redirect=${encodeURIComponent(target)}`
}

async function shouldSuggestPasskey(queryClient: QueryClient): Promise<boolean> {
  if (!(await canCreatePasskeyHere())) {
    return false
  }

  // No retries: a failure means no suggestion, at once.
  const passkeys = await queryClient.query({ ...getListPasskeysQueryOptions(), retry: false, staleTime: 0 })
  return passkeys.length === 0
}

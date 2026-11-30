import type { QueryClient } from '@tanstack/react-query'
import { getListPasskeysQueryOptions } from '@/api/gen/passkeys/passkeys.ts'
import { canCreatePasskeyHere } from '@/lib/passkeys'

// The step that suggests creating a passkey.
export const createPasskeyPath = '/create-passkey'

// Where to go after setting up or signing in with a link, which until passkeys was the only way in: the step
// that suggests a passkey when this device can make one and the person has none yet, otherwise target. When
// either is unclear, target: a suggestion must never stand in the way of signing in.
export async function afterLinkSignIn(queryClient: QueryClient, target: string): Promise<string> {
  try {
    if (!(await canCreatePasskeyHere())) {
      return target
    }

    const passkeys = await queryClient.fetchQuery(getListPasskeysQueryOptions())
    if (passkeys.length > 0) {
      return target
    }
  } catch {
    return target
  }

  return target === '/' ? createPasskeyPath : `${createPasskeyPath}?redirect=${encodeURIComponent(target)}`
}

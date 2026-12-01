import { QueryClient } from '@tanstack/react-query'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { problem } from '@/test/fake-api'
import { afterLinkSignIn } from './after-sign-in'

// A browser that can make a passkey, answering only when `capabilities` resolves.
function browserThatCanMakePasskeys(capabilities: Promise<Record<string, boolean>> = Promise.resolve({ passkeyPlatformAuthenticator: true })) {
  vi.stubGlobal('PublicKeyCredential', {
    parseCreationOptionsFromJSON: () => ({}),
    parseRequestOptionsFromJSON: () => ({}),
    getClientCapabilities: () => capabilities,
  })
}

afterEach(() => {
  vi.useRealTimers()
  vi.unstubAllGlobals()
})

describe('afterLinkSignIn', () => {
  it('suggests a passkey to someone who has none', async () => {
    browserThatCanMakePasskeys()
    vi.stubGlobal('fetch', vi.fn<typeof fetch>(async () => Response.json([])))

    await expect(afterLinkSignIn(new QueryClient(), '/goals?tab=2')).resolves.toBe('/create-passkey?redirect=%2Fgoals%3Ftab%3D2')
  })

  it('goes on at once when the list of passkeys fails, without retrying', async () => {
    browserThatCanMakePasskeys()
    const fetch = vi.fn<typeof globalThis.fetch>(async () => problem(500, 'Internal Server Error'))
    vi.stubGlobal('fetch', fetch)
    // The client retries failed queries by default, which would hold signing in up for seconds.
    const queryClient = new QueryClient({ defaultOptions: { queries: { retry: 3 } } })

    await expect(afterLinkSignIn(queryClient, '/')).resolves.toBe('/')
    expect(fetch).toHaveBeenCalledTimes(1)
  })

  it('goes on after three seconds when the browser does not answer', async () => {
    vi.useFakeTimers()
    browserThatCanMakePasskeys(new Promise(() => {}))

    const next = afterLinkSignIn(new QueryClient(), '/')
    await vi.advanceTimersByTimeAsync(3_000)

    await expect(next).resolves.toBe('/')
  })
})

import type { TFunction } from 'i18next'
import { afterEach, describe, expect, it, vi } from 'vitest'
import i18n from '@/i18n'
import type { PasskeyOptionsOutput } from '@/api/gen/model'
import {
  cancelPasskeyRequest,
  canCreatePasskeyHere,
  daysFromToday,
  defaultPasskeyName,
  getPasskey,
  passkeyAutofillAvailable,
  passkeyErrorMessage,
  passkeysSupported,
} from './passkeys'

// Returns the key and its options, so the test checks which message was chosen.
const t = ((key: string, options?: Record<string, unknown>) => (options ? `${key} ${JSON.stringify(options)}` : key)) as unknown as TFunction

const apiError = (status: number) => Object.assign(new Error('request failed'), { status })

afterEach(() => {
  vi.unstubAllGlobals()
  vi.restoreAllMocks()
})

describe('passkeyErrorMessage', () => {
  it.each([
    { name: 'the app cancelling the request', error: new DOMException('aborted', 'AbortError'), step: 'signIn', want: null },
    { name: 'a cancelled or timed-out sign-in', error: new DOMException('', 'NotAllowedError'), step: 'signIn', want: 'passkeys.errors.signInNotFinished' },
    { name: 'a cancelled creation', error: new DOMException('', 'NotAllowedError'), step: 'addFinish', want: 'passkeys.errors.addNotFinished' },
    { name: 'a second request', error: new DOMException('', 'OperationError'), step: 'signIn', want: 'passkeys.errors.signInNotFinished' },
    { name: 'a passkey the authenticator already has', error: new DOMException('', 'InvalidStateError'), step: 'addFinish', want: 'passkeys.errors.alreadyOnDevice' },
    { name: 'an address passkeys refuse', error: new DOMException('', 'SecurityError'), step: 'signIn', want: 'passkeys.errors.wrongAddress' },
    { name: 'no passkey support', error: new DOMException('', 'NotSupportedError'), step: 'addFinish', want: 'passkeys.errors.notSupported' },
    { name: 'options the browser cannot read', error: new DOMException('', 'EncodingError'), step: 'signIn', want: 'errors.unknown' },
    { name: 'a refused sign-in', error: apiError(403), step: 'signIn', want: 'passkeys.errors.signInRefused' },
    { name: 'a refused passkey', error: apiError(403), step: 'addFinish', want: 'passkeys.errors.addRefused' },
    { name: 'too many passkeys', error: apiError(409), step: 'addStart', want: 'passkeys.errors.tooMany {"count":20}' },
    { name: 'a passkey registered already', error: apiError(409), step: 'addFinish', want: 'passkeys.errors.alreadyRegistered' },
    { name: 'too many open sign-ins', error: apiError(503), step: 'signIn', want: 'passkeys.errors.busy' },
    { name: 'a server error', error: apiError(500), step: 'signIn', want: 'errors.server' },
  ] as const)('says $want for $name', ({ error, step, want }) => {
    expect(passkeyErrorMessage(t, error, step)).toBe(want)
  })
})

describe('defaultPasskeyName', () => {
  const name = (browser: Parameters<typeof defaultPasskeyName>[1]) => defaultPasskeyName(i18n.t, browser)

  it.each([
    {
      name: 'Chrome, from client hints',
      browser: {
        userAgent: 'Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/141.0.0.0 Safari/537.36',
        userAgentData: { brands: [{ brand: 'Not=A?Brand' }, { brand: 'Chromium' }, { brand: 'Google Chrome' }], platform: 'macOS' },
      },
      want: 'Chrome on macOS',
    },
    {
      name: 'Edge, from client hints',
      browser: { userAgent: '', userAgentData: { brands: [{ brand: 'Microsoft Edge' }, { brand: 'Chromium' }, { brand: 'Not A(Brand' }], platform: 'Windows' } },
      want: 'Edge on Windows',
    },
    {
      name: 'Chromium on ChromeOS',
      browser: { userAgent: '', userAgentData: { brands: [{ brand: 'Chromium' }, { brand: 'Not_A Brand' }], platform: 'Chrome OS' } },
      want: 'Chromium on ChromeOS',
    },
    {
      name: 'Safari on a Mac',
      browser: { userAgent: 'Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/26.1 Safari/605.1.15' },
      want: 'Safari on macOS',
    },
    {
      name: 'Safari on an iPhone',
      browser: { userAgent: 'Mozilla/5.0 (iPhone; CPU iPhone OS 26_1 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/26.1 Mobile/15E148 Safari/604.1' },
      want: 'Safari on iOS',
    },
    {
      name: 'Firefox on Windows',
      browser: { userAgent: 'Mozilla/5.0 (Windows NT 10.0; Win64; x64; rv:158.0) Gecko/20100101 Firefox/158.0' },
      want: 'Firefox on Windows',
    },
    {
      name: 'Firefox on an iPhone',
      browser: { userAgent: 'Mozilla/5.0 (iPhone; CPU iPhone OS 26_1 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) FxiOS/158.0 Mobile/15E148 Safari/605.1.15' },
      want: 'Firefox on iOS',
    },
    {
      name: 'Edge on Android, from the user agent',
      browser: { userAgent: 'Mozilla/5.0 (Linux; Android 16) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/141.0.0.0 Mobile Safari/537.36 EdgA/141.0.0.0' },
      want: 'Edge on Android',
    },
    { name: 'an unknown browser', browser: { userAgent: 'curl/8.11' }, want: 'Passkey' },
  ])('names a passkey made in $name "$want"', ({ browser, want }) => {
    expect(name(browser)).toBe(want)
  })
})

describe('daysFromToday', () => {
  const now = new Date(2026, 10, 30, 9, 30)

  it.each([
    { date: new Date(2026, 10, 30, 0, 1), want: 0 },
    { date: new Date(2026, 10, 29, 23, 59), want: -1 },
    { date: new Date(2026, 10, 23, 12, 0), want: -7 },
    { date: new Date(2026, 2, 28, 12, 0), want: -247 },
  ])('counts $want days to $date', ({ date, want }) => {
    expect(daysFromToday(date, now)).toBe(want)
  })
})

describe('the passkey list wording', () => {
  it.each([
    { key: 'passkeys.security.lastUsedRecently', options: { days: 0 }, want: 'Last used today' },
    { key: 'passkeys.security.lastUsedRecently', options: { days: -1 }, want: 'Last used yesterday' },
    { key: 'passkeys.security.lastUsedRecently', options: { days: -3 }, want: 'Last used 3 days ago' },
    { key: 'passkeys.security.lastUsedOn', options: { date: new Date(2026, 10, 2) }, want: 'Last used Nov 2, 2026' },
    { key: 'passkeys.security.created', options: { date: new Date(2026, 10, 30) }, want: 'Created Nov 30, 2026' },
  ] as const)('formats $key as "$want"', ({ key, options, want }) => {
    expect(i18n.t(key, options)).toBe(want)
  })
})

describe('passkey support', () => {
  it('is off without the JSON helpers', () => {
    vi.stubGlobal('PublicKeyCredential', { parseRequestOptionsFromJSON: () => ({}) })
    expect(passkeysSupported()).toBe(false)
  })

  const browser = (capabilities: Partial<Record<string, boolean>> | undefined, platformAuthenticator = false, conditionalMediation = false) =>
    vi.stubGlobal('PublicKeyCredential', {
      parseCreationOptionsFromJSON: () => ({}),
      parseRequestOptionsFromJSON: () => ({}),
      isUserVerifyingPlatformAuthenticatorAvailable: () => Promise.resolve(platformAuthenticator),
      isConditionalMediationAvailable: () => Promise.resolve(conditionalMediation),
      ...(capabilities && { getClientCapabilities: () => Promise.resolve(capabilities) }),
    })

  it.each([
    { name: 'a passkey platform authenticator', capabilities: { passkeyPlatformAuthenticator: true }, want: true },
    { name: 'none, said outright', capabilities: { passkeyPlatformAuthenticator: false, hybridTransport: true }, want: false },
    { name: 'only a phone nearby', capabilities: { hybridTransport: true }, want: true },
    { name: 'only a user-verifying platform authenticator', capabilities: { userVerifyingPlatformAuthenticator: true }, want: true },
    { name: 'nothing known', capabilities: {}, want: false },
  ])('suggests a passkey with $name: $want', async ({ capabilities, want }) => {
    browser(capabilities)
    await expect(canCreatePasskeyHere()).resolves.toBe(want)
  })

  it('asks older browsers for a platform authenticator', async () => {
    browser(undefined, true)
    await expect(canCreatePasskeyHere()).resolves.toBe(true)
  })

  it.each([
    { name: 'the capabilities say so', capabilities: { conditionalGet: true }, conditionalMediation: false, want: true },
    { name: 'the capabilities say no', capabilities: { conditionalGet: false }, conditionalMediation: true, want: false },
    { name: 'the capabilities leave it out', capabilities: {}, conditionalMediation: true, want: true },
    { name: 'an older browser says so', capabilities: undefined, conditionalMediation: true, want: true },
    { name: 'an older browser says no', capabilities: undefined, conditionalMediation: false, want: false },
  ])('offers passkeys among a field\'s suggestions when $name: $want', async ({ capabilities, conditionalMediation, want }) => {
    browser(capabilities, false, conditionalMediation)
    await expect(passkeyAutofillAvailable()).resolves.toBe(want)
  })

  it('suggests nothing when the browser fails to answer', async () => {
    vi.stubGlobal('PublicKeyCredential', {
      parseCreationOptionsFromJSON: () => ({}),
      parseRequestOptionsFromJSON: () => ({}),
      getClientCapabilities: () => Promise.reject(new Error('not now')),
    })
    await expect(canCreatePasskeyHere()).resolves.toBe(false)
  })
})

describe('passkey requests', () => {
  const options = { publicKey: {} } as PasskeyOptionsOutput
  const ending = (promise: Promise<unknown>) =>
    Promise.race([
      promise.then(
        () => 'resolved',
        (error: Error) => error.name,
      ),
      new Promise((resolve) => setTimeout(() => resolve('still waiting'), 500)),
    ])

  it('cancels a request that still waits for the one before it to end, before it reaches the browser', async () => {
    vi.stubGlobal('PublicKeyCredential', { parseRequestOptionsFromJSON: () => ({}) })
    // Each request ends 50 ms after it is cancelled, as a browser closing its dialog does.
    const get = vi.fn<(request: CredentialRequestOptions) => Promise<never>>(
      (request) =>
        new Promise((_, reject) => {
          request.signal?.addEventListener('abort', () => setTimeout(() => reject(request.signal?.reason), 50))
        }),
    )
    vi.stubGlobal('navigator', { credentials: { get } })

    const first = getPasskey(options)
    const second = getPasskey(options)
    cancelPasskeyRequest()

    expect(await ending(first)).toBe('AbortError')
    expect(await ending(second)).toBe('AbortError')
    expect(get).toHaveBeenCalledTimes(1)
  })
})

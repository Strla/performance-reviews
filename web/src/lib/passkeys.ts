import type { TFunction } from 'i18next'
import type { PasskeyAssertion, PasskeyOptionsOutput } from '@/api/gen/model'
import { errorMessage, statusOf } from '@/lib/errors'

// The most passkeys a person may have; the server refuses more.
export const maxPasskeys = 20

// Whether this browser can run passkey requests the way the app does: with WebAuthn Level 3's JSON helpers
// (Chrome and Edge 129, Firefox 119, Safari 18.4). Without them, passkeys are not offered; sign-in links work.
export function passkeysSupported(): boolean {
  return (
    typeof PublicKeyCredential !== 'undefined' &&
    typeof PublicKeyCredential.parseCreationOptionsFromJSON === 'function' &&
    typeof PublicKeyCredential.parseRequestOptionsFromJSON === 'function'
  )
}

// Whether this device can make a passkey of its own, or through a phone nearby, so that suggesting one right
// after signing in makes sense. A browser leaves out the capabilities it is unsure of; those count as no.
// Security keys still work from the Security page, which does not ask this.
export async function canCreatePasskeyHere(): Promise<boolean> {
  if (!passkeysSupported()) {
    return false
  }

  try {
    // Chrome 133, Firefox 135 and Safari 17.4 have getClientCapabilities; older browsers with the JSON
    // helpers do not.
    if (typeof PublicKeyCredential.getClientCapabilities !== 'function') {
      return await PublicKeyCredential.isUserVerifyingPlatformAuthenticatorAvailable()
    }

    const capabilities = await PublicKeyCredential.getClientCapabilities()
    if ('passkeyPlatformAuthenticator' in capabilities) {
      return capabilities.passkeyPlatformAuthenticator === true
    }
    return capabilities.userVerifyingPlatformAuthenticator === true || capabilities.hybridTransport === true
  } catch {
    return false
  }
}

// Whether the browser offers passkeys among the suggestions of a field marked autocomplete="username webauthn"
// (Chrome 108, Firefox 119, Safari 16), so the person can pick one without pressing a button first.
export async function passkeyAutofillAvailable(): Promise<boolean> {
  if (!passkeysSupported()) {
    return false
  }

  try {
    // A browser leaves out of its capabilities those it is unsure of; the older question answers then.
    if (typeof PublicKeyCredential.getClientCapabilities === 'function') {
      const capabilities = await PublicKeyCredential.getClientCapabilities()
      if ('conditionalGet' in capabilities) return capabilities.conditionalGet === true
    }
    return (await PublicKeyCredential.isConditionalMediationAvailable?.()) === true
  } catch {
    return false
  }
}

let pending: { controller: AbortController; done: Promise<unknown> } | undefined

// Browsers run one passkey request at a time and reject a second one, so each request cancels the one before,
// which then rejects with an AbortError that passkeyErrorMessage keeps quiet about, and waits for it to end:
// Safari otherwise asks for an extra confirmation on the next request (WebKit bug 258642). A request is the
// pending one from the moment it is made, so cancelling while it waits stops it before it reaches the browser.
async function run<T>(request: (signal: AbortSignal) => Promise<T>): Promise<T> {
  const previous = pending
  const controller = new AbortController()
  const done = (async () => {
    if (previous) {
      previous.controller.abort()
      await previous.done.then(
        () => undefined,
        () => undefined,
      )
    }
    controller.signal.throwIfAborted()
    return request(controller.signal)
  })()
  pending = { controller, done }
  try {
    return await done
  } finally {
    if (pending?.done === done) {
      pending = undefined
    }
  }
}

// Cancels the passkey request in progress, if any, such as when the page that started it closes.
export function cancelPasskeyRequest() {
  pending?.controller.abort()
}

// Asks the browser for a passkey with the server's sign-in options and returns the response for the server.
// A conditional request shows the person's passkeys among the email field's suggestions and waits, without a
// time limit, until they pick one; otherwise the browser asks in a dialog of its own.
export async function getPasskey(options: PasskeyOptionsOutput, mediation?: 'conditional'): Promise<PasskeyAssertion> {
  const credential = await run((signal) =>
    navigator.credentials.get({
      // The server sends a PublicKeyCredentialRequestOptionsJSON; the contract leaves it free-form.
      publicKey: PublicKeyCredential.parseRequestOptionsFromJSON(options.publicKey as unknown as PublicKeyCredentialRequestOptionsJSON),
      signal,
      ...(mediation && { mediation }),
    }),
  )

  return toResponse(credential)
}

// Asks the browser to create a passkey with the server's registration options and returns the response for
// the server.
export async function createPasskey(options: PasskeyOptionsOutput): Promise<PasskeyAssertion> {
  const credential = await run((signal) =>
    navigator.credentials.create({
      publicKey: PublicKeyCredential.parseCreationOptionsFromJSON(options.publicKey as unknown as PublicKeyCredentialCreationOptionsJSON),
      signal,
    }),
  )

  return toResponse(credential)
}

function toResponse(credential: Credential | null): PasskeyAssertion {
  if (!(credential instanceof PublicKeyCredential)) {
    throw new DOMException('The browser returned no passkey.', 'NotAllowedError')
  }

  return credentialToJSON(credential)
}

// A credential as WebAuthn Level 3's RegistrationResponseJSON or AuthenticationResponseJSON, which the contract
// describes as an open object. Some password-manager extensions answer with credentials whose toJSON() throws
// (1Password reported it in 2025), so those are encoded here instead, member by member.
export function credentialToJSON(credential: PublicKeyCredential): PasskeyAssertion {
  try {
    return credential.toJSON() as unknown as PasskeyAssertion
  } catch {
    return encodeCredential(credential)
  }
}

function encodeCredential(credential: PublicKeyCredential): PasskeyAssertion {
  const response = credential.response
  const encoded =
    'attestationObject' in response
      ? {
          clientDataJSON: base64url(response.clientDataJSON),
          attestationObject: base64url((response as AuthenticatorAttestationResponse).attestationObject),
          transports: (response as AuthenticatorAttestationResponse).getTransports?.() ?? [],
        }
      : {
          clientDataJSON: base64url(response.clientDataJSON),
          authenticatorData: base64url((response as AuthenticatorAssertionResponse).authenticatorData),
          signature: base64url((response as AuthenticatorAssertionResponse).signature),
          ...((response as AuthenticatorAssertionResponse).userHandle && {
            userHandle: base64url((response as AuthenticatorAssertionResponse).userHandle as ArrayBuffer),
          }),
        }

  return {
    id: credential.id,
    rawId: base64url(credential.rawId),
    type: credential.type,
    response: encoded,
    ...(credential.authenticatorAttachment && { authenticatorAttachment: credential.authenticatorAttachment }),
    clientExtensionResults: credential.getClientExtensionResults(),
  }
}

// Unpadded base64url, as WebAuthn's JSON uses.
function base64url(buffer: ArrayBuffer): string {
  let binary = ''
  for (const byte of new Uint8Array(buffer)) {
    binary += String.fromCharCode(byte)
  }

  return btoa(binary).replace(/\+/g, '-').replace(/\//g, '_').replace(/=+$/, '')
}

// What a passkey request was doing when it failed: signing in, starting to add a passkey, or finishing.
export type PasskeyStep = 'signIn' | 'addStart' | 'addFinish'

// What to tell the person when a passkey request failed, or null when there is nothing to say because the app
// cancelled it itself. Browsers report a cancelled request, a timeout and a passkey that no authenticator
// holds alike, on purpose, so all of those read as "didn't finish".
export function passkeyErrorMessage(t: TFunction, error: unknown, step: PasskeyStep): string | null {
  if (error instanceof DOMException) {
    switch (error.name) {
      case 'AbortError':
        return null
      case 'NotAllowedError':
      case 'OperationError':
        return step === 'signIn' ? t('passkeys.errors.signInNotFinished') : t('passkeys.errors.addNotFinished')
      case 'InvalidStateError':
        return t('passkeys.errors.alreadyOnDevice')
      case 'SecurityError':
        return t('passkeys.errors.wrongAddress')
      case 'NotSupportedError':
        return t('passkeys.errors.notSupported')
      default:
        return t('errors.unknown')
    }
  }

  switch (statusOf(error)) {
    case 403:
      return step === 'signIn' ? t('passkeys.errors.signInRefused') : t('passkeys.errors.addRefused')
    case 409:
      return step === 'addStart' ? t('passkeys.errors.tooMany', { count: maxPasskeys }) : t('passkeys.errors.alreadyRegistered')
    case 503:
      return t('passkeys.errors.busy')
    default:
      return errorMessage(t, error)
  }
}

// The low-entropy User-Agent Client Hints, which only Chromium browsers have.
type UserAgentData = { brands?: { brand: string }[]; platform?: string }

export type NavigatorLike = { userAgent: string; userAgentData?: UserAgentData }

// A name for a new passkey from where it was created, such as "Chrome on macOS", for the person to change if
// they like. The passkey may live in a passkey manager rather than the browser, but this tells two passkeys
// apart until the app can name them after their passkey manager.
export function defaultPasskeyName(t: TFunction, browser: NavigatorLike = navigator): string {
  const name = browserName(browser)
  const system = systemName(browser)

  if (name && system) return t('passkeys.defaultName', { browser: name, system })
  return name ?? system ?? t('passkeys.fallbackName')
}

function browserName({ userAgent, userAgentData }: NavigatorLike): string | undefined {
  // Brands include a made-up one, such as "Not=A?Brand", so that sites cannot rely on a fixed list, and
  // "Chromium" next to the browser's own name.
  const brands = (userAgentData?.brands ?? []).map(({ brand }) => brand)
  const named = brands.find((brand) => brand !== 'Chromium' && !/not.?a.?brand/i.test(brand))
  if (named) return named.replace(/^Google /, '').replace(/^Microsoft /, '')
  if (brands.includes('Chromium')) return 'Chromium'

  if (/\bEdg(A|iOS)?\//.test(userAgent)) return 'Edge'
  if (/\bOPR\//.test(userAgent)) return 'Opera'
  if (/\b(Firefox|FxiOS)\//.test(userAgent)) return 'Firefox'
  if (/\b(Chrome|CriOS)\//.test(userAgent)) return 'Chrome'
  if (/\bSafari\//.test(userAgent)) return 'Safari'
  return undefined
}

function systemName({ userAgent, userAgentData }: NavigatorLike): string | undefined {
  const platform = userAgentData?.platform
  if (platform && platform !== 'Unknown') return platform === 'Chrome OS' ? 'ChromeOS' : platform

  if (/\b(iPhone|iPad|iPod)\b/.test(userAgent)) return 'iOS'
  if (/\bAndroid\b/.test(userAgent)) return 'Android'
  if (/\bWindows\b/.test(userAgent)) return 'Windows'
  if (/\bCrOS\b/.test(userAgent)) return 'ChromeOS'
  if (/\bMac OS X\b|\bMacintosh\b/.test(userAgent)) return 'macOS'
  if (/\bLinux\b/.test(userAgent)) return 'Linux'
  return undefined
}

// The number of calendar days from today to date in the browser's time zone: 0 for today, -1 for yesterday.
// Rounding absorbs the 23- and 25-hour days of daylight saving changes.
export function daysFromToday(date: Date, now = new Date()): number {
  const midnight = (day: Date) => new Date(day.getFullYear(), day.getMonth(), day.getDate()).getTime()
  return Math.round((midnight(date) - midnight(now)) / 86_400_000)
}

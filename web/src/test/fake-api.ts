import { vi } from 'vitest'
import type { MeOutput, PasskeyOutput } from '@/api/gen/model'

export const ana: MeOutput = {
  id: '0193b0c4-8a9e-7c3e-9a51-6f2d1c0b9e11',
  name: 'Ana Kovač',
  email: 'ana@example.com',
  role: 'admin',
  organizationName: 'Example',
}

export function problem(status: number, title: string, code?: string) {
  return new Response(JSON.stringify({ type: 'about:blank', title, status, ...(code && { code }) }), {
    status,
    headers: { 'Content-Type': 'application/problem+json' },
  })
}

const base64url = (bytes: Uint8Array) => btoa(String.fromCharCode(...bytes)).replace(/\+/g, '-').replace(/\//g, '_').replace(/=+$/, '')
const randomId = (length: number) => base64url(crypto.getRandomValues(new Uint8Array(length)))

// A passkey the fake server knows: what the list shows, and the credential ID it was registered with.
export type FakePasskey = PasskeyOutput & { credentialId: string }

// A stand-in for the server's auth and passkey endpoints, installed as `fetch`. Its state is what the server
// would remember: who the session cookie belongs to, which link tokens still work, and Ana's passkeys. It
// checks no WebAuthn signature: the browser's virtual authenticator answers the options it sends.
export function fakeApi() {
  const state = {
    me: null as MeOutput | null,
    signOutFails: false,
    meFails: false,
    signInTokens: new Set<string>(),
    setupTokens: new Set<string>(),
    passkeys: [] as FakePasskey[],
    passkeySignInBusy: false,
    otherSessions: 0,
    // Email codes: whether the server sends them, the code it sent last, and how it answers.
    emailCodes: false,
    sentCode: null as string | null,
    codeRequestsRefused: false,
    codeGone: false,
    codeTriesLocked: false,
    // Single sign-on: the provider's name when the server is set up with one, and how a start is answered.
    singleSignOn: null as string | null,
    singleSignOnStart: 'ok' as 'ok' | 'unavailable' | 'tooMany',
    // Whether the session is too old to change passkeys, so the server asks the person to sign in again.
    staleSession: false,
    userHandle: randomId(32),
    requests: [] as { method: string; path: string; body: unknown }[],
  }

  const passkey = (passkey: FakePasskey): PasskeyOutput => {
    const { credentialId: _, ...shown } = passkey
    return shown
  }

  const fetch = vi.fn<typeof globalThis.fetch>(async (input, init) => {
    const method = init?.method ?? 'GET'
    const path = String(input)
    const body: unknown = typeof init?.body === 'string' ? JSON.parse(init.body) : undefined
    state.requests.push({ method, path, body })

    const passkeyId = /^\/api\/me\/passkeys\/([0-9a-f-]{36})$/.exec(path)?.[1]
    if (passkeyId) {
      if (!state.me) return problem(401, 'Unauthorized')
      const found = state.passkeys.find(({ id }) => id === passkeyId)
      if (!found) return problem(404, 'Not Found')
      if (method === 'DELETE' && state.staleSession) return problem(403, 'Forbidden', 'sign-in-again')
      if (method === 'PATCH') {
        found.name = (body as { name: string }).name.trim()
        return Response.json(passkey(found))
      }
      if (method === 'DELETE') {
        state.passkeys = state.passkeys.filter(({ id }) => id !== passkeyId)
        return new Response(null, { status: 204 })
      }
    }

    switch (`${method} ${path}`) {
      case 'GET /api/auth/methods':
        return Response.json({
          emailCode: state.emailCodes,
          ...(state.singleSignOn && { singleSignOn: { name: state.singleSignOn } }),
        })
      case 'POST /api/auth/oidc/start':
        if (!state.singleSignOn || state.singleSignOnStart === 'unavailable') return problem(503, 'Service Unavailable')
        if (state.singleSignOnStart === 'tooMany') return problem(429, 'Too Many Requests')
        return Response.json({ url: 'https://sso.example.com/auth?state=fake' })
      case 'POST /api/auth/email-code': {
        if (!state.emailCodes) return problem(503, 'Service Unavailable')
        if (state.codeRequestsRefused) return problem(429, 'Too Many Requests')
        // The server answers the same for any address; only Ana's gets a code.
        if ((body as { email: string }).email.toLowerCase() === ana.email) state.sentCode = '482913'
        return new Response(null, { status: 202 })
      }
      case 'POST /api/auth/email-code/sign-in': {
        if (!state.emailCodes) return problem(503, 'Service Unavailable')
        if (state.codeTriesLocked) return problem(429, 'Too Many Requests')
        if (state.codeGone || !state.sentCode) return problem(410, 'Gone')
        if ((body as { code: string }).code !== state.sentCode) return problem(403, 'Forbidden')
        state.sentCode = null
        state.me = ana
        return new Response(null, { status: 204 })
      }
      case 'POST /api/auth/passkey/options':
        if (state.passkeySignInBusy) return problem(503, 'Service Unavailable')
        return Response.json({ publicKey: { challenge: randomId(32), rpId: location.hostname, userVerification: 'required', timeout: 60_000 } })
      case 'POST /api/auth/passkey': {
        const { id } = body as { id: string }
        if (!state.passkeys.some(({ credentialId }) => credentialId === id)) return problem(403, 'Forbidden')
        state.me = ana
        return new Response(null, { status: 204 })
      }
      case 'DELETE /api/me/other-sessions': {
        if (!state.me) return problem(401, 'Unauthorized')
        const ended = state.otherSessions
        state.otherSessions = 0
        return Response.json({ ended })
      }
      case 'GET /api/me/passkeys':
        if (!state.me) return problem(401, 'Unauthorized')
        return Response.json(state.passkeys.map(passkey))
      case 'POST /api/me/passkeys/options':
        if (!state.me) return problem(401, 'Unauthorized')
        if (state.staleSession) return problem(403, 'Forbidden', 'sign-in-again')
        if (state.passkeys.length >= 20) return problem(409, 'Conflict')
        return Response.json({ publicKey: registrationOptions(state.me, state.userHandle, state.passkeys) })
      case 'POST /api/me/passkeys': {
        if (!state.me) return problem(401, 'Unauthorized')
        const { name, credential } = body as { name?: string; credential: { id: string } }
        if (state.passkeys.some(({ credentialId }) => credentialId === credential.id)) return problem(409, 'Conflict')
        const added: FakePasskey = {
          id: crypto.randomUUID(),
          name: name ?? 'Passkey',
          synced: false,
          createdAt: new Date().toISOString(),
          credentialId: credential.id,
        }
        state.passkeys.push(added)
        return Response.json(passkey(added), { status: 201 })
      }
      case 'GET /api/me':
        if (state.meFails) return problem(500, 'Internal Server Error')
        return state.me ? Response.json(state.me) : problem(401, 'Unauthorized')
      case 'POST /api/auth/link': {
        const { token } = body as { token: string }
        if (!state.signInTokens.delete(token)) return problem(403, 'Forbidden')
        state.me = ana
        return new Response(null, { status: 204 })
      }
      case 'POST /api/auth/setup': {
        const { token, organizationName, name, email } = body as Record<string, string>
        if (!state.setupTokens.delete(token)) return problem(403, 'Forbidden')
        state.me = { ...ana, organizationName, name, email }
        return new Response(null, { status: 204 })
      }
      case 'POST /api/auth/sign-out':
        if (state.signOutFails) return problem(500, 'Internal Server Error')
        state.me = null
        return new Response(null, { status: 204 })
      default:
        return problem(404, 'Not Found')
    }
  })

  vi.stubGlobal('fetch', fetch)

  const requestsTo = (method: string, path: string) =>
    state.requests.filter((request) => request.method === method && request.path === path)

  return { state, requestsTo }
}

// The options the server sends to create a passkey, as WebAuthn Level 3's JSON.
export function registrationOptions(me: MeOutput, userHandle: string, existing: FakePasskey[]): PublicKeyCredentialCreationOptionsJSON {
  return {
    challenge: randomId(32),
    rp: { id: location.hostname, name: 'Performance Reviews' },
    user: { id: userHandle, name: me.email, displayName: me.name },
    pubKeyCredParams: [
      { type: 'public-key', alg: -7 },
      { type: 'public-key', alg: -257 },
    ],
    authenticatorSelection: { residentKey: 'required', userVerification: 'required' },
    excludeCredentials: existing.map(({ credentialId }) => ({ type: 'public-key', id: credentialId })),
    attestation: 'none',
    timeout: 60_000,
  }
}
